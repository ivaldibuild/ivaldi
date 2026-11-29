package approvalrules

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
)

var production = []policy.EnvironmentTier{policy.TierProduction}

func TestNewApprovalRuleServiceRequiresEveryDependency(t *testing.T) {
	s := newStore()
	all := s.options(&authorizer{})
	for i := range all {
		opts := append(append([]ApprovalRuleServiceOption(nil), all[:i]...), all[i+1:]...)
		_, err := NewApprovalRuleService(opts...)
		assert.Error(t, err, "without option %d", i)
	}
	_, err := NewApprovalRuleService(all...)
	assert.NoError(t, err)
}

func TestTheServiceRefusesAChangeThatWasNotAuthorized(t *testing.T) {
	w := newWorld(t)
	svc := &service{rules: w.store, environments: w.store, workspaces: w.store, w: change.Writer{Tx: w.store, Outbox: outboxLog{w.store}, Audit: auditLog{w.store}}}

	_, err := svc.CreateApprovalRule(context.Background(), ada, policy.CreateApprovalRuleInput{
		Scope: w.orgScope(), Action: policy.RuleActionDeploymentCreate, EnvironmentTiers: production,
	})

	require.ErrorIs(t, err, change.ErrUnauthorized)
	assert.Empty(t, w.Rules, "nothing is written without a decision")
}

// Each operation is authorized at the rule's level, so changing an
// Organization's rule needs policy.manage on the Organization, which a
// Workspace admin does not hold.
func TestOperationsAreAuthorizedOnTheRuleLevel(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	orgRule := w.create(t, policy.CreateApprovalRuleInput{Scope: w.orgScope(), EnvironmentTiers: production})
	create := policy.CreateApprovalRuleInput{Scope: w.wsScope(), Action: policy.RuleActionDeploymentCreate, EnvironmentTiers: production}
	update := policy.UpdateApprovalRuleInput{OrganizationID: org, RuleID: orgRule.ID(), UpdateApprovalRuleProps: policy.UpdateApprovalRuleProps{Reason: new("x")}}

	cases := []struct {
		name                      string
		call                      func() error
		permission, resource, act string
	}{
		{"create at a workspace", func() error { _, err := w.svc.CreateApprovalRule(ctx, ada, create); return err },
			policy.PermissionPolicyManage, w.ws.ID(), policy.ActionApprovalRuleCreate},
		{"list a workspace's", func() error {
			_, err := w.svc.ListApprovalRules(ctx, ada, policy.ListApprovalRulesQuery{OrganizationID: org, WorkspaceID: w.ws.ID()})
			return err
		}, policy.PermissionPolicyRead, w.ws.ID(), policy.ActionApprovalRuleList},
		{"get an organization's", func() error { _, err := w.svc.GetApprovalRule(ctx, ada, org, orgRule.ID()); return err },
			policy.PermissionPolicyRead, org, policy.ActionApprovalRuleRead},
		{"update an organization's", func() error { _, err := w.svc.UpdateApprovalRule(ctx, ada, update); return err },
			policy.PermissionPolicyManage, org, policy.ActionApprovalRuleUpdate},
		{"archive an organization's", func() error { _, err := w.svc.ArchiveApprovalRule(ctx, ada, org, orgRule.ID()); return err },
			policy.PermissionPolicyManage, org, policy.ActionApprovalRuleArchive},
		{"restore an organization's", func() error { _, err := w.svc.RestoreApprovalRule(ctx, ada, org, orgRule.ID()); return err },
			policy.PermissionPolicyManage, org, policy.ActionApprovalRuleRestore},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w.authz.asked = nil
			require.NoError(t, tc.call())
			require.Len(t, w.authz.asked, 1)
			got := w.authz.asked[0]
			assert.Equal(t, []string{tc.permission, tc.resource, tc.act}, []string{got.Permission, got.ResourceID, got.Action})
		})
	}

	w.authz.decide = func(req authorization.Request) authorization.Decision {
		if req.ResourceID == org && req.Permission == policy.PermissionPolicyManage {
			return authorization.Decision{ID: "dec-deny", Outcome: authorization.OutcomeDeny}
		}
		return authorization.Decision{ID: "dec-allow", Outcome: authorization.OutcomeAllow}
	}
	_, err := w.svc.ArchiveApprovalRule(ctx, ada, org, orgRule.ID())
	require.ErrorIs(t, err, authorization.ErrDenied, "a Workspace admin cannot archive the Organization's rule")
	assert.Nil(t, w.Rules[orgRule.ID()].ArchivedAt)
}

