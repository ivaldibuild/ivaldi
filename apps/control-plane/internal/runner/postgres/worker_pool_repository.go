// Package postgres stores Worker Pools in PostgreSQL.
package postgres

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type workerPoolEntity runner.WorkerPoolSnapshot

func (workerPoolEntity) TableName() string { return "runner.worker_pools" }

func (e *workerPoolEntity) domain() (*runner.WorkerPool, error) {
	return runner.LoadWorkerPool(runner.WorkerPoolSnapshot(*e))
}

type repository struct{ db *gorm.DB }

func NewWorkerPoolRepository(db *gorm.DB) runner.WorkerPoolRepository { return &repository{db} }

func translate(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return runner.ErrNotFound
	}
	if constraint, ok := database.UniqueViolation(err); ok && constraint == "uq_worker_pools_active_slug" {
		return runner.ErrSlugTaken
	}
	return err
}

func (r *repository) CreateWorkerPool(ctx context.Context, p *runner.WorkerPool) error {
	e := workerPoolEntity(p.Snapshot())
	return translate(database.Conn(ctx, r.db).Create(&e).Error)
}

func (r *repository) GetWorkerPool(ctx context.Context, org, poolID string) (*runner.WorkerPool, error) {
	return get(database.Conn(ctx, r.db), org, poolID)
}

func (r *repository) GetWorkerPoolForShare(ctx context.Context, org, poolID string) (*runner.WorkerPool, error) {
	return get(database.Conn(ctx, r.db).Clauses(clause.Locking{Strength: clause.LockingStrengthShare}), org, poolID)
}

func (r *repository) GetWorkerPoolForUpdate(ctx context.Context, org, poolID string) (*runner.WorkerPool, error) {
	return get(database.Conn(ctx, r.db).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}), org, poolID)
}

func get(db *gorm.DB, org, poolID string) (*runner.WorkerPool, error) {
	var e workerPoolEntity
	if err := db.Where("organization_id = ? AND id = ?", org, poolID).Take(&e).Error; err != nil {
		return nil, translate(err)
	}
	return e.domain()
}

var keys = database.Keyset[workerPoolEntity]{
	Keys: map[string]database.SortKey[workerPoolEntity]{
		"display_name": database.StringKey("display_name", func(e *workerPoolEntity) string { return e.DisplayName }),
		"created_at":   database.TimeKey("created_at", func(e *workerPoolEntity) time.Time { return e.CreatedAt }),
		"updated_at":   database.TimeKey("updated_at", func(e *workerPoolEntity) time.Time { return e.UpdatedAt }),
	},
	Default: "display_name",
	ID:      func(e *workerPoolEntity) string { return e.ID },
}

func (r *repository) ListWorkerPools(ctx context.Context, q runner.ListWorkerPoolsQuery) (*pagination.Result[*runner.WorkerPool], error) {
	base := func() *gorm.DB {
		db := database.Conn(ctx, r.db).Model(&workerPoolEntity{}).Where("organization_id = ?", q.OrganizationID)
		if !q.IncludeArchived {
			db = db.Where("archived_at IS NULL")
		}
		return db
	}
	page, err := database.Paginate(base, q.Page, keys)
	if err != nil {
		return nil, err
	}
	return database.ToResult(page, (*workerPoolEntity).domain)
}

func (r *repository) UpdateWorkerPool(ctx context.Context, p *runner.WorkerPool) error {
	s := p.Snapshot()
	res := database.Conn(ctx, r.db).Model(&workerPoolEntity{}).Where("organization_id = ? AND id = ?", s.OrganizationID, s.ID).
		UpdateColumns(map[string]any{"display_name": s.DisplayName, "updated_at": s.UpdatedAt, "archived_at": s.ArchivedAt})
	if res.Error != nil {
		return translate(res.Error)
	}
	if res.RowsAffected == 0 {
		return runner.ErrNotFound
	}
	return nil
}
