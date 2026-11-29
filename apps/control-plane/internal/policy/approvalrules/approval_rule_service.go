// Package approvalrules implements policy.ApprovalRuleService: the approval
// rules Organizations and Workspaces write, and their HTTP API
// (docs/design/approval-rules.md). The domain types stay in policy; this
// package orchestrates them.
//
// NewApprovalRuleService returns the service wrapped in an authorizing
// layer (authorization.go), the only way to reach it, so every caller is
// checked the same way. The service below assumes that check has happened
// and records the decision that allowed each change in its audit record.
package approvalrules

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/outbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
	"github.com/ivaldibuild/ivaldi/pkg/transaction"
)

type ApprovalRuleServiceOption func(*options)

type options struct {
	rules        policy.ApprovalRuleRepository
	environments policy.Environments
	workspaces   policy.Workspaces
	authz        authorization.Authorizer
	writer       change.Writer
}

func WithApprovalRuleRepo(r policy.ApprovalRuleRepository) ApprovalRuleServiceOption {
	return func(o *options) { o.rules = r }
}

// WithEnvironments checks that a rule names only active Environments in its
// scope (delivery.NewRuleEnvironments).
func WithEnvironments(e policy.Environments) ApprovalRuleServiceOption {
	return func(o *options) { o.environments = e }
}

// WithWorkspaces checks that a Workspace rule names an active Workspace
// (workspace.NewLookups).
func WithWorkspaces(w policy.Workspaces) ApprovalRuleServiceOption {
	return func(o *options) { o.workspaces = w }
}

func WithAuthorizer(a authorization.Authorizer) ApprovalRuleServiceOption {
	return func(o *options) { o.authz = a }
}

// WithTransactor makes a change, its events, and its audit record commit
// together, so the repository, the outbox, and the audit recorder must
// write through its context.
func WithTransactor(tx transaction.Transactor) ApprovalRuleServiceOption {
	return func(o *options) { o.writer.Tx = tx }
}

func WithOutboxRecorder(r outbox.Recorder) ApprovalRuleServiceOption {
	return func(o *options) { o.writer.Outbox = r }
}

func WithAuditRecorder(r audit.Recorder) ApprovalRuleServiceOption {
	return func(o *options) { o.writer.Audit = r }
}

// NewApprovalRuleService returns the ApprovalRuleService, authorizing every
// operation, or an error naming a missing dependency.
func NewApprovalRuleService(opts ...ApprovalRuleServiceOption) (policy.ApprovalRuleService, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	required := []struct {
		name string
		ok   bool
	}{
		{"ApprovalRuleRepo", o.rules != nil},
		{"Environments", o.environments != nil},
		{"Workspaces", o.workspaces != nil},
		{"Authorizer", o.authz != nil},
	}
	for _, r := range required {
		if !r.ok {
			return nil, fmt.Errorf("approval rule service: %s is required", r.name)
		}
	}
	if err := o.writer.Check(); err != nil {
		return nil, fmt.Errorf("approval rule service: %w", err)
	}
	s := &service{rules: o.rules, environments: o.environments, workspaces: o.workspaces, w: o.writer}
	return &authorized{next: s, authz: o.authz, rules: o.rules}, nil
}

// service carries out approval rule operations once they are authorized.
// It checks rules that span records, changes rules only through the domain,
// and commits each change with its events and audit record.
type service struct {
	rules        policy.ApprovalRuleRepository
	environments policy.Environments
	workspaces   policy.Workspaces
	w            change.Writer
}

var _ policy.ApprovalRuleService = (*service)(nil)

func (s *service) ListApprovalRules(ctx context.Context, _ identity.Actor, q policy.ListApprovalRulesQuery) (*pagination.Result[*policy.ApprovalRule], error) {
	if err := q.Scope().Validate(); err != nil {
		return nil, err
	}
	return s.rules.ListApprovalRules(ctx, q)
}

func (s *service) GetApprovalRule(ctx context.Context, _ identity.Actor, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	return s.rules.GetApprovalRule(ctx, organizationID, ruleID)
}

// CreateApprovalRule creates a rule at an Organization or an active
// Workspace, naming only active Environments in its scope.
func (s *service) CreateApprovalRule(ctx context.Context, actor identity.Actor, in policy.CreateApprovalRuleInput) (*policy.ApprovalRule, error) {
	rule, err := policy.NewApprovalRule(policy.NewApprovalRuleProps{
		Scope: in.Scope, Action: in.Action, EnvironmentTiers: in.EnvironmentTiers, EnvironmentIDs: in.EnvironmentIDs,
		Reason: in.Reason, ExemptRollbacks: in.ExemptRollbacks, CreatedByPrincipalID: actor.PrincipalID,
	}, nil)
	if err != nil {
		return nil, err
	}
	err = s.w.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.activeWorkspace(ctx, in.Scope); err != nil {
			return err
		}
		if err := s.inScope(ctx, in.Scope, rule.EnvironmentIDs()); err != nil {
			return err
		}
		if err := s.rules.CreateApprovalRule(ctx, rule); err != nil {
			return fmt.Errorf("create approval rule: %w", err)
		}
		if err := s.w.Events(ctx, policy.AggregateApprovalRule, rule.ID(), rule); err != nil {
			return err
		}
		return s.w.AuditRecord(ctx, audit.Event{
			Type: policy.EventApprovalRuleCreated, OrganizationID: rule.OrganizationID(), ResourceID: rule.ID(), Actor: actor, After: rule.Snapshot(),
		})
	})
	if err != nil {
		return nil, err
	}
	return rule, nil
}

