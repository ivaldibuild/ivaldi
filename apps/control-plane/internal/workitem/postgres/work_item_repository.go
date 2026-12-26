// Package postgres stores Work Items and their acceptance criteria in the
// work_item schema. All operations join the transaction in the context.
package postgres

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type workItemRepository struct {
	db     *gorm.DB
	mapper workItemMapper
}

// NewWorkItemRepository returns the PostgreSQL repository for Work Items.
func NewWorkItemRepository(db *gorm.DB) workitem.WorkItemRepository {
	return &workItemRepository{db: db}
}

func (r *workItemRepository) conn(ctx context.Context) *gorm.DB {
	return database.Conn(ctx, r.db)
}

// NextWorkItemNumber serializes creates on the Project's counter row. The
// upsert also handles concurrent first creates when the row doesn't exist.
func (r *workItemRepository) NextWorkItemNumber(ctx context.Context, organizationID, projectID string) (int64, error) {
	var number int64
	err := r.conn(ctx).Raw(`
		INSERT INTO work_item.project_counters AS counters (organization_id, project_id, last_number)
		VALUES (?, ?, 1)
		ON CONFLICT (organization_id, project_id)
		DO UPDATE SET last_number = counters.last_number + 1
		RETURNING last_number`, organizationID, projectID).Row().Scan(&number)
	return number, translate(err)
}

func (r *workItemRepository) CreateWorkItem(ctx context.Context, item *workitem.WorkItem) error {
	rows := r.mapper.ToPersistence(item)
	return translate(r.conn(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&rows.item).Error; err != nil {
			return err
		}
		if len(rows.criteria) > 0 {
			return tx.Create(&rows.criteria).Error
		}
		return nil
	}))
}

func (r *workItemRepository) GetWorkItem(ctx context.Context, organizationID, workItemID string) (*workitem.WorkItem, error) {
	return r.get(r.conn(ctx), organizationID, false, "id = ?", workItemID)
}

func (r *workItemRepository) GetWorkItemForUpdate(ctx context.Context, organizationID, workItemID string) (*workitem.WorkItem, error) {
	return r.get(r.conn(ctx), organizationID, true, "id = ?", workItemID)
}

func (r *workItemRepository) GetWorkItemByNumber(ctx context.Context, organizationID, projectID string, number int64) (*workitem.WorkItem, error) {
	return r.get(r.conn(ctx), organizationID, false, "project_id = ? AND number = ?", projectID, number)
}

func (r *workItemRepository) get(db *gorm.DB, organizationID string, lock bool, where string, args ...any) (*workitem.WorkItem, error) {
	q := db.Where("organization_id = ?", organizationID).Where(where, args...)
	if lock {
		q = q.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate})
	}
	var e workItemEntity
	if err := q.Take(&e).Error; err != nil {
		return nil, translate(err)
	}
	items, err := r.withCriteria(db, organizationID, []workItemEntity{e})
	if err != nil {
		return nil, err
	}
	return items[0], nil
}

