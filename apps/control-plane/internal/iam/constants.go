package iam

import "time"

// Limits on what one record may hold. Text lengths match the columns.
const (
	maxNameLength         = 255
	maxDomainLength       = 253
	maxSubjectLength      = 512
	maxTokenPrefixLength  = 16
	maxPoolLength         = 255
	maxExternalIDLength   = 255
	maxClientIDLength     = 2048
	maxKeyIDLength        = 255
	maxReferenceLength    = 30
	maxMetadataEntries    = 50
	maxRedirectURIs       = 20
	maxScopes             = 50
	minCodeChallengeChars = 43
	maxCodeChallengeChars = 128
)

// Aggregate types name the domain objects that raise events. An envelope
// carries the type and ID of the object whose change raised it.
const (
	AggregateOrganization            = "iam.Organization"
	AggregateAccount                 = "iam.Account"
	AggregatePasswordCredential      = "iam.PasswordCredential"
	AggregateUser                    = "iam.User"
	AggregateAgent                   = "iam.Agent"
	AggregateAgentSession            = "iam.AgentSession"
	AggregateServiceAccount          = "iam.ServiceAccount"
	AggregateAPIToken                = "iam.APIToken"
	AggregateIdentityProvider        = "iam.IdentityProvider"
	AggregateExternalIdentity        = "iam.ExternalIdentity"
	AggregateAccountIdentity         = "iam.AccountIdentity"
	AggregateLinkedAccount           = "iam.LinkedAccount"
	AggregateGrant                   = "iam.Grant"
	AggregateWorkload                = "iam.Workload"
	AggregateWorkloadCredential      = "iam.WorkloadCredential"
	AggregateWorkloadEnrollmentToken = "iam.WorkloadEnrollmentToken"
	AggregateOAuthClient             = "iam.OAuthClient"
	AggregateAuthorizationCode       = "iam.OAuthAuthorizationCode"
	AggregateRefreshToken            = "iam.OAuthRefreshToken"
)

// Permissions IAM asks the authorizer about for the Organization itself,
// checked on its root resource. Every built-in role reads it; owners and
// admins manage it.
const (
	PermissionOrganizationRead   = "organization.read"
	PermissionOrganizationManage = "organization.manage"
	// PermissionSessionTokenExchange trades an agent Session's token for one
	// the API accepts. Only the gateway holds it, as a platform workload.
	PermissionSessionTokenExchange = "iam.session_token.exchange"
	// PermissionUserRead lists the Organization's people, with their emails.
	PermissionUserRead = "user.read"
	// PermissionPrincipalRead names principals by ID, whatever their kind,
	// with no emails or credentials.
	PermissionPrincipalRead = "principal.read"
	// PermissionGrantRead lists the grants on a resource; PermissionGrantManage
	// grants and removes roles on it. Granting or removing the owner role
	// also needs PermissionOwnerManage, which only owners hold.
	PermissionGrantRead   = "grant.read"
	PermissionGrantManage = "grant.manage"
	// PermissionServiceAccountRead lists service accounts and their tokens'
	// names; PermissionServiceAccountManage creates them, issues and revokes
	// their API tokens, and suspends them.
	PermissionServiceAccountRead   = "service_account.read"
	PermissionServiceAccountManage = "service_account.manage"
	// PermissionAgentRead lists Agents; PermissionAgentManage creates them,
	// changes their identity, and suspends or reactivates them. Agents are
	// IAM principals that can hold grants, so this is separate from
	// managing Teams.
	PermissionAgentRead   = "agent.read"
	PermissionAgentManage = "agent.manage"
	// PermissionLinkedAccountRead lets a user see, connect, and disconnect
	// their own linked accounts, and nobody else's. Every role holds it: a
	// link says who someone is at a provider and gives them no access.
	PermissionLinkedAccountRead = "linked_account.read"
)

// LinkedAccountTTL bounds connecting an account, from starting it to coming
// back from the provider.
const LinkedAccountTTL = 30 * time.Minute

// Actions name what an actor asks the authorizer to allow. Policy rules and
// approval requests match on them, and they appear in its decisions.
const (
	ActionOrganizationRead   = "organization.read"
	ActionOrganizationUpdate = "organization.update"
	ActionPeopleList         = "people.list"
	ActionPrincipalList      = "principal.list"
	ActionGrantList          = "grant.list"
	ActionGrantCreate        = "grant.create"
	ActionGrantRemove        = "grant.remove"
	// ActionPermissionCheck asks whether the caller holds a permission, so
	// a frontend offers only what the caller may do. It changes nothing.
	ActionPermissionCheck = "permission.check"

	ActionServiceAccountCreate     = "service_account.create"
	ActionServiceAccountList       = "service_account.list"
	ActionServiceAccountRead       = "service_account.read"
	ActionServiceAccountSuspend    = "service_account.suspend"
	ActionServiceAccountReactivate = "service_account.reactivate"
	ActionAPITokenCreate           = "api_token.create"
	ActionAPITokenList             = "api_token.list"
	ActionAPITokenRevoke           = "api_token.revoke"

	ActionLinkedAccountList       = "linked_account.list"
	ActionLinkedAccountConnect    = "linked_account.connect"
	ActionLinkedAccountDisconnect = "linked_account.disconnect"
)

// Audit event types IAM emits.
const (
	EventOrganizationUpdated = "organization.updated"
	EventGrantCreated        = "grant.created"
	EventGrantRemoved        = "grant.removed"

	EventServiceAccountCreated     = "service_account.created"
	EventServiceAccountSuspended   = "service_account.suspended"
	EventServiceAccountReactivated = "service_account.reactivated"
	EventAPITokenCreated           = "api_token.created"
	EventAPITokenRevoked           = "api_token.revoked"

	EventLinkedAccountConnected    = "linked_account.connected"
	EventLinkedAccountDisconnected = "linked_account.disconnected"

	EventWorkloadEnrollmentCreated  = "workload_enrollment.created"
	EventWorkloadEnrollmentRedeemed = "workload_enrollment.redeemed"
	// EventWorkloadEnrollmentRefused records a redeem refused because the
	// workload identity already serves another Cluster.
	EventWorkloadEnrollmentRefused  = "workload_enrollment.refused"
	EventWorkloadCredentialRenewed  = "workload_credential.renewed"
	EventAgentUpdated               = "agent.updated"
	EventAgentSuspended             = "agent.suspended"
	EventAgentReactivated           = "agent.reactivated"
	EventAgentSessionCreated        = "agent_session.created"
	EventAgentSessionTokenIssued    = "agent_session.token_issued"
	EventAgentSessionRevoked        = "agent_session.revoked"
	EventAgentSessionTokenExchanged = "agent_session.token_exchanged"
)
