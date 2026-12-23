package policy

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

type iamAnswer authorization.Outcome

func (o iamAnswer) Authorize(context.Context, authorization.Request) (authorization.Decision, error) {
	return authorization.Decision{ID: authorization.NewDecisionID(), Outcome: authorization.Outcome(o)}, nil
}

// ruleList is an in-memory ApprovalRules over rules in the order the
// repository reads them, rules that exempt the Deployment last.
type ruleList []*ApprovalRule

func (l ruleList) MatchDeploymentRule(_ context.Context, _ string, f DeploymentFacts) (*ApprovalRule, error) {
	var exempting *ApprovalRule
	for _, r := range l {
		switch {
		case !r.Matches(RuleActionDeploymentCreate, f):
		case !r.Exempts(f):
			return r, nil
		case exempting == nil:
			exempting = r
		}
	}
	return exempting, nil
}

type requestReader struct{ r *ApprovalRequest }

func (f requestReader) GetApprovalRequest(context.Context, string, string) (*ApprovalRequest, error) {
	return f.r, nil
}

func TestAuthorizerApproverRule(t *testing.T) {
	r := newTestRequest(t)
	grace := identity.Actor{PrincipalID: "prn_grace", Kind: identity.ActorUser}
	decide := func(iam authorization.Outcome, actor identity.Actor, action string) authorization.Decision {
		t.Helper()
		d, err := NewAuthorizer(iamAnswer(iam), requestReader{r}, nil).Authorize(context.Background(), authorization.Request{
			Actor: actor, Action: action, Proposal: DecisionProposal{ApprovalRequestID: r.ID()},
		})
		require.NoError(t, err)
		return d
	}

	approved := decide(authorization.OutcomeAllow, grace, ActionApprovalApprove)
	assert.Equal(t, authorization.OutcomeAllow, approved.Outcome)
	assert.Equal(t, "prn_grace", approved.ApprovedByPrincipalID, "an approval names the approver")
	rejected := decide(authorization.OutcomeAllow, grace, ActionApprovalReject)
	assert.Equal(t, authorization.OutcomeAllow, rejected.Outcome)
	assert.Empty(t, rejected.ApprovedByPrincipalID)

	for name, c := range map[string]struct {
		iam   authorization.Outcome
		actor identity.Actor
	}{
		"the person the session acts for": {authorization.OutcomeAllow, identity.Actor{PrincipalID: "prn_ada", Kind: identity.ActorUser}},
		"a service account":               {authorization.OutcomeAllow, identity.Actor{PrincipalID: "prn_ci", Kind: identity.ActorServiceAccount}},
		"a decision that would wait":      {authorization.OutcomeRequiresApproval, grace},
	} {
		t.Run(name, func(t *testing.T) {
			d := decide(c.iam, c.actor, ActionApprovalApprove)
			assert.Equal(t, authorization.OutcomeDeny, d.Outcome)
			assert.Equal(t, RuleApprover, d.Rule)
		})
	}
	assert.Equal(t, authorization.OutcomeDeny, decide(authorization.OutcomeDeny, grace, ActionApprovalApprove).Outcome,
		"IAM's denial stands")
}

func TestAuthorizerAgentSessionRules(t *testing.T) {
	agent := identity.Actor{PrincipalID: "prn_agent", Kind: identity.ActorAgentSession, SessionID: "ses_1"}
	ada := identity.Actor{PrincipalID: "prn_ada", Kind: identity.ActorUser}
	cases := []struct {
		name               string
		actor              identity.Actor
		permission, action string
		outcome            authorization.Outcome
		rule               string
	}{
		{"an agent session's deployment waits", agent, "deployment.create", "deployment.create", authorization.OutcomeRequiresApproval, RuleAgentSessionDeployment},
		{"a person's deployment does not", ada, "deployment.create", "deployment.create", authorization.OutcomeAllow, ""},
		{"reading the application for it does not", agent, "application.read", "deployment.create", authorization.OutcomeAllow, ""},
		{"cancelling a deployment does not", agent, "deployment.create", "deployment.cancel", authorization.OutcomeAllow, ""},
		{"an agent session cannot grant access", agent, "grant.manage", "grant.create", authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"nor mint API tokens", agent, "service_account.manage", "api_token.create", authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"nor enrol a Cluster's agent", agent, "cluster.manage", "cluster.create_enrolment", authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"nor widen sandbox egress", agent, "sandbox_profile.manage", "sandbox_profile.update", authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"nor enrol a worker", agent, "worker_pool.manage", "worker_pool.create_enrolment", authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"a person can", ada, "grant.manage", "grant.create", authorization.OutcomeAllow, ""},
		{"an agent session cannot archive an approval rule", agent, PermissionPolicyManage, ActionApprovalRuleArchive, authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"nor create one", agent, PermissionPolicyManage, ActionApprovalRuleCreate, authorization.OutcomeDeny, RuleAgentSessionAdministration},
		{"but can list them", agent, PermissionPolicyRead, ActionApprovalRuleList, authorization.OutcomeAllow, ""},
		{"a person can archive one", ada, PermissionPolicyManage, ActionApprovalRuleArchive, authorization.OutcomeAllow, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := NewAuthorizer(iamAnswer(authorization.OutcomeAllow), requestReader{}, nil).Authorize(context.Background(), authorization.Request{
				Actor: tc.actor, Permission: tc.permission, Action: tc.action,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.outcome, d.Outcome)
			assert.Equal(t, tc.rule, d.Rule)
		})
	}
}