// UpdateApprovalRule changes an active rule. Environments it already names
// may have been archived since; only the ones it adds are checked.
func (s *service) UpdateApprovalRule(ctx context.Context, actor identity.Actor, in policy.UpdateApprovalRuleInput) (*policy.ApprovalRule, error) {
	return s.run(ctx, actor, in.OrganizationID, in.RuleID, policy.EventApprovalRuleUpdated, func(ctx context.Context, rule *policy.ApprovalRule) error {
		before := rule.EnvironmentIDs()
		if err := rule.Update(in.UpdateApprovalRuleProps); err != nil {
			return err
		}
		var added []string
		for _, id := range rule.EnvironmentIDs() {
			if !slices.Contains(before, id) {
				added = append(added, id)
			}
		}
		return s.inScope(ctx, rule.Scope(), added)
	})
}

// ArchiveApprovalRule stops a rule from matching. Archiving an archived
// rule records nothing.
func (s *service) ArchiveApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	return s.run(ctx, actor, organizationID, ruleID, policy.EventApprovalRuleArchived, func(_ context.Context, rule *policy.ApprovalRule) error {
		if rule.Archived() {
			return change.ErrUnchanged
		}
		rule.Archive(actor.PrincipalID)
		return nil
	})
}

// RestoreApprovalRule makes an archived rule match again. Restoring an
// active rule records nothing.
func (s *service) RestoreApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	return s.run(ctx, actor, organizationID, ruleID, policy.EventApprovalRuleRestored, func(_ context.Context, rule *policy.ApprovalRule) error {
		if !rule.Archived() {
			return change.ErrUnchanged
		}
		rule.Restore()
		return nil
	})
}

// run loads a rule locked, applies a change to it, and saves it with its
// events and audit record.
func (s *service) run(ctx context.Context, actor identity.Actor, organizationID, ruleID, eventType string, apply func(context.Context, *policy.ApprovalRule) error) (*policy.ApprovalRule, error) {
	return change.Run(ctx, s.w, actor, change.Spec[*policy.ApprovalRule]{
		AggregateType: policy.AggregateApprovalRule,
		AggregateID:   func(r *policy.ApprovalRule) string { return r.ID() },
		Load: func(ctx context.Context) (*policy.ApprovalRule, error) {
			return s.rules.GetApprovalRuleForUpdate(ctx, organizationID, ruleID)
		},
		Apply:    apply,
		Save:     s.rules.UpdateApprovalRule,
		Snapshot: func(r *policy.ApprovalRule) any { return r.Snapshot() },
		Event: func(r *policy.ApprovalRule) audit.Event {
			return audit.Event{Type: eventType, OrganizationID: organizationID, ResourceID: r.ID()}
		},
	})
}

// activeWorkspace checks that a Workspace rule names an active Workspace.
func (s *service) activeWorkspace(ctx context.Context, scope policy.RuleScope) error {
	if scope.WorkspaceID == "" {
		return nil
	}
	w, err := s.workspaces.LookupWorkspace(ctx, scope.OrganizationID, scope.WorkspaceID)
	if errors.Is(err, workspace.ErrNotFound) {
		return fmt.Errorf("%w: workspace %s", policy.ErrNotFound, scope.WorkspaceID)
	}
	if err != nil {
		return fmt.Errorf("look up workspace %s: %w", scope.WorkspaceID, err)
	}
	if w.Archived() {
		return fmt.Errorf("%w: workspace %s", policy.ErrArchived, scope.WorkspaceID)
	}
	return nil
}

// inScope checks that each Environment is active and in the rule's scope:
// in its Organization, and for a Workspace rule in that Workspace. An
// Environment outside the scope is refused as invalid rather than not
// found, so the error says which one.
func (s *service) inScope(ctx context.Context, scope policy.RuleScope, environmentIDs []string) error {
	for _, id := range environmentIDs {
		env, err := s.environments.LookupRuleEnvironment(ctx, scope.OrganizationID, id)
		if errors.Is(err, policy.ErrNotFound) {
			return policy.NewErrInvalidInput(fmt.Sprintf("environment %s does not exist", id))
		}
		if err != nil {
			return fmt.Errorf("look up environment %s: %w", id, err)
		}
		if env.Archived {
			return policy.NewErrInvalidInput(fmt.Sprintf("environment %s is archived", id))
		}
		if scope.WorkspaceID != "" && env.WorkspaceID != scope.WorkspaceID {
			return policy.NewErrInvalidInput(fmt.Sprintf("environment %s is not in workspace %s", id, scope.WorkspaceID))
		}
	}
	return nil
}
