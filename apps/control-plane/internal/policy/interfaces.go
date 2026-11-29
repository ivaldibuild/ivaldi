package policy

// The interfaces this capability defines for itself: its repository, what
// it needs from other capabilities, and its service.

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// SettingLockRepository persists and retrieves setting locks, and nothing
// more. Every method is scoped to an Organization. Methods return
// ErrNotFound when no row matches, and ErrConflict when a lock on the key
// already exists at the level.
type SettingLockRepository interface {
	CreateSettingLock(ctx context.Context, l *SettingLock) error
	// GetSettingLock returns the lock on key at exactly the scope's level.
	GetSettingLock(ctx context.Context, scope LockScope, key string) (*SettingLock, error)
	// ListSettingLocks returns the locks set at exactly the scope's level,
	// ordered by key. There is at most one per setting definition, so the
	// list is not paged.
	ListSettingLocks(ctx context.Context, scope LockScope) ([]*SettingLock, error)
	// ListLocksInEffect returns the locks that apply at the scope: the
	// Organization's and, for a Workspace scope, that Workspace's.
	ListLocksInEffect(ctx context.Context, scope LockScope) ([]*SettingLock, error)
	// DeleteSettingLock removes a lock. History is kept by its audit record
	// and its removed event, not by the table.
	DeleteSettingLock(ctx context.Context, organizationID, lockID string) error
}

// Workspaces looks up Workspaces in the workspace capability, without
// authorizing, so a Workspace lock is only added to an active Workspace.
// workspace.NewLookups implements it.
type Workspaces interface {
	LookupWorkspace(ctx context.Context, organizationID, workspaceID string) (*workspace.Workspace, error)
}

// SettingLockService adds, removes, and lists setting locks on behalf of an
// actor. The locks sub-package implements it, and serves it over HTTP. Its
// constructor returns the service wrapped in an authorizing layer, so the
// interface is the only way in. The workspace capability reads locks
// through NewLockSource, which does not authorize.
type SettingLockService interface {
	// ListSettingLocks returns the locks set at exactly one level.
	ListSettingLocks(ctx context.Context, actor identity.Actor, scope LockScope) ([]*SettingLock, error)
	// AddSettingLock locks a key at an Organization or an active Workspace.
	// Adding a lock that exists returns it and changes nothing.
	AddSettingLock(ctx context.Context, actor identity.Actor, in SettingLockInput) (*SettingLock, error)
	// RemoveSettingLock removes a lock, so the values below its level apply again.
	RemoveSettingLock(ctx context.Context, actor identity.Actor, in SettingLockInput) error
}

// SettingLockInput names a lock: a setting key at a level.
type SettingLockInput struct {
	Scope LockScope
	Key   string
}

// ApprovalRuleRepository persists and retrieves approval rules, and nothing
// more. Every method is scoped to an Organization and returns ErrNotFound
// when no row matches.
type ApprovalRuleRepository interface {
	CreateApprovalRule(ctx context.Context, r *ApprovalRule) error
	// UpdateApprovalRule writes what r.Snapshot() holds.
	UpdateApprovalRule(ctx context.Context, r *ApprovalRule) error
	GetApprovalRule(ctx context.Context, organizationID, ruleID string) (*ApprovalRule, error)
	// GetApprovalRuleForUpdate is GetApprovalRule that also locks the row
	// until the transaction ends.
	GetApprovalRuleForUpdate(ctx context.Context, organizationID, ruleID string) (*ApprovalRule, error)
	// ListApprovalRules lists the rules in effect at a level, oldest first
	// unless the page says otherwise.
	ListApprovalRules(ctx context.Context, q ListApprovalRulesQuery) (*pagination.Result[*ApprovalRule], error)
}

// ApprovalRules finds the approval rule a Deployment matches. The
// authorizer asks it when a Deployment is requested, and delivery when it
// records one it observed.
type ApprovalRules interface {
	// MatchDeploymentRule returns the first active deployment.create rule
	// whose ApprovalRule.Matches accepts the facts, Organization rules
	// before Workspace rules and older before newer, or nil when none does.
	// A rule that exempts the Deployment (ApprovalRule.Exempts) comes after
	// every rule that does not, so it is returned only when all that match
	// exempt it.
	MatchDeploymentRule(ctx context.Context, organizationID string, facts DeploymentFacts) (*ApprovalRule, error)
}

// ListApprovalRulesQuery lists the rules in effect at a level: the
// Organization's and, when WorkspaceID is set, that Workspace's.
type ListApprovalRulesQuery struct {
	OrganizationID  string
	WorkspaceID     string
	IncludeArchived bool
	Page            pagination.Query
}

