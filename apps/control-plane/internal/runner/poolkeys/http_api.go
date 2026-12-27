package poolkeys

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// Controller serves a Worker Pool's keys. The caller's Organization comes from
// the token, never from the request.
type Controller struct{ service runner.WorkerPoolKeyService }

var _ api.Routes = (*Controller)(nil)

func NewController(service runner.WorkerPoolKeyService) *Controller { return &Controller{service} }

func (c *Controller) RegisterRoutes(h huma.API) {
	const collection, item = "/worker-pools/{worker_pool_id}/keys", "/worker-pools/{worker_pool_id}/keys/{key_id}"
	operation := func(id, method, path, summary string, status int) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path, Summary: summary, DefaultStatus: status,
			Tags: []string{"worker-pools"}, Security: []map[string][]string{{api.BearerAuth: {}}},
		}
	}
	huma.Register(h, operation("list-worker-pool-keys", http.MethodGet, collection,
		"List where a Worker Pool's keys are kept, never the keys", http.StatusOK), c.List)
	huma.Register(h, operation("create-worker-pool-key", http.MethodPost, collection,
		"Have a Worker Pool's workers read a key from a Secret Store", http.StatusCreated), c.Create)
	huma.Register(h, operation("update-worker-pool-key", http.MethodPut, item,
		"Change where a Worker Pool's key is kept, or where a model credential's key is sent", http.StatusOK), c.Update)
	huma.Register(h, operation("remove-worker-pool-key", http.MethodDelete, item,
		"Stop a Worker Pool's workers using a key", http.StatusNoContent), c.Remove)
}

// PoolKeyLocation is a runner.KeyLocation in a request.
type PoolKeyLocation struct {
	SecretStoreID string `json:"secret_store_id" doc:"A Secret Store in any of the Organization's Workspaces, in federated or brokered mode"`
	Path          string `json:"path" minLength:"1" maxLength:"512" doc:"Where the key is in the store"`
	Field         string `json:"field,omitempty" maxLength:"255" doc:"One field of a secret that has several"`
	Version       string `json:"version,omitempty" maxLength:"255" doc:"A version of the secret. Omit it for the latest, so that a replaced key is used"`
	BaseURL       string `json:"base_url,omitempty" maxLength:"2048" doc:"The model provider's API, an https URL. Required for a model credential"`
	Header        string `json:"header,omitempty" maxLength:"255" doc:"The header that carries a model credential's key, such as x-api-key. Omit it for Authorization"`
}

func (l PoolKeyLocation) domain() runner.KeyLocation { return runner.KeyLocation(l) }

type PoolRequest struct {
	WorkerPoolID string `path:"worker_pool_id" doc:"The Worker Pool's ID"`
}

type NewPoolKey struct {
	Purpose runner.KeyPurpose `json:"purpose" enum:"sandbox_provider,model"`
	Name    string            `json:"name,omitempty" maxLength:"255" doc:"The model credential's name, which Agents use. Omit it for the sandbox provider's key"`
	PoolKeyLocation
}

type CreateRequest struct {
	PoolRequest
	Body NewPoolKey
}

type KeyRequest struct {
	PoolRequest
	KeyID string `path:"key_id" doc:"The key's ID"`
}

type UpdateRequest struct {
	KeyRequest
	Body PoolKeyLocation
}

type ListResponse struct {
	Body api.Response[*runner.PoolKeyList]
}

type KeyResponse struct {
	Body api.Response[*runner.PoolKeyDetails]
}

func (c *Controller) List(ctx context.Context, req *PoolRequest) (*ListResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := c.service.ListWorkerPoolKeys(ctx, who.Actor, who.OrganizationID, req.WorkerPoolID)
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return &ListResponse{Body: api.SuccessResponse(nil, keys)}, nil
}

func (c *Controller) Create(ctx context.Context, req *CreateRequest) (*KeyResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	key, err := c.service.CreateWorkerPoolKey(ctx, who.Actor, runner.SetWorkerPoolKeyInput{
		OrganizationID: who.OrganizationID,
		WorkerPoolID:   req.WorkerPoolID,
		Purpose:        req.Body.Purpose,
		Name:           req.Body.Name,
		KeyLocation:    req.Body.PoolKeyLocation.domain(),
	})
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return &KeyResponse{Body: api.SuccessResponse(nil, key)}, nil
}

func (c *Controller) Update(ctx context.Context, req *UpdateRequest) (*KeyResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	key, err := c.service.UpdateWorkerPoolKey(ctx, who.Actor, who.OrganizationID, req.WorkerPoolID, req.KeyID, req.Body.domain())
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return &KeyResponse{Body: api.SuccessResponse(nil, key)}, nil
}

func (c *Controller) Remove(ctx context.Context, req *KeyRequest) (*struct{}, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.service.RemoveWorkerPoolKey(ctx, who.Actor, who.OrganizationID, req.WorkerPoolID, req.KeyID); err != nil {
		return nil, httpError(ctx, err)
	}
	return nil, nil
}

func caller(ctx context.Context) (identity.Caller, error) {
	who, ok := identity.CallerFrom(ctx)
	if !ok {
		return who, huma.Error401Unauthorized("an access token is required")
	}
	return who, nil
}

func httpError(ctx context.Context, err error) error {
	var approval *authorization.ApprovalRequiredError
	switch {
	case errors.Is(err, runner.ErrInvalid), errors.Is(err, runner.ErrStoreNotForKeys), errors.Is(err, runner.ErrStoreNotFound):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, runner.ErrNotFound), errors.Is(err, runner.ErrKeyNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, runner.ErrKeyTaken), errors.Is(err, runner.ErrArchived):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &approval):
		return huma.Error403Forbidden("the change needs approval; decision " + approval.DecisionID)
	case errors.Is(err, authorization.ErrDenied):
		return huma.Error403Forbidden("you are not allowed to do that")
	}
	return api.InternalError(ctx, err)
}
