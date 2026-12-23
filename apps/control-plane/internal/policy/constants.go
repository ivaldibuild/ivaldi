package policy

// Permissions this capability asks the authorizer about. The full catalog,
// and which roles include each one, belongs to IAM: admins hold
// policy.manage, and every role holds policy.read, by IAM's rules.
const (
	PermissionPolicyRead   = "policy.read"
	PermissionPolicyManage = "policy.manage"
	// PermissionApprovalRead lets a principal read the approval requests of
	// subjects it can read. Every role holds it, as a read permission.
	PermissionApprovalRead = "approval.read"
)

// Actions name what an actor asks the authorizer to allow. Policy rules
// and approval requests match on them, and they appear in its decisions.
const (
	ActionSettingLockAdd    = "setting_lock.add"
	ActionSettingLockList   = "setting_lock.list"
	ActionSettingLockRemove = "setting_lock.remove"
	ActionApprovalList      = "approval.list"
	ActionApprovalRead      = "approval.read"
	// ActionApprovalApprove and ActionApprovalReject are asked once for
	// each of a request's requirements, with its permission and resource,
	// so IAM checks the decider holds them.
	ActionApprovalApprove = "approval.approve"
	ActionApprovalReject  = "approval.reject"

	ActionApprovalRuleList    = "approval_rule.list"
	ActionApprovalRuleRead    = "approval_rule.read"
	ActionApprovalRuleCreate  = "approval_rule.create"
	ActionApprovalRuleUpdate  = "approval_rule.update"
	ActionApprovalRuleArchive = "approval_rule.archive"
	ActionApprovalRuleRestore = "approval_rule.restore"
)

// Limits on approval rules.
const (
	// MaxApprovalRuleReasonLength is the most characters a rule's reason
	// may have.
	MaxApprovalRuleReasonLength = 500
	// MaxApprovalRuleEnvironments is the most Environments a rule may name.
	MaxApprovalRuleEnvironments = 100
)

// Built-in rules policy applies, named in the decisions they make.
const (
	// RuleApprover refuses a decider who is not a human user, or who asked
	// for the approval, directly or through an agent Session.
	RuleApprover = "builtin.approver"
	// RuleAgentSessionDeployment makes a Deployment an agent Session
	// requests wait for a person's approval (ADR 0007).
	RuleAgentSessionDeployment = "builtin.agent_session_deployment"
	// RuleAgentSessionAdministration refuses agent Sessions the permissions
	// in agentSessionAdministration and the actions in
	// agentSessionAdministrationActions, whatever their delegator holds.
	RuleAgentSessionAdministration = "builtin.agent_session_administration"
)

// The built-in rules name other capabilities' permissions and actions as
// strings: those capabilities import policy, so policy cannot import them.
const (
	permissionDeploymentCreate = "deployment.create"
	actionDeploymentCreate     = "deployment.create"
)

// agentSessionAdministration holds the permissions no agent Session may
// use: they change who holds access, mint credentials that outlive the
// Session, govern credentials, or change the Organization itself.
// cluster.manage and worker_pool.manage mint enrolment tokens that can
// be exchanged for renewable workload credentials.
var agentSessionAdministration = map[string]bool{
	"grant.manage":             true,
	"owner.manage":             true,
	"team.manage":              true,
	"agent.manage":             true,
	"service_account.manage":   true,
	"identity_provider.manage": true,
	"organization.manage":      true,
	"organization.delete":      true,
	"billing.manage":           true,
	"secret_store.manage":      true,
	"connection.manage":        true,
	"cluster.manage":           true,
	"worker_pool.manage":       true,
	"sandbox_profile.manage":   true,
}

// agentSessionAdministrationActions holds the actions no agent Session may
// take, for permissions it may otherwise use. An approval rule decides what
// waits for a person, so a Session could otherwise remove the rule its own
// work, or its delegator's, would wait for.
var agentSessionAdministrationActions = map[string]bool{
	ActionApprovalRuleCreate:  true,
	ActionApprovalRuleUpdate:  true,
	ActionApprovalRuleArchive: true,
	ActionApprovalRuleRestore: true,
}

// Aggregate types name the domain objects that raise events.
const (
	AggregateSettingLock     = "policy.SettingLock"
	AggregateApprovalRequest = "policy.ApprovalRequest"
	AggregateApprovalRule    = "policy.ApprovalRule"
)

// Audit event types this capability emits.
const (
	EventSettingLockAdded   = "setting_lock.added"
	EventSettingLockRemoved = "setting_lock.removed"

	EventApprovalRequestCreated   = "approval_request.created"
	EventApprovalRequestApproved  = "approval_request.approved"
	EventApprovalRequestRejected  = "approval_request.rejected"
	EventApprovalRequestCancelled = "approval_request.cancelled"

	EventApprovalRuleCreated  = "approval_rule.created"
	EventApprovalRuleUpdated  = "approval_rule.updated"
	EventApprovalRuleArchived = "approval_rule.archived"
	EventApprovalRuleRestored = "approval_rule.restored"
)
