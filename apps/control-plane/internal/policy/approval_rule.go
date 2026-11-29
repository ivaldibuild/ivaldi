package policy

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/pointers"
)

// RuleAction is what an approval rule gates.
type RuleAction string

// RuleActionDeploymentCreate gates requesting a Deployment.
const RuleActionDeploymentCreate RuleAction = "deployment.create"

// Valid reports whether the action is one a rule can gate.
func (a RuleAction) Valid() bool { return a == RuleActionDeploymentCreate }

// EnvironmentTier is an Environment's tier, as delivery classifies it. Policy
// keeps its own copy of the values, since it imports no capability that
// asks it to authorize; delivery's tests pin them to its own.
type EnvironmentTier string

const (
	TierDevelopment EnvironmentTier = "development"
	TierStaging     EnvironmentTier = "staging"
	TierProduction  EnvironmentTier = "production"
	TierOther       EnvironmentTier = "other"
)

// EnvironmentTiers are the tiers a rule can match, in order.
var EnvironmentTiers = []EnvironmentTier{TierDevelopment, TierStaging, TierProduction, TierOther}

// Valid reports whether the tier is one of EnvironmentTiers.
func (t EnvironmentTier) Valid() bool { return slices.Contains(EnvironmentTiers, t) }

// RuleScope is where an approval rule applies: every Workspace of an
// Organization, or one Workspace.
type RuleScope struct {
	OrganizationID string `json:"organization_id"`
	WorkspaceID    string `json:"workspace_id,omitempty"`
}

// OrganizationRuleScope and WorkspaceRuleScope build scopes.
func OrganizationRuleScope(organizationID string) RuleScope {
	return RuleScope{OrganizationID: organizationID}
}

func WorkspaceRuleScope(organizationID, workspaceID string) RuleScope {
	return RuleScope{OrganizationID: organizationID, WorkspaceID: workspaceID}
}

// Level is the level the rule is set at.
func (s RuleScope) Level() workspace.Level {
	if s.WorkspaceID != "" {
		return workspace.LevelWorkspace
	}
	return workspace.LevelOrganization
}

// ResourceID is the IAM resource a rule at this scope is authorized on: the
// Organization, or the Workspace.
func (s RuleScope) ResourceID() string {
	if s.WorkspaceID != "" {
		return s.WorkspaceID
	}
	return s.OrganizationID
}

// Validate checks that the scope names an Organization.
func (s RuleScope) Validate() error {
	if s.OrganizationID == "" {
		return NewErrInvalidInput("an approval rule needs an organization")
	}
	return nil
}

// ApprovalRule makes an action on matching Environments wait for a person's
// approval (ADR 0019). It matches an Environment whose tier is among its
// tiers or whose ID is among its Environments. It never allows or denies
// anything; IAM still decides who may act at all. A rule that exempts
// rollbacks lets a rollback to the previous Release start at once.
type ApprovalRule struct {
	aggregate.Root
	scope                 RuleScope
	action                RuleAction
	environmentTiers      []EnvironmentTier
	environmentIDs        []string
	reason                string
	exemptRollbacks       bool
	createdByPrincipalID  string
	createdAt             time.Time
	updatedAt             time.Time
	archivedAt            *time.Time
	archivedByPrincipalID *string
}

