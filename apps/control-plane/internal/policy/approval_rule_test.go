package policy

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
)

func newTestRule(t *testing.T, p NewApprovalRuleProps) *ApprovalRule {
	t.Helper()
	if p.Scope.OrganizationID == "" {
		p.Scope = OrganizationRuleScope("org_a")
	}
	if p.Action == "" {
		p.Action = RuleActionDeploymentCreate
	}
	if p.CreatedByPrincipalID == "" {
		p.CreatedByPrincipalID = "prn_ada"
	}
	r, err := NewApprovalRule(p, nil)
	require.NoError(t, err)
	return r
}

func eventNames(r *ApprovalRule) []string {
	var out []string
	for _, e := range r.PullEvents() {
		out = append(out, e.EventName())
	}
	return out
}

// A rule keeps what it matches sorted and without duplicates, so two rules
// that match the same Environments compare equal.
func TestNewApprovalRule(t *testing.T) {
	clock.Fix(t, time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC))
	r := newTestRule(t, NewApprovalRuleProps{
		EnvironmentTiers: []EnvironmentTier{TierProduction, TierStaging, TierProduction},
		EnvironmentIDs:   []string{"env_b", "env_a", "env_b"},
		Reason:           "  Production needs a second person  ",
	})
	s := r.Snapshot()
	assert.Equal(t, []EnvironmentTier{TierProduction, TierStaging}, s.EnvironmentTiers)
	assert.Equal(t, []string{"env_a", "env_b"}, s.EnvironmentIDs)
	assert.Equal(t, "Production needs a second person", s.Reason)
	assert.Equal(t, []string{"policy.v1.approval_rule.created"}, eventNames(r))

	valid := func() NewApprovalRuleProps {
		return NewApprovalRuleProps{
			Scope: OrganizationRuleScope("org_a"), Action: RuleActionDeploymentCreate,
			EnvironmentTiers: []EnvironmentTier{TierProduction}, CreatedByPrincipalID: "prn_ada",
		}
	}
	invalid := map[string]func(*NewApprovalRuleProps){
		"another action":    func(p *NewApprovalRuleProps) { p.Action = "release.publish" },
		"an unknown tier":   func(p *NewApprovalRuleProps) { p.EnvironmentTiers = []EnvironmentTier{"prod"} },
		"nothing to match":  func(p *NewApprovalRuleProps) { p.EnvironmentTiers = nil },
		"an empty ID":       func(p *NewApprovalRuleProps) { p.EnvironmentIDs = []string{" "} },
		"too many to name":  func(p *NewApprovalRuleProps) { p.EnvironmentIDs = manyIDs(MaxApprovalRuleEnvironments + 1) },
		"too long a reason": func(p *NewApprovalRuleProps) { p.Reason = strings.Repeat("x", MaxApprovalRuleReasonLength+1) },
		"half archived":     func(p *NewApprovalRuleProps) { p.ArchivedAt = new(clock.Now()) },
		"no creator":        func(p *NewApprovalRuleProps) { p.CreatedByPrincipalID = "" },
		"no organization":   func(p *NewApprovalRuleProps) { p.Scope = RuleScope{WorkspaceID: "wsp_a"} },
	}
	for name, change := range invalid {
		t.Run(name, func(t *testing.T) {
			p := valid()
			change(&p)
			_, err := NewApprovalRule(p, nil)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func manyIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "env_" + strings.Repeat("a", i+1)
	}
	return out
}

func TestApprovalRuleChanges(t *testing.T) {
	clock.Fix(t, time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC))
	r := newTestRule(t, NewApprovalRuleProps{EnvironmentTiers: []EnvironmentTier{TierProduction}})
	r.PullEvents()

	require.NoError(t, r.Update(UpdateApprovalRuleProps{EnvironmentTiers: new([]EnvironmentTier{TierProduction})}))
	assert.Empty(t, eventNames(r), "nothing changed, so nothing is recorded")

	require.NoError(t, r.Update(UpdateApprovalRuleProps{EnvironmentIDs: new([]string{"env_a"}), Reason: new("Second person")}))
	assert.Equal(t, []string{"policy.v1.approval_rule.updated"}, eventNames(r))
	assert.Equal(t, []string{"env_a"}, r.EnvironmentIDs())

	require.NoError(t, r.Update(UpdateApprovalRuleProps{ExemptRollbacks: new(true)}))
	assert.Equal(t, []string{"policy.v1.approval_rule.updated"}, eventNames(r))
	assert.True(t, r.Snapshot().ExemptRollbacks)
	require.NoError(t, r.Update(UpdateApprovalRuleProps{Reason: new("Second person")}))
	assert.True(t, r.ExemptRollbacks(), "a field left out stays as it is")

	err := r.Update(UpdateApprovalRuleProps{EnvironmentTiers: new([]EnvironmentTier{}), EnvironmentIDs: new([]string{})})
	assert.ErrorIs(t, err, ErrInvalid, "a rule must still match something")
	assert.Equal(t, []string{"env_a"}, r.EnvironmentIDs(), "and nothing changes")

	r.Archive("prn_grace")
	r.Archive("prn_grace")
	assert.Equal(t, []string{"policy.v1.approval_rule.archived"}, eventNames(r), "archiving twice records once")
	assert.Equal(t, "prn_grace", *r.Snapshot().ArchivedByPrincipalID)
	assert.ErrorIs(t, r.Update(UpdateApprovalRuleProps{Reason: new("x")}), ErrArchived)

	r.Restore()
	assert.Equal(t, []string{"policy.v1.approval_rule.restored"}, eventNames(r))
	assert.Nil(t, r.Snapshot().ArchivedAt)
	assert.Nil(t, r.Snapshot().ArchivedByPrincipalID)
}

