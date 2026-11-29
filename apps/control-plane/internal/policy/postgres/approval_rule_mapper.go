package postgres

import (
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

type approvalRuleMapper struct{}

func (approvalRuleMapper) ToPersistence(r *policy.ApprovalRule) *approvalRuleEntity {
	s := r.Snapshot()
	tiers := make(database.TextArray, len(s.EnvironmentTiers))
	for i, t := range s.EnvironmentTiers {
		tiers[i] = string(t)
	}
	return &approvalRuleEntity{
		ID:                    s.ID,
		OrganizationID:        s.OrganizationID,
		WorkspaceID:           optional.Of(s.WorkspaceID),
		Action:                string(s.Action),
		EnvironmentTiers:      tiers,
		EnvironmentIDs:        database.TextArray(s.EnvironmentIDs),
		Reason:                s.Reason,
		ExemptRollbacks:       s.ExemptRollbacks,
		CreatedByPrincipalID:  s.CreatedByPrincipalID,
		CreatedAt:             s.CreatedAt,
		UpdatedAt:             s.UpdatedAt,
		ArchivedAt:            s.ArchivedAt,
		ArchivedByPrincipalID: s.ArchivedByPrincipalID,
	}
}

func (approvalRuleMapper) ToDomain(e *approvalRuleEntity) (*policy.ApprovalRule, error) {
	scope := policy.OrganizationRuleScope(e.OrganizationID)
	if e.WorkspaceID != nil {
		scope.WorkspaceID = *e.WorkspaceID
	}
	tiers := make([]policy.EnvironmentTier, len(e.EnvironmentTiers))
	for i, t := range e.EnvironmentTiers {
		tiers[i] = policy.EnvironmentTier(t)
	}
	created, updated := e.CreatedAt.UTC(), e.UpdatedAt.UTC()
	var archived *time.Time
	if e.ArchivedAt != nil {
		archived = new(e.ArchivedAt.UTC())
	}
	return policy.NewApprovalRule(policy.NewApprovalRuleProps{
		Scope:                 scope,
		Action:                policy.RuleAction(e.Action),
		EnvironmentTiers:      tiers,
		EnvironmentIDs:        e.EnvironmentIDs,
		Reason:                e.Reason,
		ExemptRollbacks:       e.ExemptRollbacks,
		CreatedByPrincipalID:  e.CreatedByPrincipalID,
		CreatedAt:             &created,
		UpdatedAt:             &updated,
		ArchivedAt:            archived,
		ArchivedByPrincipalID: e.ArchivedByPrincipalID,
	}, &e.ID)
}
