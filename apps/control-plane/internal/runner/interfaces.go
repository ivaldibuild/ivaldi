package runner

import (
	"context"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

const (
	PermissionWorkerPoolRead        = "worker_pool.read"
	PermissionWorkerPoolManage      = "worker_pool.manage"
	ActionWorkerPoolCreate          = "worker_pool.create"
	ActionWorkerPoolList            = "worker_pool.list"
	ActionWorkerPoolRead            = "worker_pool.read"
	ActionWorkerPoolListWorkers     = "worker_pool.list_workers"
	ActionWorkerPoolListModels      = "worker_pool.list_models"
	ActionWorkerPoolUpdate          = "worker_pool.update"
	ActionWorkerPoolArchive         = "worker_pool.archive"
	ActionWorkerPoolRestore         = "worker_pool.restore"
	ActionWorkerPoolCreateEnrolment = "worker_pool.create_enrolment"
)

type ListWorkerPoolsQuery struct {
	OrganizationID  string
	IncludeArchived bool
	Page            pagination.Query
}

type WorkerPoolRepository interface {
	CreateWorkerPool(ctx context.Context, p *WorkerPool) error
	GetWorkerPool(ctx context.Context, organizationID, poolID string) (*WorkerPool, error)
	GetWorkerPoolForShare(ctx context.Context, organizationID, poolID string) (*WorkerPool, error)
	GetWorkerPoolForUpdate(ctx context.Context, organizationID, poolID string) (*WorkerPool, error)
	ListWorkerPools(ctx context.Context, query ListWorkerPoolsQuery) (*pagination.Result[*WorkerPool], error)
	UpdateWorkerPool(ctx context.Context, p *WorkerPool) error
}

// WorkerRevoker suspends a pool's workers and revokes their credentials
// in the transaction that archives the pool.
type WorkerRevoker interface {
	RevokeWorkers(ctx context.Context, organizationID, poolID string) error
}

type WorkerPoolService interface {
	CreateWorkerPool(ctx context.Context, actor identity.Actor, in CreateWorkerPoolInput) (*WorkerPool, error)
	GetWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*WorkerPool, error)
	ListWorkerPools(ctx context.Context, actor identity.Actor, query ListWorkerPoolsQuery) (*pagination.Result[*WorkerPool], error)
	// ListWorkers returns the pool's workers and what each last reported.
	ListWorkers(ctx context.Context, actor identity.Actor, organizationID, poolID string) ([]Worker, error)
	// ListModels returns the models that the keys of the pool's online workers
	// can use.
	ListModels(ctx context.Context, actor identity.Actor, organizationID, poolID string) ([]CredentialModels, error)
	UpdateWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID, displayName string) (*WorkerPool, error)
	ArchiveWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*WorkerPool, error)
	RestoreWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*WorkerPool, error)
}
