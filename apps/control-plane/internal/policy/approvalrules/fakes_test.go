package approvalrules

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

const org = "org_01ARZ3NDEKTSV4RRFFQ69G5FAV"

var (
	ada      = identity.Actor{PrincipalID: "prn_ada", Kind: identity.ActorUser}
	fixedNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
)

// state is what a transaction restores when it fails.
type state struct {
	Rules    map[string]policy.ApprovalRuleSnapshot
	AuditLog []audit.Event
	Events   []events.Envelope
}

func (s state) clone() state {
	return state{Rules: maps.Clone(s.Rules), AuditLog: slices.Clone(s.AuditLog), Events: slices.Clone(s.Events)}
}

// store is an in-memory policy.ApprovalRuleRepository, and also the
// Transactor, the Workspace and Environment lookups, and the recorders. It
// stores snapshots and returns rebuilt rules.
type store struct {
	state
	Workspaces   map[string]*workspace.Workspace
	Environments map[string]policy.RuleEnvironment
}

var (
	_ policy.ApprovalRuleRepository = (*store)(nil)
	_ policy.Workspaces             = (*store)(nil)
	_ policy.Environments           = (*store)(nil)
)

func newStore() *store {
	return &store{
		state:        state{Rules: map[string]policy.ApprovalRuleSnapshot{}},
		Workspaces:   map[string]*workspace.Workspace{},
		Environments: map[string]policy.RuleEnvironment{},
	}
}

func (s *store) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	saved := s.state.clone()
	if err := fn(ctx); err != nil {
		s.state = saved
		return err
	}
	return nil
}

func rebuild(s policy.ApprovalRuleSnapshot) *policy.ApprovalRule {
	r, err := policy.NewApprovalRule(policy.NewApprovalRuleProps{
		Scope:  policy.RuleScope{OrganizationID: s.OrganizationID, WorkspaceID: s.WorkspaceID},
		Action: s.Action, EnvironmentTiers: s.EnvironmentTiers, EnvironmentIDs: s.EnvironmentIDs, Reason: s.Reason,
		CreatedByPrincipalID: s.CreatedByPrincipalID, CreatedAt: &s.CreatedAt, UpdatedAt: &s.UpdatedAt,
		ArchivedAt: s.ArchivedAt, ArchivedByPrincipalID: s.ArchivedByPrincipalID,
	}, &s.ID)
	if err != nil {
		panic(err)
	}
	return r
}

func (s *store) CreateApprovalRule(_ context.Context, r *policy.ApprovalRule) error {
	s.Rules[r.ID()] = r.Snapshot()
	return nil
}

func (s *store) UpdateApprovalRule(_ context.Context, r *policy.ApprovalRule) error {
	if _, ok := s.Rules[r.ID()]; !ok {
		return policy.ErrNotFound
	}
	s.Rules[r.ID()] = r.Snapshot()
	return nil
}

func (s *store) GetApprovalRule(_ context.Context, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	r, ok := s.Rules[ruleID]
	if !ok || r.OrganizationID != organizationID {
		return nil, policy.ErrNotFound
	}
	return rebuild(r), nil
}

func (s *store) GetApprovalRuleForUpdate(ctx context.Context, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	return s.GetApprovalRule(ctx, organizationID, ruleID)
}

func (s *store) ListApprovalRules(_ context.Context, q policy.ListApprovalRulesQuery) (*pagination.Result[*policy.ApprovalRule], error) {
	var out []*policy.ApprovalRule
	for _, r := range s.Rules {
		if r.OrganizationID == q.OrganizationID && (r.WorkspaceID == "" || r.WorkspaceID == q.WorkspaceID) &&
			(q.IncludeArchived || r.ArchivedAt == nil) {
			out = append(out, rebuild(r))
		}
	}
	return pagination.NewResult(out, len(out), false, false, nil, nil), nil
}

func (s *store) LookupWorkspace(_ context.Context, organizationID, workspaceID string) (*workspace.Workspace, error) {
	w, ok := s.Workspaces[workspaceID]
	if !ok || w.OrganizationID() != organizationID {
		return nil, workspace.ErrNotFound
	}
	return w, nil
}