// Scope is the level whose rules are listed.
func (q ListApprovalRulesQuery) Scope() RuleScope {
	return RuleScope{OrganizationID: q.OrganizationID, WorkspaceID: q.WorkspaceID}
}

// RuleEnvironment is what policy needs to know about an Environment a rule
// names.
type RuleEnvironment struct {
	ID          string
	WorkspaceID string
	Tier        EnvironmentTier
	Archived    bool
}

// Environments looks up Environments in the delivery capability, without
// authorizing, so a rule names only Environments in its scope. It returns
// ErrNotFound for an Environment not in the Organization.
// delivery.NewRuleEnvironments implements it.
type Environments interface {
	LookupRuleEnvironment(ctx context.Context, organizationID, environmentID string) (*RuleEnvironment, error)
}

// ApprovalRuleService manages approval rules on behalf of an actor. The
// approvalrules sub-package implements it, and serves it over HTTP. Its
// constructor returns the service wrapped in an authorizing layer, so the
// interface is the only way in.
type ApprovalRuleService interface {
	// ListApprovalRules lists the rules in effect at a level: an
	// Organization's, or a Workspace's and its Organization's.
	ListApprovalRules(ctx context.Context, actor identity.Actor, q ListApprovalRulesQuery) (*pagination.Result[*ApprovalRule], error)
	GetApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*ApprovalRule, error)
	// CreateApprovalRule creates a rule at an Organization or an active
	// Workspace, naming only active Environments in its scope.
	CreateApprovalRule(ctx context.Context, actor identity.Actor, in CreateApprovalRuleInput) (*ApprovalRule, error)
	// UpdateApprovalRule changes an active rule's tiers, Environments, or
	// reason. Environments it adds must be active and in its scope.
	UpdateApprovalRule(ctx context.Context, actor identity.Actor, in UpdateApprovalRuleInput) (*ApprovalRule, error)
	// ArchiveApprovalRule stops a rule from matching, and RestoreApprovalRule
	// undoes it. Neither changes a decision already made.
	ArchiveApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*ApprovalRule, error)
	RestoreApprovalRule(ctx context.Context, actor identity.Actor, organizationID, ruleID string) (*ApprovalRule, error)
}

// CreateApprovalRuleInput describes a rule to create.
type CreateApprovalRuleInput struct {
	Scope            RuleScope
	Action           RuleAction
	EnvironmentTiers []EnvironmentTier
	EnvironmentIDs   []string
	Reason           string
	ExemptRollbacks  bool
}

// UpdateApprovalRuleInput changes a rule. A nil field is left as it is.
type UpdateApprovalRuleInput struct {
	OrganizationID string
	RuleID         string
	UpdateApprovalRuleProps
}

// ApprovalRequestRepository persists and retrieves approval requests with
// their requirements, and nothing more. Every method is scoped to an
// Organization and returns ErrNotFound when no row matches.
type ApprovalRequestRepository interface {
	// CreateApprovalRequest inserts a request and its requirements. It
	// fails with ErrConflict when the subject already has a pending request.
	CreateApprovalRequest(ctx context.Context, r *ApprovalRequest) error
	// UpdateApprovalRequest writes a request's state and how it was closed;
	// nothing else about a request changes.
	UpdateApprovalRequest(ctx context.Context, r *ApprovalRequest) error
	GetApprovalRequest(ctx context.Context, organizationID, requestID string) (*ApprovalRequest, error)
	// GetApprovalRequestForUpdate is GetApprovalRequest that also locks the
	// row until the transaction ends.
	GetApprovalRequestForUpdate(ctx context.Context, organizationID, requestID string) (*ApprovalRequest, error)
	// GetPendingApprovalRequestForUpdate returns the subject's pending
	// request, locked until the transaction ends.
	GetPendingApprovalRequestForUpdate(ctx context.Context, organizationID string, subject Subject) (*ApprovalRequest, error)
	// ListRequiredPermissions returns the permissions the Organization's
	// requests require, sorted, so a list knows which to look up.
	ListRequiredPermissions(ctx context.Context, organizationID string) ([]string, error)
	// ListDecidableApprovalRequests lists the requests a principal could
	// decide, newest first unless the page says otherwise.
	ListDecidableApprovalRequests(ctx context.Context, q ListDecidableQuery) (*pagination.Result[*ApprovalRequest], error)
}

// ListDecidableQuery lists the requests a decider holds every requirement
// of and did not ask for, directly or through an agent Session.
type ListDecidableQuery struct {
	OrganizationID string
	DeciderID      string
	// Held maps each permission to the resources the decider holds it on;
	// it holds it beneath them too.
	Held  map[string][]string
	State ApprovalState
	// SubjectType and OwnerTeamID, when set, keep only matching requests.
	SubjectType string
	OwnerTeamID string
	Page        pagination.Query
}