// ApprovalRuleSnapshot is an ApprovalRule's state as plain values, for
// repositories, events, and audit records. Changing it does not change the
// rule.
type ApprovalRuleSnapshot struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organization_id"`
	// WorkspaceID is empty for an Organization rule.
	WorkspaceID      string            `json:"workspace_id"`
	Level            workspace.Level   `json:"level" enum:"organization,workspace"`
	Action           RuleAction        `json:"action" enum:"deployment.create"`
	EnvironmentTiers []EnvironmentTier `json:"environment_tiers" enum:"development,staging,production,other"`
	EnvironmentIDs   []string          `json:"environment_ids"`
	// Reason is what approvers and requesters are shown; it may be empty.
	Reason string `json:"reason"`
	// ExemptRollbacks lets a rollback to the Release that ran on the Target
	// just before the current one start without approval.
	ExemptRollbacks       bool       `json:"exempt_rollbacks"`
	CreatedByPrincipalID  string     `json:"created_by_principal_id"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
	ArchivedAt            *time.Time `json:"archived_at"`
	ArchivedByPrincipalID *string    `json:"archived_by_principal_id"`
}

// NewApprovalRuleProps describes an ApprovalRule. A new one leaves the
// timestamps and archive fields nil; a repository loading a stored one sets
// them.
type NewApprovalRuleProps struct {
	Scope                 RuleScope
	Action                RuleAction
	EnvironmentTiers      []EnvironmentTier
	EnvironmentIDs        []string
	Reason                string
	ExemptRollbacks       bool
	CreatedByPrincipalID  string
	CreatedAt             *time.Time
	UpdatedAt             *time.Time
	ArchivedAt            *time.Time
	ArchivedByPrincipalID *string
}

// UpdateApprovalRuleProps changes what a rule matches, its reason, and
// whether it exempts rollbacks. A nil field is left as it is. The action
// and level cannot change.
type UpdateApprovalRuleProps struct {
	EnvironmentTiers *[]EnvironmentTier
	EnvironmentIDs   *[]string
	Reason           *string
	ExemptRollbacks  *bool
}

// NewApprovalRule returns an ApprovalRule, with a new ID unless ruleID
// gives a stored one, after checking it matches something. Its tiers and
// Environments are kept sorted and without duplicates. Whether its
// Environments exist and belong to its scope is checked by the service,
// since it needs delivery; a stored rule stays loadable after one is
// archived.
func NewApprovalRule(p NewApprovalRuleProps, ruleID *string) (*ApprovalRule, error) {
	if err := p.Scope.Validate(); err != nil {
		return nil, err
	}
	root, err := newRoot(ApprovalRule{}.Prefix(), ruleID)
	if err != nil {
		return nil, err
	}
	if !p.Action.Valid() {
		return nil, errorf("an approval rule's action must be %s, not %q", RuleActionDeploymentCreate, p.Action)
	}
	tiers, ids, err := ruleMatch(p.EnvironmentTiers, p.EnvironmentIDs)
	if err != nil {
		return nil, err
	}
	reason, err := ruleReason(p.Reason)
	if err != nil {
		return nil, err
	}
	if p.CreatedByPrincipalID == "" {
		return nil, NewErrInvalidInput("an approval rule needs the principal that created it")
	}
	if (p.ArchivedAt == nil) != (p.ArchivedByPrincipalID == nil) {
		return nil, NewErrInvalidInput("an archived approval rule needs when and by whom it was archived")
	}

	now := clock.Now()
	r := &ApprovalRule{
		Root:                  root,
		scope:                 p.Scope,
		action:                p.Action,
		environmentTiers:      tiers,
		environmentIDs:        ids,
		reason:                reason,
		exemptRollbacks:       p.ExemptRollbacks,
		createdByPrincipalID:  p.CreatedByPrincipalID,
		createdAt:             timeOr(p.CreatedAt, now),
		updatedAt:             timeOr(p.UpdatedAt, now),
		archivedAt:            pointers.Copy(p.ArchivedAt),
		archivedByPrincipalID: pointers.Copy(p.ArchivedByPrincipalID),
	}
	if r.IsNew() {
		r.RecordEvent(ApprovalRuleCreated{r.Snapshot()})
	}
	return r, nil
}

// Prefix is the type prefix of ApprovalRule IDs.
func (ApprovalRule) Prefix() string { return "arl" }

func (r *ApprovalRule) OrganizationID() string { return r.scope.OrganizationID }
func (r *ApprovalRule) WorkspaceID() string    { return r.scope.WorkspaceID }
func (r *ApprovalRule) Scope() RuleScope       { return r.scope }
func (r *ApprovalRule) Action() RuleAction     { return r.action }
func (r *ApprovalRule) Reason() string         { return r.reason }
func (r *ApprovalRule) ExemptRollbacks() bool  { return r.exemptRollbacks }
func (r *ApprovalRule) Archived() bool         { return r.archivedAt != nil }

func (r *ApprovalRule) EnvironmentTiers() []EnvironmentTier { return slices.Clone(r.environmentTiers) }
func (r *ApprovalRule) EnvironmentIDs() []string            { return slices.Clone(r.environmentIDs) }

// Snapshot returns the rule's state.
func (r *ApprovalRule) Snapshot() ApprovalRuleSnapshot {
	return ApprovalRuleSnapshot{
		ID:                    r.ID(),
		OrganizationID:        r.scope.OrganizationID,
		WorkspaceID:           r.scope.WorkspaceID,
		Level:                 r.scope.Level(),
		Action:                r.action,
		EnvironmentTiers:      slices.Clone(r.environmentTiers),
		EnvironmentIDs:        slices.Clone(r.environmentIDs),
		Reason:                r.reason,
		ExemptRollbacks:       r.exemptRollbacks,
		CreatedByPrincipalID:  r.createdByPrincipalID,
		CreatedAt:             r.createdAt,
		UpdatedAt:             r.updatedAt,
		ArchivedAt:            pointers.Copy(r.archivedAt),
		ArchivedByPrincipalID: pointers.Copy(r.archivedByPrincipalID),
	}
}

// Update changes an active rule's tiers, Environments, reason, or rollback
// exemption. Nothing changes if the result would be invalid.
func (r *ApprovalRule) Update(p UpdateApprovalRuleProps) error {
	if r.Archived() {
		return fmt.Errorf("%w: approval rule %s", ErrArchived, r.ID())
	}
	tiers, ids := r.environmentTiers, r.environmentIDs
	if p.EnvironmentTiers != nil {
		tiers = *p.EnvironmentTiers
	}
	if p.EnvironmentIDs != nil {
		ids = *p.EnvironmentIDs
	}
	tiers, ids, err := ruleMatch(tiers, ids)
	if err != nil {
		return err
	}
	reason := r.reason
	if p.Reason != nil {
		if reason, err = ruleReason(*p.Reason); err != nil {
			return err
		}
	}
	exempt := optional.Or(p.ExemptRollbacks, r.exemptRollbacks)
	if slices.Equal(tiers, r.environmentTiers) && slices.Equal(ids, r.environmentIDs) && reason == r.reason &&
		exempt == r.exemptRollbacks {
		return nil
	}
	r.environmentTiers, r.environmentIDs, r.reason, r.exemptRollbacks = tiers, ids, reason, exempt
	r.updatedAt = clock.Now()
	r.RecordEvent(ApprovalRuleUpdated{r.Snapshot()})
	return nil
}

// Archive stops the rule from matching. Archiving an archived rule does
// nothing.
func (r *ApprovalRule) Archive(archivedBy string) {
	if r.Archived() {
		return
	}
	now := clock.Now()
	r.archivedAt, r.archivedByPrincipalID, r.updatedAt = &now, &archivedBy, now
	r.RecordEvent(ApprovalRuleArchived{r.Snapshot()})
}

// Restore undoes Archive. Restoring an active rule does nothing.
func (r *ApprovalRule) Restore() {
	if !r.Archived() {
		return
	}
	r.archivedAt, r.archivedByPrincipalID, r.updatedAt = nil, nil, clock.Now()
	r.RecordEvent(ApprovalRuleRestored{r.Snapshot()})
}

// Matches says whether an active rule gates a Deployment with these facts:
// it is the rule's action, the rule is the Organization's or the
// Deployment's Workspace's, and the Environment's tier or ID is among the
// rule's.
func (r *ApprovalRule) Matches(action RuleAction, f DeploymentFacts) bool {
	if r.Archived() || r.action != action || r.scope.WorkspaceID != "" && r.scope.WorkspaceID != f.WorkspaceID {
		return false
	}
	return slices.Contains(r.environmentTiers, f.EnvironmentTier) || slices.Contains(r.environmentIDs, f.EnvironmentID)
}

// Exempts says whether the rule lets a Deployment it matches start without
// approval: it exempts rollbacks, and the Deployment is a rollback to the
// previous Release.
func (r *ApprovalRule) Exempts(f DeploymentFacts) bool {
	return r.exemptRollbacks && f.Rollback
}

// DecisionReason is what a decision this rule makes says: the rule's
// reason, or else which tier or Environment it matched.
func (r *ApprovalRule) DecisionReason(f DeploymentFacts) string {
	switch {
	case r.reason != "":
		return r.reason
	case slices.Contains(r.environmentTiers, f.EnvironmentTier):
		return fmt.Sprintf("deployments to %s environments need approval", f.EnvironmentTier)
	default:
		return fmt.Sprintf("deployments to environment %s need approval", f.EnvironmentID)
	}
}

// ruleMatch checks what a rule matches, and returns it sorted and without
// duplicates.
func ruleMatch(tiers []EnvironmentTier, ids []string) ([]EnvironmentTier, []string, error) {
	for _, t := range tiers {
		if !t.Valid() {
			return nil, nil, errorf("environment tier %q must be development, staging, production, or other", t)
		}
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, nil, NewErrInvalidInput("an approval rule's environment IDs cannot be empty")
		}
	}
	tiers, ids = slices.Compact(slices.Sorted(slices.Values(tiers))), slices.Compact(slices.Sorted(slices.Values(ids)))
	if len(tiers) == 0 && len(ids) == 0 {
		return nil, nil, NewErrInvalidInput("an approval rule must match at least one environment tier or environment")
	}
	if len(ids) > MaxApprovalRuleEnvironments {
		return nil, nil, errorf("an approval rule can name at most %d environments", MaxApprovalRuleEnvironments)
	}
	if tiers == nil {
		tiers = []EnvironmentTier{}
	}
	if ids == nil {
		ids = []string{}
	}
	return tiers, ids, nil
}

func ruleReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > MaxApprovalRuleReasonLength {
		return "", errorf("an approval rule's reason can be at most %d characters", MaxApprovalRuleReasonLength)
	}
	return reason, nil
}