func TestApprovalRuleMatches(t *testing.T) {
	prod := DeploymentFacts{WorkspaceID: "wsp_a", EnvironmentID: "env_prod", EnvironmentTier: TierProduction}
	staging := DeploymentFacts{WorkspaceID: "wsp_a", EnvironmentID: "env_staging", EnvironmentTier: TierStaging}
	elsewhere := DeploymentFacts{WorkspaceID: "wsp_b", EnvironmentID: "env_other", EnvironmentTier: TierProduction}

	byTier := newTestRule(t, NewApprovalRuleProps{EnvironmentTiers: []EnvironmentTier{TierProduction}})
	assert.True(t, byTier.Matches(RuleActionDeploymentCreate, prod))
	assert.True(t, byTier.Matches(RuleActionDeploymentCreate, elsewhere), "an Organization rule applies in every Workspace")
	assert.False(t, byTier.Matches(RuleActionDeploymentCreate, staging))
	assert.Equal(t, "deployments to production environments need approval", byTier.DecisionReason(prod))

	byID := newTestRule(t, NewApprovalRuleProps{
		Scope: WorkspaceRuleScope("org_a", "wsp_a"), EnvironmentIDs: []string{"env_staging"}, Reason: "Staging is shared",
	})
	assert.True(t, byID.Matches(RuleActionDeploymentCreate, staging))
	assert.False(t, byID.Matches(RuleActionDeploymentCreate, prod))
	assert.Equal(t, "Staging is shared", byID.DecisionReason(staging))

	inWorkspace := newTestRule(t, NewApprovalRuleProps{Scope: WorkspaceRuleScope("org_a", "wsp_a"), EnvironmentTiers: []EnvironmentTier{TierProduction}})
	assert.False(t, inWorkspace.Matches(RuleActionDeploymentCreate, elsewhere), "a Workspace rule applies only in its Workspace")

	byTier.Archive("prn_ada")
	assert.False(t, byTier.Matches(RuleActionDeploymentCreate, prod), "an archived rule matches nothing")

	rollback := prod
	rollback.Rollback = true
	lenient := newTestRule(t, NewApprovalRuleProps{EnvironmentTiers: []EnvironmentTier{TierProduction}, ExemptRollbacks: true})
	assert.True(t, lenient.Matches(RuleActionDeploymentCreate, rollback), "an exempting rule still matches")
	assert.True(t, lenient.Exempts(rollback))
	assert.False(t, lenient.Exempts(prod), "only a rollback to the previous release")
	assert.False(t, inWorkspace.Exempts(rollback), "a rule exempts nothing unless it says so")
}