// HeldResources tells where IAM grants a principal a permission.
// iam.HeldResourceReader implements it.
type HeldResources interface {
	HeldResources(ctx context.Context, q iam.HeldResourcesQuery) ([]string, error)
}

// ResourceAncestry reads a resource's path up IAM's hierarchy.
// iam.ResourceRepository implements it.
type ResourceAncestry interface {
	ResourceAncestors(ctx context.Context, organizationID, resourceID string) ([]string, error)
}

// AgentSessions reads agent Sessions: who they act for, and whether they
// were revoked. iam.AgentSessionRepository implements it.
type AgentSessions interface {
	Get(ctx context.Context, organizationID, principalID string) (*iam.AgentSession, error)
}

// Approvals opens and cancels the approval requests of capabilities whose
// subjects wait. It does not authorize: the caller already has, and its
// context carries the decision for the subject's ID, which the request's
// audit records reuse. Call it inside the transaction that makes the
// subject wait, or stop waiting, so the two change together.
type Approvals interface {
	Open(ctx context.Context, in OpenApprovalInput) (*ApprovalRequest, error)
	// Cancel cancels the subject's pending request, recording the actor
	// and why.
	Cancel(ctx context.Context, actor identity.Actor, organizationID string, subject Subject, note string) error
}

// ApprovalLookup reads approval requests for other capabilities, such as
// notifications, without authorizing.
type ApprovalLookup interface {
	LookupApprovalRequest(ctx context.Context, organizationID, requestID string) (*ApprovalRequest, error)
	// Deciders returns those of the users who could decide the request: they
	// hold every requirement, and neither asked for it nor have a Session
	// that asked. The caller passes active users only.
	Deciders(ctx context.Context, r *ApprovalRequest, userIDs []string) ([]string, error)
}

// OpenApprovalInput describes a subject that waits for approval.
type OpenApprovalInput struct {
	Subject Subject
	// Title names what waits in one line, at most MaxTitleLength characters.
	Title string
	// Request is the authorization request that waits, and Decision the
	// authorizer's requires_approval answer to it.
	Request  authorization.Request
	Decision authorization.Decision
	// Requirements are the access a decider must hold: the checks the
	// gated action made. Policy reads their resource paths from IAM.
	Requirements []Requirement
	// ReadResourceID is where approval.read is checked: the resource the
	// subject is read on.
	ReadResourceID string
	// OwnerTeamID is the Team that owns the subject, if any.
	OwnerTeamID *string
	// Summary is what approvers are shown, of the type the subject's
	// capability registered.
	Summary any
}

// ApprovalService lists, reads, and decides approval requests on behalf of
// an actor. The approvals sub-package implements it, and serves it over
// HTTP.
type ApprovalService interface {
	// ListApprovalRequests lists the requests the actor could decide, in
	// any state. A caller who is not a user gets an empty page.
	ListApprovalRequests(ctx context.Context, actor identity.Actor, q ListApprovalRequestsInput) (*pagination.Result[ApprovalRequestView], error)
	// GetApprovalRequest returns a request to anyone who can read its subject.
	GetApprovalRequest(ctx context.Context, actor identity.Actor, organizationID, requestID string) (*ApprovalRequestView, error)
	// ApproveRequest approves a pending request and applies its subject.
	ApproveRequest(ctx context.Context, actor identity.Actor, in DecideApprovalInput) (*ApprovalRequestView, error)
	// RejectRequest rejects a pending request, which needs a note.
	RejectRequest(ctx context.Context, actor identity.Actor, in DecideApprovalInput) (*ApprovalRequestView, error)
}

// ListApprovalRequestsInput filters the requests listed. State defaults to
// pending.
type ListApprovalRequestsInput struct {
	OrganizationID string
	State          ApprovalState
	SubjectType    string
	OwnerTeamID    string
	Page           pagination.Query
}

// DecideApprovalInput approves or rejects a request.
type DecideApprovalInput struct {
	OrganizationID string
	RequestID      string
	Note           string
}

// ApprovalRequestView is a request as its reader sees it.
type ApprovalRequestView struct {
	ApprovalRequestSnapshot
	// CanDecide says whether the reader could approve or reject it now.
	CanDecide bool `json:"can_decide"`
}

// DecisionProposal is the proposal an approver's authorization request
// carries: the request being decided.
type DecisionProposal struct {
	ApprovalRequestID string `json:"approval_request_id"`
}
