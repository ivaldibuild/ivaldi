package postgres

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type approvalRuleRepository struct {
	db     *gorm.DB
	mapper approvalRuleMapper
}

// NewApprovalRuleRepository returns the PostgreSQL ApprovalRuleRepository.
// It uses the transaction carried by the context when there is one.
func NewApprovalRuleRepository(db *gorm.DB) policy.ApprovalRuleRepository {
	return &approvalRuleRepository{db: db}
}

// NewApprovalRules returns the PostgreSQL policy.ApprovalRules, which
// matches Deployments against the rules NewApprovalRuleRepository stores.
func NewApprovalRules(db *gorm.DB) policy.ApprovalRules {
	return &approvalRuleRepository{db: db}
}

// approvalRuleKeyset sorts rules by when they were created.
var approvalRuleKeyset = database.Keyset[approvalRuleEntity]{
	Keys: map[string]database.SortKey[approvalRuleEntity]{
		"created_at": database.TimeKey("created_at", func(e *approvalRuleEntity) time.Time { return e.CreatedAt }),
	},
	Default: "created_at",
	ID:      func(e *approvalRuleEntity) string { return e.ID },
}

func (r *approvalRuleRepository) conn(ctx context.Context) *gorm.DB {
	return database.Conn(ctx, r.db)
}

func (r *approvalRuleRepository) CreateApprovalRule(ctx context.Context, rule *policy.ApprovalRule) error {
	return translate(r.conn(ctx).Create(r.mapper.ToPersistence(rule)).Error)
}

func (r *approvalRuleRepository) UpdateApprovalRule(ctx context.Context, rule *policy.ApprovalRule) error {
	e := r.mapper.ToPersistence(rule)
	res := r.conn(ctx).Model(&approvalRuleEntity{}).
		Where("organization_id = ? AND id = ?", e.OrganizationID, e.ID).
		Updates(map[string]any{
			"environment_tiers":        e.EnvironmentTiers,
			"environment_ids":          e.EnvironmentIDs,
			"reason":                   e.Reason,
			"updated_at":               e.UpdatedAt,
			"archived_at":              e.ArchivedAt,
			"archived_by_principal_id": e.ArchivedByPrincipalID,
		})
	if res.Error != nil {
		return translate(res.Error)
	}
	if res.RowsAffected == 0 {
		return policy.ErrNotFound
	}
	return nil
}

func (r *approvalRuleRepository) GetApprovalRule(ctx context.Context, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	return r.get(r.conn(ctx), organizationID, ruleID)
}

func (r *approvalRuleRepository) GetApprovalRuleForUpdate(ctx context.Context, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	return r.get(r.conn(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}), organizationID, ruleID)
}

func (r *approvalRuleRepository) get(q *gorm.DB, organizationID, ruleID string) (*policy.ApprovalRule, error) {
	var e approvalRuleEntity
	if err := q.Where("organization_id = ? AND id = ?", organizationID, ruleID).Take(&e).Error; err != nil {
		return nil, translate(err)
	}
	return r.mapper.ToDomain(&e)
}

func (r *approvalRuleRepository) ListApprovalRules(ctx context.Context, q policy.ListApprovalRulesQuery) (*pagination.Result[*policy.ApprovalRule], error) {
	base := func() *gorm.DB {
		b := r.conn(ctx).Model(&approvalRuleEntity{}).Where("organization_id = ?", q.OrganizationID)
		if q.WorkspaceID == "" {
			b = b.Where("workspace_id IS NULL")
		} else {
			b = b.Where("(workspace_id IS NULL OR workspace_id = ?)", q.WorkspaceID)
		}
		if !q.IncludeArchived {
			b = b.Where("archived_at IS NULL")
		}
		return b
	}
	page, err := database.Paginate(base, q.Page, approvalRuleKeyset)
	if errors.Is(err, pagination.ErrInvalidQuery) {
		return nil, policy.NewErrInvalidInput(err.Error())
	}
	if err != nil {
		return nil, translate(err)
	}
	return database.ToResult(page, r.mapper.ToDomain)
}

// MatchDeploymentRule reads the first active deployment.create rule of the
// Organization or the facts' Workspace that names the Environment's tier
// or ID, through the index on active rules by action.
func (r *approvalRuleRepository) MatchDeploymentRule(ctx context.Context, organizationID string, f policy.DeploymentFacts) (*policy.ApprovalRule, error) {
	var e approvalRuleEntity
	err := r.conn(ctx).
		Where("organization_id = ? AND action = ? AND archived_at IS NULL", organizationID, string(policy.RuleActionDeploymentCreate)).
		Where("(workspace_id IS NULL OR workspace_id = ?)", f.WorkspaceID).
		Where("(? = ANY(environment_tiers) OR ? = ANY(environment_ids))", string(f.EnvironmentTier), f.EnvironmentID).
		// A rule that would exempt the Deployment comes after every rule
		// that makes it wait.
		Order(clause.OrderBy{Expression: clause.Expr{SQL: "(exempt_rollbacks AND ?::boolean), workspace_id IS NOT NULL, created_at, id", Vars: []any{f.Rollback}}}).
		Take(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, translate(err)
	}
	return r.mapper.ToDomain(&e)
}
