package postgres

import (
	"context"
	"maps"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type clusterRepository struct {
	db     *gorm.DB
	mapper *clusterMapper
}

// NewClusterRepository returns the PostgreSQL ClusterRepository. It uses the
// transaction carried by the context when there is one.
func NewClusterRepository(db *gorm.DB) delivery.ClusterRepository {
	return &clusterRepository{db: db, mapper: newClusterMapper()}
}

func (r *clusterRepository) conn(ctx context.Context) *gorm.DB {
	return database.Conn(ctx, r.db)
}

func (r *clusterRepository) CreateCluster(ctx context.Context, c *delivery.Cluster) error {
	e, err := r.mapper.ToPersistence(c)
	if err != nil {
		return err
	}
	return translate(r.conn(ctx).Create(e).Error)
}

func (r *clusterRepository) GetCluster(ctx context.Context, organizationID, clusterID string) (*delivery.Cluster, error) {
	return r.get(r.conn(ctx).Where("organization_id = ? AND id = ?", organizationID, clusterID))
}

func (r *clusterRepository) GetClusterForUpdate(ctx context.Context, organizationID, clusterID string) (*delivery.Cluster, error) {
	return r.get(r.conn(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("organization_id = ? AND id = ?", organizationID, clusterID))
}

func (r *clusterRepository) GetClusterForShare(ctx context.Context, organizationID, clusterID string) (*delivery.Cluster, error) {
	return r.get(r.conn(ctx).Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).
		Where("organization_id = ? AND id = ?", organizationID, clusterID))
}

func (r *clusterRepository) GetClusterBySlug(ctx context.Context, organizationID, slug string) (*delivery.Cluster, error) {
	return r.get(r.conn(ctx).Where(
		"organization_id = ? AND slug = ? AND deleted_at IS NULL", organizationID, slug))
}

func (r *clusterRepository) GetClusterByRuntimeAgentPrincipalID(ctx context.Context, organizationID, principalID string) (*delivery.Cluster, error) {
	return r.get(r.conn(ctx).Where(
		"organization_id = ? AND runtime_agent_principal_id = ? AND deleted_at IS NULL", organizationID, principalID))
}

func (r *clusterRepository) get(q *gorm.DB) (*delivery.Cluster, error) {
	var entity clusterEntity
	if err := q.Take(&entity).Error; err != nil {
		return nil, translate(err)
	}
	return r.mapper.ToDomain(&entity)
}

func (r *clusterRepository) ListClusters(ctx context.Context, query delivery.ListClustersQuery) (*pagination.Result[*delivery.Cluster], error) {
	base := func() *gorm.DB {
		q := r.conn(ctx).Model(&clusterEntity{}).Where("organization_id = ?", query.OrganizationID)
		if !query.IncludeArchived {
			q = q.Where("deleted_at IS NULL")
		}
		return q
	}
	p, err := paginate(base, query.Page, clusterKeyset)
	if err != nil {
		return nil, err
	}
	return database.ToResult(p, r.mapper.ToDomain)
}

func (r *clusterRepository) ListServingClusters(ctx context.Context, organizationID, workspaceID string) ([]delivery.ServingCluster, error) {
	var pairs []struct {
		ClusterID     string
		EnvironmentID string
	}
	err := r.conn(ctx).Table("delivery.targets AS t").
		Select("DISTINCT t.cluster_id, t.environment_id").
		Joins("JOIN delivery.environments AS e ON e.organization_id = t.organization_id AND e.id = t.environment_id").
		Where("t.organization_id = ? AND e.workspace_id = ? AND t.deleted_at IS NULL AND e.deleted_at IS NULL AND t.cluster_id IS NOT NULL",
			organizationID, workspaceID).
		Order("t.cluster_id, t.environment_id").
		Scan(&pairs).Error
	if err != nil {
		return nil, translate(err)
	}
	environments := map[string][]string{}
	for _, p := range pairs {
		environments[p.ClusterID] = append(environments[p.ClusterID], p.EnvironmentID)
	}
	out := []delivery.ServingCluster{}
	if len(environments) == 0 {
		return out, nil
	}
	var entities []clusterEntity
	err = r.conn(ctx).
		Where("organization_id = ? AND id IN ? AND deleted_at IS NULL", organizationID, slices.Collect(maps.Keys(environments))).
		Order("display_name, id").
		Find(&entities).Error
	if err != nil {
		return nil, translate(err)
	}
	for i := range entities {
		c, err := r.mapper.ToDomain(&entities[i])
		if err != nil {
			return nil, err
		}
		out = append(out, delivery.ServingCluster{Cluster: c, EnvironmentIDs: environments[c.ID()]})
	}
	return out, nil
}

func (r *clusterRepository) UpdateCluster(ctx context.Context, c *delivery.Cluster) error {
	e, err := r.mapper.ToPersistence(c)
	if err != nil {
		return err
	}
	return updated(r.conn(ctx).Model(&clusterEntity{}).
		Where("organization_id = ? AND id = ?", e.OrganizationID, e.ID).
		Updates(map[string]any{
			"slug":                       e.Slug,
			"display_name":               e.DisplayName,
			"runtime":                    e.Runtime,
			"runtime_agent_principal_id": e.RuntimeAgentPrincipalID,
			"runtime_agent_capabilities": e.RuntimeAgentCapabilities,
			"runtime_agent_last_failure": e.RuntimeAgentLastFailure,
			"last_reported_at":           e.LastReportedAt,
			"updated_at":                 e.UpdatedAt,
			"deleted_at":                 e.DeletedAt,
		}))
}

func (r *clusterRepository) CountActiveTargets(ctx context.Context, organizationID, clusterID string) (int, error) {
	var n int64
	err := r.conn(ctx).Model(&targetEntity{}).
		Where("organization_id = ? AND cluster_id = ? AND deleted_at IS NULL", organizationID, clusterID).
		Count(&n).Error
	return int(n), translate(err)
}
