package workergrants

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Controller serves the operation a worker reads its pool's keys with.
type Controller struct{ service Service }

var _ api.Routes = (*Controller)(nil)

func NewController(service Service) *Controller { return &Controller{service} }

func (c *Controller) RegisterRoutes(h huma.API) {
	huma.Register(h, huma.Operation{
		OperationID:   "runner-pool-keys",
		Method:        http.MethodPost,
		Path:          "/runner/pool-keys",
		Summary:       "Grant a worker access to the Secret Stores that hold its Worker Pool's keys",
		Description:   "The pool is the caller's. Each store is granted on its own, and one that is not says why. The keys themselves are never sent: the worker reads them from the stores.",
		Tags:          []string{"runner"},
		DefaultStatus: http.StatusOK,
		Security:      []map[string][]string{{api.BearerAuth: {}}},
	}, c.Grant)
}

type GrantResponse struct {
	CacheControl string `header:"Cache-Control"`
	Body         api.Response[workerapi.PoolKeys]
}

func (c *Controller) Grant(ctx context.Context, _ *struct{}) (*GrantResponse, error) {
	caller, ok := identity.CallerFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("a credential is required")
	}
	keys, err := c.service.Grant(ctx, caller)
	switch {
	case errors.Is(err, runner.ErrNotWorker):
		return nil, huma.Error403Forbidden(runner.ErrNotWorker.Error())
	case err != nil:
		return nil, api.InternalError(ctx, err)
	}
	return &GrantResponse{CacheControl: "no-store", Body: api.SuccessResponse(nil, keys)}, nil
}
