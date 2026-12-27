package postgres

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

type poolKeyEntity runner.WorkerPoolKeySnapshot

func (poolKeyEntity) TableName() string { return "runner.worker_pool_keys" }

func (e *poolKeyEntity) domain() (*runner.WorkerPoolKey, error) {
	s := runner.WorkerPoolKeySnapshot(*e)
	s.CreatedAt, s.UpdatedAt = s.CreatedAt.UTC(), s.UpdatedAt.UTC()
	return runner.LoadWorkerPoolKey(s)
}

type poolKeyRepository struct{ db *gorm.DB }

func NewWorkerPoolKeyRepository(db *gorm.DB) runner.WorkerPoolKeyRepository {
	return &poolKeyRepository{db}
}

func translateKey(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return runner.ErrKeyNotFound
	}
	if constraint, ok := database.UniqueViolation(err); ok && constraint == "uq_worker_pool_keys_name" {
		return runner.ErrKeyTaken
	}
	return err
}

func (r *poolKeyRepository) CreateWorkerPoolKey(ctx context.Context, k *runner.WorkerPoolKey) error {
	e := poolKeyEntity(k.Snapshot())
	return translateKey(database.Conn(ctx, r.db).Create(&e).Error)
}

func (r *poolKeyRepository) GetWorkerPoolKey(ctx context.Context, org, poolID, keyID string) (*runner.WorkerPoolKey, error) {
	var e poolKeyEntity
	err := database.Conn(ctx, r.db).
		Where("organization_id = ? AND worker_pool_id = ? AND id = ?", org, poolID, keyID).
		Take(&e).Error
	if err != nil {
		return nil, translateKey(err)
	}
	return e.domain()
}

func (r *poolKeyRepository) ListWorkerPoolKeys(ctx context.Context, org, poolID string) ([]*runner.WorkerPoolKey, error) {
	var rows []poolKeyEntity
	err := database.Conn(ctx, r.db).
		Where("organization_id = ? AND worker_pool_id = ?", org, poolID).
		Order("purpose DESC, name").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	keys := make([]*runner.WorkerPoolKey, 0, len(rows))
	for _, row := range rows {
		key, err := row.domain()
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func (r *poolKeyRepository) UpdateWorkerPoolKey(ctx context.Context, k *runner.WorkerPoolKey) error {
	s := k.Snapshot()
	return r.changed(database.Conn(ctx, r.db).Model(&poolKeyEntity{}).
		Where("organization_id = ? AND id = ?", s.OrganizationID, s.ID).
		UpdateColumns(map[string]any{
			"secret_store_id": s.SecretStoreID,
			"path":            s.Path,
			"field":           s.Field,
			"version":         s.Version,
			"base_url":        s.BaseURL,
			"header":          s.Header,
			"updated_at":      s.UpdatedAt,
		}))
}

func (r *poolKeyRepository) DeleteWorkerPoolKey(ctx context.Context, k *runner.WorkerPoolKey) error {
	return r.changed(database.Conn(ctx, r.db).
		Where("organization_id = ? AND id = ?", k.OrganizationID(), k.ID()).
		Delete(&poolKeyEntity{}))
}

func (*poolKeyRepository) changed(res *gorm.DB) error {
	if res.Error != nil {
		return translateKey(res.Error)
	}
	if res.RowsAffected == 0 {
		return runner.ErrKeyNotFound
	}
	return nil
}

func (r *poolKeyRepository) ListPoolsWithSecretStore(ctx context.Context, org, storeID string) ([]*runner.WorkerPool, error) {
	var rows []workerPoolEntity
	err := database.Conn(ctx, r.db).
		Where("organization_id = ? AND archived_at IS NULL", org).
		Where("id IN (SELECT worker_pool_id FROM runner.worker_pool_keys WHERE organization_id = ? AND secret_store_id = ?)", org, storeID).
		Order("display_name, id").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	pools := make([]*runner.WorkerPool, 0, len(rows))
	for _, row := range rows {
		pool, err := row.domain()
		if err != nil {
			return nil, err
		}
		pools = append(pools, pool)
	}
	return pools, nil
}
