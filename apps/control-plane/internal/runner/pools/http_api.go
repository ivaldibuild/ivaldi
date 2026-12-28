package pools

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// Controller serves the Worker Pool operations. Every operation requires an
// access token; the caller's Organization comes from the token, never from
// the request.
type Controller struct {
	service runner.WorkerPoolService
}

var _ api.Routes = (*Controller)(nil)

func NewController(service runner.WorkerPoolService) *Controller {
	return &Controller{service: service}
}

var bearer = []map[string][]string{{api.BearerAuth: {}}}

func (c *Controller) RegisterRoutes(h huma.API) {
	register(h, "create-worker-pool", http.MethodPost, "/worker-pools", "Create a Worker Pool", http.StatusCreated, c.CreateWorkerPool)
	register(h, "list-worker-pools", http.MethodGet, "/worker-pools", "List the Organization's Worker Pools", 0, c.ListWorkerPools)
	register(h, "get-worker-pool", http.MethodGet, "/worker-pools/{worker_pool_id}", "Get a Worker Pool", 0, c.GetWorkerPool)
	register(h, "list-workers", http.MethodGet, "/worker-pools/{worker_pool_id}/workers", "List a Worker Pool's workers and what each last reported", 0, c.ListWorkers)
	register(h, "list-worker-pool-models", http.MethodGet, "/worker-pools/{worker_pool_id}/models", "List the models that the keys of a Worker Pool's online workers can use, for each model credential", 0, c.ListModels)
	register(h, "update-worker-pool", http.MethodPatch, "/worker-pools/{worker_pool_id}", "Change a Worker Pool's display name", 0, c.UpdateWorkerPool)
	register(h, "archive-worker-pool", http.MethodPost, "/worker-pools/{worker_pool_id}/archive", "Archive a Worker Pool and revoke its workers", 0, c.ArchiveWorkerPool)
	register(h, "restore-worker-pool", http.MethodPost, "/worker-pools/{worker_pool_id}/restore", "Restore an archived Worker Pool", 0, c.RestoreWorkerPool)
}

func register[I, O any](h huma.API, id, method, path, summary string, status int, handler func(context.Context, *I) (*O, error)) {
	huma.Register(h, huma.Operation{
		OperationID:   id,
		Method:        method,
		Path:          path,
		Summary:       summary,
		Tags:          []string{"worker-pools"},
		DefaultStatus: status,
		Security:      bearer,
	}, handler)
}

// caller returns the authenticated caller. The API refuses a secured
// operation without a valid token, so a missing caller is a wiring bug.
func caller(ctx context.Context) (identity.Caller, error) {
	c, ok := identity.CallerFrom(ctx)
	if !ok {
		return identity.Caller{}, huma.Error401Unauthorized("an access token is required")
	}
	return c, nil
}

func (c *Controller) CreateWorkerPool(ctx context.Context, req *CreateWorkerPoolRequest) (*WorkerPoolResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	pool, err := c.service.CreateWorkerPool(ctx, who.Actor, req.input(who.OrganizationID))
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return poolResponse(pool), nil
}

func (c *Controller) ListWorkerPools(ctx context.Context, req *ListWorkerPoolsRequest) (*WorkerPoolListResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	page, err := c.service.ListWorkerPools(ctx, who.Actor, runner.ListWorkerPoolsQuery{
		OrganizationID:  who.OrganizationID,
		IncludeArchived: req.IncludeArchived,
		Page:            req.query(),
	})
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	out := &WorkerPoolListResponse{}
	out.Body = api.SuccessResponse(nil, snapshots(page, (*runner.WorkerPool).Snapshot))
	return out, nil
}

func (c *Controller) GetWorkerPool(ctx context.Context, req *WorkerPoolRequest) (*WorkerPoolResponse, error) {
	return c.pool(ctx, req.WorkerPoolID, c.service.GetWorkerPool)
}

func (c *Controller) ListWorkers(ctx context.Context, req *WorkerPoolRequest) (*WorkerListResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	workers, err := c.service.ListWorkers(ctx, who.Actor, who.OrganizationID, req.WorkerPoolID)
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return &WorkerListResponse{Body: api.SuccessResponse(nil, workers)}, nil
}

func (c *Controller) ListModels(ctx context.Context, req *WorkerPoolRequest) (*ModelListResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	models, err := c.service.ListModels(ctx, who.Actor, who.OrganizationID, req.WorkerPoolID)
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return &ModelListResponse{Body: api.SuccessResponse(nil, models)}, nil
}

func (c *Controller) UpdateWorkerPool(ctx context.Context, req *UpdateWorkerPoolRequest) (*WorkerPoolResponse, error) {
	return c.pool(ctx, req.WorkerPoolID, func(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*runner.WorkerPool, error) {
		return c.service.UpdateWorkerPool(ctx, actor, organizationID, poolID, req.Body.DisplayName)
	})
}

func (c *Controller) ArchiveWorkerPool(ctx context.Context, req *WorkerPoolRequest) (*WorkerPoolResponse, error) {
	return c.pool(ctx, req.WorkerPoolID, c.service.ArchiveWorkerPool)
}

func (c *Controller) RestoreWorkerPool(ctx context.Context, req *WorkerPoolRequest) (*WorkerPoolResponse, error) {
	return c.pool(ctx, req.WorkerPoolID, c.service.RestoreWorkerPool)
}

// pool calls an operation on one Worker Pool.
func (c *Controller) pool(ctx context.Context, poolID string, op func(context.Context, identity.Actor, string, string) (*runner.WorkerPool, error)) (*WorkerPoolResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	pool, err := op(ctx, who.Actor, who.OrganizationID, poolID)
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return poolResponse(pool), nil
}