func TestAuthorizerApprovalRules(t *testing.T) {
	prod := DeploymentFacts{WorkspaceID: "wsp_a", EnvironmentID: "env_prod", EnvironmentTier: TierProduction}
	staging := DeploymentFacts{WorkspaceID: "wsp_a", EnvironmentID: "env_staging", EnvironmentTier: TierStaging}
	rule := newTestRule(t, NewApprovalRuleProps{EnvironmentTiers: []EnvironmentTier{TierProduction}, Reason: "Production needs a second person"})
	rules := ruleList{rule}
	ada := identity.Actor{PrincipalID: "prn_ada", Kind: identity.ActorUser}
	ci := identity.Actor{PrincipalID: "prn_ci", Kind: identity.ActorServiceAccount}
	agent := identity.Actor{PrincipalID: "prn_agent", Kind: identity.ActorAgentSession, SessionID: "ses_1"}
	deploy := func(iam authorization.Outcome, actor identity.Actor, permission string, facts DeploymentFacts) (authorization.Decision, error) {
		return NewAuthorizer(iamAnswer(iam), requestReader{}, rules).Authorize(context.Background(), authorization.Request{
			Actor: actor, Permission: permission, Action: "deployment.create", OrganizationID: "org_a",
			ResourceID: facts.EnvironmentID, Proposal: facts,
		})
	}

	for name, actor := range map[string]identity.Actor{"a user's": ada, "a service account's": ci} {
		t.Run(name+" deployment to production waits", func(t *testing.T) {
			d, err := deploy(authorization.OutcomeAllow, actor, "deployment.create", prod)
			require.NoError(t, err)
			assert.Equal(t, authorization.OutcomeRequiresApproval, d.Outcome)
			assert.Equal(t, rule.ID(), d.Rule)
			assert.Equal(t, "Production needs a second person", d.Reason)
		})
	}

	d, err := deploy(authorization.OutcomeAllow, ada, "deployment.create", staging)
	require.NoError(t, err)
	assert.Equal(t, authorization.OutcomeAllow, d.Outcome, "a deployment no rule matches goes ahead")

	d, err = deploy(authorization.OutcomeAllow, ada, "application.read", prod)
	require.NoError(t, err)
	assert.Equal(t, authorization.OutcomeAllow, d.Outcome, "reading the application for a deployment never waits")

	d, err = deploy(authorization.OutcomeDeny, ada, "deployment.create", prod)
	require.NoError(t, err)
	assert.Equal(t, authorization.OutcomeDeny, d.Outcome, "a rule never allows what IAM refused")

	d, err = deploy(authorization.OutcomeAllow, agent, "deployment.create", prod)
	require.NoError(t, err)
	assert.Equal(t, RuleAgentSessionDeployment, d.Rule, "the built-in rule comes first")

	_, err = NewAuthorizer(iamAnswer(authorization.OutcomeAllow), requestReader{}, rules).Authorize(context.Background(), authorization.Request{
		Actor: ada, Permission: "deployment.create", Action: "deployment.create", OrganizationID: "org_a", ResourceID: "env_staging", Proposal: prod,
	})
	assert.Error(t, err, "facts about another environment are refused")

	t.Run("a rollback to the previous release", func(t *testing.T) {
		rollback := prod
		rollback.Rollback = true
		lenient := newTestRule(t, NewApprovalRuleProps{EnvironmentTiers: []EnvironmentTier{TierProduction}, ExemptRollbacks: true})
		rules = ruleList{lenient}
		d, err := deploy(authorization.OutcomeAllow, ada, "deployment.create", rollback)
		require.NoError(t, err)
		assert.Equal(t, authorization.OutcomeAllow, d.Outcome, "goes ahead when every rule that matches exempts it")
		assert.Equal(t, lenient.ID(), d.Rule, "and the decision names the rule that exempted it")

		d, err = deploy(authorization.OutcomeAllow, ada, "deployment.create", prod)
		require.NoError(t, err)
		assert.Equal(t, authorization.OutcomeRequiresApproval, d.Outcome, "a rollout still waits")

		rules = ruleList{lenient, rule}
		d, err = deploy(authorization.OutcomeAllow, ada, "deployment.create", rollback)
		require.NoError(t, err)
		assert.Equal(t, authorization.OutcomeRequiresApproval, d.Outcome, "a rule that does not exempt it still applies")
		assert.Equal(t, rule.ID(), d.Rule)

		rules = ruleList{lenient}
		d, err = deploy(authorization.OutcomeAllow, agent, "deployment.create", rollback)
		require.NoError(t, err)
		assert.Equal(t, authorization.OutcomeRequiresApproval, d.Outcome, "an agent Session's rollback waits for a person")
		assert.Equal(t, RuleAgentSessionDeployment, d.Rule)
	})
}