func (s *store) LookupRuleEnvironment(_ context.Context, _, environmentID string) (*policy.RuleEnvironment, error) {
	e, ok := s.Environments[environmentID]
	if !ok {
		return nil, policy.ErrNotFound
	}
	return &e, nil
}

type auditLog struct{ s *store }

func (a auditLog) Record(_ context.Context, e audit.Event) error {
	a.s.AuditLog = append(a.s.AuditLog, e)
	return nil
}

type outboxLog struct{ s *store }

func (o outboxLog) Record(_ context.Context, envs ...events.Envelope) error {
	o.s.Events = append(o.s.Events, envs...)
	return nil
}

// authorizer allows everything unless decide is set, and records every
// request.
type authorizer struct {
	asked  []authorization.Request
	decide func(authorization.Request) authorization.Decision
}

func (a *authorizer) Authorize(_ context.Context, req authorization.Request) (authorization.Decision, error) {
	a.asked = append(a.asked, req)
	if a.decide != nil {
		return a.decide(req), nil
	}
	return authorization.Decision{ID: "dec-" + req.ResourceID, Outcome: authorization.OutcomeAllow}, nil
}

func (s *store) options(authz authorization.Authorizer) []ApprovalRuleServiceOption {
	return []ApprovalRuleServiceOption{
		WithApprovalRuleRepo(s), WithEnvironments(s), WithWorkspaces(s), WithAuthorizer(authz),
		WithTransactor(s), WithOutboxRecorder(outboxLog{s}), WithAuditRecorder(auditLog{s}),
	}
}

// world is a store with an active and an archived Workspace, Environments
// in each, and the service over them. Tests that use it fix the clock, so
// they must not run in parallel.
type world struct {
	*store
	authz    *authorizer
	svc      policy.ApprovalRuleService
	ws       *workspace.Workspace
	other    *workspace.Workspace
	archived *workspace.Workspace
}

func newWorld(t *testing.T) *world {
	t.Helper()
	clock.Fix(t, fixedNow)
	s := newStore()
	authz := &authorizer{}
	svc, err := NewApprovalRuleService(s.options(authz)...)
	require.NoError(t, err)
	w := &world{store: s, authz: authz, svc: svc}
	w.ws = w.workspace(t, "platform", false)
	w.other = w.workspace(t, "payments", false)
	w.archived = w.workspace(t, "old", true)
	w.environment("env_prd", w.ws.ID(), false)
	w.environment("env_old", w.ws.ID(), true)
	w.environment("env_other", w.other.ID(), false)
	return w
}

func (w *world) workspace(t *testing.T, slug string, archived bool) *workspace.Workspace {
	t.Helper()
	ws, err := workspace.NewWorkspace(workspace.NewWorkspaceProps{OrganizationID: org, Slug: slug, DisplayName: slug}, nil)
	require.NoError(t, err)
	if archived {
		require.NoError(t, ws.Archive())
	}
	w.Workspaces[ws.ID()] = ws
	return ws
}

func (w *world) environment(id, workspaceID string, archived bool) {
	w.Environments[id] = policy.RuleEnvironment{ID: id, WorkspaceID: workspaceID, Tier: policy.TierProduction, Archived: archived}
}

func (w *world) orgScope() policy.RuleScope { return policy.OrganizationRuleScope(org) }

func (w *world) wsScope() policy.RuleScope { return policy.WorkspaceRuleScope(org, w.ws.ID()) }

// create makes a rule through the service and forgets what it recorded.
func (w *world) create(t *testing.T, in policy.CreateApprovalRuleInput) *policy.ApprovalRule {
	t.Helper()
	in.Action = policy.RuleActionDeploymentCreate
	r, err := w.svc.CreateApprovalRule(context.Background(), ada, in)
	require.NoError(t, err)
	w.AuditLog, w.Events, w.authz.asked = nil, nil, nil
	return r
}

func (w *world) auditTypes() []string {
	out := make([]string, 0, len(w.AuditLog))
	for _, e := range w.AuditLog {
		out = append(out, e.Type)
	}
	return out
}
