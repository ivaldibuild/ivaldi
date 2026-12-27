package postgres

import (
	"context"

	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

type workerGrantEntity credentials.WorkerGrantSnapshot

func (workerGrantEntity) TableName() string { return "credentials.worker_grants" }

type workerGrantRepository struct{ db *gorm.DB }

// NewWorkerGrantRepository returns the PostgreSQL WorkerGrantRepository. It
// uses the transaction carried by the context when there is one.
func NewWorkerGrantRepository(db *gorm.DB) credentials.WorkerGrantRepository {
	return &workerGrantRepository{db: db}
}

func (r *workerGrantRepository) CreateWorkerGrants(ctx context.Context, grants []*credentials.WorkerGrant) error {
	if len(grants) == 0 {
		return nil
	}
	rows := make([]workerGrantEntity, 0, len(grants))
	for _, g := range grants {
		rows = append(rows, workerGrantEntity(g.Snapshot()))
	}
	return translate(database.Conn(ctx, r.db).Create(&rows).Error)
}