// withCriteria loads all children of the page in one query, preserving
// both the order of the Work Items and each item's criterion positions.
func (r *workItemRepository) withCriteria(db *gorm.DB, organizationID string, rows []workItemEntity) ([]*workitem.WorkItem, error) {
	if len(rows) == 0 {
		return []*workitem.WorkItem{}, nil
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	var criteria []criterionEntity
	err := db.Where("organization_id = ? AND work_item_id IN ?", organizationID, ids).
		Order("work_item_id, position").Find(&criteria).Error
	if err != nil {
		return nil, translate(err)
	}
	byItem := make(map[string][]criterionEntity, len(rows))
	for _, c := range criteria {
		byItem[c.WorkItemID] = append(byItem[c.WorkItemID], c)
	}
	items := make([]*workitem.WorkItem, len(rows))
	for i, row := range rows {
		item, err := r.mapper.ToDomain(workItemRows{item: row, criteria: byItem[row.ID]})
		if err != nil {
			return nil, fmt.Errorf("load work item %s: %w", row.ID, err)
		}
		items[i] = item
	}
	return items, nil
}

var workItemKeyset = database.Keyset[workItemEntity]{
	Keys: map[string]database.SortKey[workItemEntity]{
		"created_at": database.TimeKey("created_at", func(e *workItemEntity) time.Time { return e.CreatedAt }),
		"updated_at": database.TimeKey("updated_at", func(e *workItemEntity) time.Time { return e.UpdatedAt }),
		"title":      database.StringKey("title", func(e *workItemEntity) string { return e.Title }),
	},
	Default: "created_at",
	ID:      func(e *workItemEntity) string { return e.ID },
}

func (r *workItemRepository) ListWorkItems(ctx context.Context, query workitem.ListWorkItemsQuery) (*pagination.Result[*workitem.WorkItem], error) {
	db := r.conn(ctx)
	base := func() *gorm.DB {
		q := db.Model(&workItemEntity{}).Where("organization_id = ?", query.OrganizationID)
		if query.ProjectID != "" {
			q = q.Where("project_id = ?", query.ProjectID)
		}
		if query.WorkspaceID != "" {
			q = q.Where("workspace_id = ?", query.WorkspaceID)
		}
		if query.OwnerTeamID != "" {
			q = q.Where("owner_team_id = ?", query.OwnerTeamID)
		}
		if query.AssigneePrincipalID != "" {
			q = q.Where("assignee_principal_id = ?", query.AssigneePrincipalID)
		}
		if query.Status != "" {
			q = q.Where("status = ?", query.Status)
		}
		if !query.IncludeArchived {
			q = q.Where("archived_at IS NULL")
		}
		return q
	}
	p, err := database.Paginate(base, query.Page, workItemKeyset)
	if err != nil {
		return nil, translate(err)
	}
	items, err := r.withCriteria(db, query.OrganizationID, p.Rows)
	if err != nil {
		return nil, err
	}
	return pagination.NewResult(items, p.Total, p.HasNext, p.HasPrevious, p.Next, p.Previous), nil
}

func (r *workItemRepository) UpdateWorkItem(ctx context.Context, item *workitem.WorkItem) error {
	rows := r.mapper.ToPersistence(item)
	e := rows.item
	return translate(r.conn(ctx).Transaction(func(tx *gorm.DB) error {
		// Select mutable columns explicitly so clearing a field writes its zero value.
		res := tx.Model(&workItemEntity{}).Where("organization_id = ? AND id = ?", e.OrganizationID, e.ID).
			Select("title", "description", "kind", "priority", "labels", "status", "started_at",
				"completed_at", "blocked_reason", "owner_team_id", "assignee_principal_id", "updated_at", "archived_at").
			Updates(&e)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return workitem.ErrNotFound
		}
		return replaceCriteria(tx, rows)
	}))
}

// The deferred position constraint lets retained criteria swap places.
// A conflicting ID may only update a criterion of this very Work Item.
func replaceCriteria(tx *gorm.DB, rows workItemRows) error {
	remove := tx.Where("organization_id = ? AND work_item_id = ?", rows.item.OrganizationID, rows.item.ID)
	if len(rows.criteria) == 0 {
		return remove.Delete(&criterionEntity{}).Error
	}
	keep := make([]string, len(rows.criteria))
	for i, c := range rows.criteria {
		keep[i] = c.ID
	}
	if err := remove.Where("id NOT IN ?", keep).Delete(&criterionEntity{}).Error; err != nil {
		return err
	}
	res := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"position", "description", "met", "evidence_kind", "evidence_reference",
			"met_by_principal_id", "met_at", "proposal_kind", "proposal_reference",
			"proposal_session_id", "proposed_by_principal_id", "proposed_at", "updated_at",
		}),
		Where: clause.Where{Exprs: []clause.Expression{gorm.Expr(`
			work_item_acceptance_criteria.organization_id = excluded.organization_id
			AND work_item_acceptance_criteria.work_item_id = excluded.work_item_id`)}},
	}).Create(&rows.criteria)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != int64(len(rows.criteria)) {
		return fmt.Errorf("%w: criterion belongs to another work item", workitem.ErrConflict)
	}
	return nil
}

// CountOpenWorkItemsOwnedBy counts unfinished, unarchived work for Team ownership.
func (r *workItemRepository) CountOpenWorkItemsOwnedBy(ctx context.Context, organizationID, teamID string) (int, error) {
	var n int64
	err := r.conn(ctx).Model(&workItemEntity{}).
		Where("organization_id = ? AND owner_team_id = ? AND archived_at IS NULL", organizationID, teamID).
		Where("status NOT IN ?", []workitem.Status{workitem.StatusDone, workitem.StatusCancelled}).
		Count(&n).Error
	return int(n), translate(err)
}

// CountActiveWorkItems includes completed work until it is archived.
func (r *workItemRepository) CountActiveWorkItems(ctx context.Context, organizationID, projectID string) (int, error) {
	var n int64
	err := r.conn(ctx).Model(&workItemEntity{}).
		Where("organization_id = ? AND project_id = ? AND archived_at IS NULL", organizationID, projectID).
		Count(&n).Error
	return int(n), translate(err)
}