func TestCreateApprovalRule(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	r, err := w.svc.CreateApprovalRule(ctx, ada, policy.CreateApprovalRuleInput{
		Scope: w.wsScope(), Action: policy.RuleActionDeploymentCreate, EnvironmentIDs: []string{"env_prd"}, Reason: "Second person",
	})
	require.NoError(t, err)
	assert.Equal(t, w.ws.ID(), r.WorkspaceID())
	assert.Equal(t, "prn_ada", w.Rules[r.ID()].CreatedByPrincipalID)
	assert.Equal(t, []string{policy.EventApprovalRuleCreated}, w.auditTypes())
	require.Len(t, w.Events, 1)
	assert.Equal(t, "policy.v1.approval_rule.created", w.Events[0].Type)

	refused := map[string]struct {
		scope policy.RuleScope
		ids   []string
		err   error
	}{
		"an unknown environment":          {w.wsScope(), []string{"env_missing"}, policy.ErrInvalid},
		"an archived environment":         {w.wsScope(), []string{"env_old"}, policy.ErrInvalid},
		"another workspace's environment": {w.wsScope(), []string{"env_other"}, policy.ErrInvalid},
		"an archived workspace":           {policy.WorkspaceRuleScope(org, w.archived.ID()), nil, policy.ErrArchived},
		"an unknown workspace":            {policy.WorkspaceRuleScope(org, "wsp_missing"), nil, policy.ErrNotFound},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := w.svc.CreateApprovalRule(ctx, ada, policy.CreateApprovalRuleInput{
				Scope: tc.scope, Action: policy.RuleActionDeploymentCreate, EnvironmentTiers: production, EnvironmentIDs: tc.ids,
			})
			assert.ErrorIs(t, err, tc.err)
		})
	}

	orgRule, err := w.svc.CreateApprovalRule(ctx, ada, policy.CreateApprovalRuleInput{
		Scope: w.orgScope(), Action: policy.RuleActionDeploymentCreate, EnvironmentIDs: []string{"env_prd", "env_other"},
	})
	require.NoError(t, err, "an Organization rule may name any of its Environments")
	assert.Equal(t, []string{"env_other", "env_prd"}, orgRule.EnvironmentIDs())
}

// An Environment a rule names may be archived later; the rule can still be
// changed, but cannot add an archived one.
func TestUpdateApprovalRuleChecksOnlyWhatItAdds(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	r := w.create(t, policy.CreateApprovalRuleInput{Scope: w.wsScope(), EnvironmentIDs: []string{"env_prd"}})
	w.environment("env_prd", w.ws.ID(), true)

	updated, err := w.svc.UpdateApprovalRule(ctx, ada, policy.UpdateApprovalRuleInput{
		OrganizationID: org, RuleID: r.ID(), UpdateApprovalRuleProps: policy.UpdateApprovalRuleProps{Reason: new("Second person")},
	})
	require.NoError(t, err)
	assert.Equal(t, "Second person", updated.Reason())
	assert.Equal(t, []string{policy.EventApprovalRuleUpdated}, w.auditTypes())

	_, err = w.svc.UpdateApprovalRule(ctx, ada, policy.UpdateApprovalRuleInput{
		OrganizationID: org, RuleID: r.ID(), UpdateApprovalRuleProps: policy.UpdateApprovalRuleProps{EnvironmentIDs: new([]string{"env_prd", "env_old"})},
	})
	assert.ErrorIs(t, err, policy.ErrInvalid)
	assert.Equal(t, []string{"env_prd"}, w.Rules[r.ID()].EnvironmentIDs, "nothing changed")
}

func TestArchiveAndRestoreApprovalRule(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	r := w.create(t, policy.CreateApprovalRuleInput{Scope: w.orgScope(), EnvironmentTiers: production})

	for range 2 {
		archived, err := w.svc.ArchiveApprovalRule(ctx, ada, org, r.ID())
		require.NoError(t, err)
		assert.True(t, archived.Archived())
	}
	assert.Equal(t, []string{policy.EventApprovalRuleArchived}, w.auditTypes(), "archiving twice records once")

	page, err := w.svc.ListApprovalRules(ctx, ada, policy.ListApprovalRulesQuery{OrganizationID: org})
	require.NoError(t, err)
	assert.Empty(t, page.Items, "an archived rule is not listed unless asked")

	restored, err := w.svc.RestoreApprovalRule(ctx, ada, org, r.ID())
	require.NoError(t, err)
	assert.False(t, restored.Archived())
	assert.Equal(t, []string{policy.EventApprovalRuleArchived, policy.EventApprovalRuleRestored}, w.auditTypes())
}
