package postgres

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy/migrations"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

func newRule(t *testing.T, scope policy.RuleScope, tiers []policy.EnvironmentTier, ids ...string) *policy.ApprovalRule {
	t.Helper()
	r, err := policy.NewApprovalRule(policy.NewApprovalRuleProps{
		Scope: scope, Action: policy.RuleActionDeploymentCreate, EnvironmentTiers: tiers, EnvironmentIDs: ids,
		Reason: "Second person", CreatedByPrincipalID: "prn_ada",
	}, nil)
	require.NoError(t, err)
	return r
}

func ruleIDs(page *pagination.Result[*policy.ApprovalRule]) []string {
	out := make([]string, 0, len(page.Items))
	for _, r := range page.Items {
		out = append(out, r.ID())
	}
	return out
}

func TestApprovalRuleRepository(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	clock.Fix(t, t0)
	ctx := context.Background()
	repo := NewApprovalRuleRepository(db)
	production := []policy.EnvironmentTier{policy.TierProduction}

	orgRule := newRule(t, policy.OrganizationRuleScope(orgA), production)
	clock.Fix(t, t0.Add(1))
	wsRule := newRule(t, policy.WorkspaceRuleScope(orgA, wsA), nil, "env_b", "env_a")
	clock.Fix(t, t0.Add(2))
	otherWS := newRule(t, policy.WorkspaceRuleScope(orgA, wsB), production)
	otherOrg := newRule(t, policy.OrganizationRuleScope(orgB), production)
	for _, r := range []*policy.ApprovalRule{orgRule, wsRule, otherWS, otherOrg} {
		require.NoError(t, repo.CreateApprovalRule(ctx, r))
	}

	t.Run("round trip", func(t *testing.T) {
		for _, want := range []*policy.ApprovalRule{orgRule, wsRule} {
			got, err := repo.GetApprovalRule(ctx, orgA, want.ID())
			require.NoError(t, err)
			assert.Equal(t, want.Snapshot(), got.Snapshot())
			assert.Empty(t, got.PullEvents(), "a rebuilt rule records nothing")
		}
		_, err := repo.GetApprovalRule(ctx, orgB, orgRule.ID())
		assert.ErrorIs(t, err, policy.ErrNotFound, "another organization sees nothing")
	})

	t.Run("list in effect at a level", func(t *testing.T) {
		page, err := repo.ListApprovalRules(ctx, policy.ListApprovalRulesQuery{OrganizationID: orgA, WorkspaceID: wsA})
		require.NoError(t, err)
		assert.Equal(t, []string{orgRule.ID(), wsRule.ID()}, ruleIDs(page), "the organization's and the workspace's, oldest first")

		page, err = repo.ListApprovalRules(ctx, policy.ListApprovalRulesQuery{OrganizationID: orgA})
		require.NoError(t, err)
		assert.Equal(t, []string{orgRule.ID()}, ruleIDs(page), "the organization's alone")
	})

	t.Run("update and archive", func(t *testing.T) {
		r, err := repo.GetApprovalRuleForUpdate(ctx, orgA, wsRule.ID())
		require.NoError(t, err)
		require.NoError(t, r.Update(policy.UpdateApprovalRuleProps{EnvironmentTiers: new(production), Reason: new("")}))
		r.Archive("prn_grace")
		require.NoError(t, repo.UpdateApprovalRule(ctx, r))

		got, err := repo.GetApprovalRule(ctx, orgA, wsRule.ID())
		require.NoError(t, err)
		assert.Equal(t, r.Snapshot(), got.Snapshot())

		page, err := repo.ListApprovalRules(ctx, policy.ListApprovalRulesQuery{OrganizationID: orgA, WorkspaceID: wsA})
		require.NoError(t, err)
		assert.Equal(t, []string{orgRule.ID()}, ruleIDs(page), "an archived rule is left out")
		page, err = repo.ListApprovalRules(ctx, policy.ListApprovalRulesQuery{OrganizationID: orgA, WorkspaceID: wsA, IncludeArchived: true})
		require.NoError(t, err)
		assert.Equal(t, []string{orgRule.ID(), wsRule.ID()}, ruleIDs(page), "unless asked for")

		assert.ErrorIs(t, repo.UpdateApprovalRule(ctx, newRule(t, policy.OrganizationRuleScope(orgA), production)), policy.ErrNotFound)
	})

	t.Run("the table checks what a rule matches", func(t *testing.T) {
		err := db.Exec("INSERT INTO policy.approval_rules (id, organization_id, action, environment_tiers, created_by_principal_id) VALUES ('arl_x', ?, 'deployment.create', '{prod}', 'prn_ada')", orgA).Error
		assert.ErrorIs(t, translate(err), policy.ErrInvalid, "an unknown tier")
		err = db.Exec("INSERT INTO policy.approval_rules (id, organization_id, action, created_by_principal_id) VALUES ('arl_y', ?, 'deployment.create', 'prn_ada')", orgA).Error
		assert.ErrorIs(t, translate(err), policy.ErrInvalid, "nothing to match")
	})
}

func TestMatchDeploymentRule(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	clock.Fix(t, t0)
	ctx := context.Background()
	repo, rules := NewApprovalRuleRepository(db), NewApprovalRules(db)
	production := []policy.EnvironmentTier{policy.TierProduction}

	wsRule := newRule(t, policy.WorkspaceRuleScope(orgA, wsA), production)
	clock.Fix(t, t0.Add(1))
	orgRule := newRule(t, policy.OrganizationRuleScope(orgA), production)
	byID := newRule(t, policy.WorkspaceRuleScope(orgA, wsA), nil, "env_staging")
	archived := newRule(t, policy.OrganizationRuleScope(orgA), []policy.EnvironmentTier{policy.TierDevelopment})
	archived.Archive("prn_ada")
	for _, r := range []*policy.ApprovalRule{wsRule, orgRule, byID, archived} {
		require.NoError(t, repo.CreateApprovalRule(ctx, r))
	}
	match := func(organizationID string, f policy.DeploymentFacts) string {
		t.Helper()
		r, err := rules.MatchDeploymentRule(ctx, organizationID, f)
		require.NoError(t, err)
		if r == nil {
			return ""
		}
		return r.ID()
	}

	prodA := policy.DeploymentFacts{WorkspaceID: wsA, EnvironmentID: "env_prod", EnvironmentTier: policy.TierProduction}
	assert.Equal(t, orgRule.ID(), match(orgA, prodA), "the organization's rule before the workspace's, though newer")
	prodB := policy.DeploymentFacts{WorkspaceID: wsB, EnvironmentID: "env_prod_b", EnvironmentTier: policy.TierProduction}
	assert.Equal(t, orgRule.ID(), match(orgA, prodB), "an organization rule applies in every workspace")
	staging := policy.DeploymentFacts{WorkspaceID: wsA, EnvironmentID: "env_staging", EnvironmentTier: policy.TierStaging}
	assert.Equal(t, byID.ID(), match(orgA, staging), "a rule matches an environment it names")
	staging.WorkspaceID = wsB
	assert.Empty(t, match(orgA, staging), "a workspace rule applies only in its workspace")
	dev := policy.DeploymentFacts{WorkspaceID: wsA, EnvironmentID: "env_dev", EnvironmentTier: policy.TierDevelopment}
	assert.Empty(t, match(orgA, dev), "an archived rule matches nothing")
	assert.Empty(t, match(orgB, prodA), "another organization's rules never match")

	// Rules that exempt a rollback come after every rule that does not.
	clock.Fix(t, t0.Add(2))
	lenient := newRule(t, policy.OrganizationRuleScope(orgA), []policy.EnvironmentTier{policy.TierOther})
	require.NoError(t, lenient.Update(policy.UpdateApprovalRuleProps{ExemptRollbacks: new(true)}))
	clock.Fix(t, t0.Add(3))
	strict := newRule(t, policy.WorkspaceRuleScope(orgA, wsA), nil, "env_other")
	for _, r := range []*policy.ApprovalRule{lenient, strict} {
		require.NoError(t, repo.CreateApprovalRule(ctx, r))
	}
	other := policy.DeploymentFacts{WorkspaceID: wsA, EnvironmentID: "env_other", EnvironmentTier: policy.TierOther}
	assert.Equal(t, lenient.ID(), match(orgA, other), "a rollout: the organization's rule first")
	other.Rollback = true
	assert.Equal(t, strict.ID(), match(orgA, other), "a rollback: the rule that makes it wait first")
	other.WorkspaceID, other.EnvironmentID = wsB, "env_other_b"
	assert.Equal(t, lenient.ID(), match(orgA, other), "the exempting rule when no other matches")
}
