package linkedaccounts

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// Controller serves the caller's own linked accounts under
// /me/linked-accounts. Who they are comes from the token, never from the
// request.
type Controller struct {
	service iam.LinkedAccountService
}

var _ api.Routes = (*Controller)(nil)

func NewController(service iam.LinkedAccountService) *Controller {
	return &Controller{service: service}
}

func (c *Controller) RegisterRoutes(h huma.API) {
	register(h, "list-my-linked-accounts", http.MethodGet, "/me/linked-accounts", "List the accounts at providers, such as GitHub, that the caller has connected", 0, c.List)
	register(h, "start-my-linked-account", http.MethodPost, "/me/linked-accounts/authorizations", "Start connecting the caller's account at a provider", 0, c.Start)
	register(h, "connect-my-linked-account", http.MethodPost, "/me/linked-accounts", "Connect the account the provider says the caller authorized with", http.StatusCreated, c.Connect)
	register(h, "disconnect-my-linked-account", http.MethodDelete, "/me/linked-accounts/{linked_account_id}", "Disconnect one of the caller's accounts", http.StatusNoContent, c.Disconnect)
}

func register[I, O any](h huma.API, id, method, path, summary string, status int, handler func(context.Context, *I) (*O, error)) {
	huma.Register(h, huma.Operation{
		OperationID:   id,
		Method:        method,
		Path:          path,
		Summary:       summary,
		Tags:          []string{"me"},
		DefaultStatus: status,
		Security:      []map[string][]string{{api.BearerAuth: {}}},
	}, handler)
}

type StartLinkedAccountRequest struct {
	Body struct {
		Provider string `json:"provider" required:"true" enum:"github" doc:"The provider the account is at"`
	}
}

type ConnectLinkedAccountRequest struct {
	Body struct {
		Provider string `json:"provider" required:"true" enum:"github" doc:"The provider the person authorized at"`
		State    string `json:"state" required:"true" doc:"The state the provider sent back, from start-my-linked-account"`
		Code     string `json:"code" required:"true" doc:"The authorization code the provider sent back"`
	}
}

type DisconnectLinkedAccountRequest struct {
	LinkedAccountID string `path:"linked_account_id" doc:"The linked account's ID"`
}

// LinkedAccountStart is where to send the person.
type LinkedAccountStart struct {
	URL       string    `json:"url" doc:"The provider's page where the person authorizes Ivaldi. It sends them back to the web app with a state that starts with account."`
	ExpiresAt time.Time `json:"expires_at"`
}

type ListLinkedAccountsResponse struct {
	Body api.Response[[]iam.LinkedAccountSnapshot]
}

type StartLinkedAccountResponse struct {
	Body api.Response[LinkedAccountStart]
}

type LinkedAccountResponse struct {
	Body api.Response[iam.LinkedAccountSnapshot]
}

func caller(ctx context.Context) (identity.Caller, error) {
	who, ok := identity.CallerFrom(ctx)
	if !ok {
		return identity.Caller{}, huma.Error401Unauthorized("an access token is required")
	}
	return who, nil
}

func (c *Controller) List(ctx context.Context, _ *struct{}) (*ListLinkedAccountsResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	links, err := c.service.ListLinkedAccounts(ctx, who.Actor, who.OrganizationID)
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	out := make([]iam.LinkedAccountSnapshot, len(links))
	for i, l := range links {
		out[i] = l.Snapshot()
	}
	return &ListLinkedAccountsResponse{Body: api.SuccessResponse(nil, out)}, nil
}

func (c *Controller) Start(ctx context.Context, req *StartLinkedAccountRequest) (*StartLinkedAccountResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	start, err := c.service.StartLinkedAccount(ctx, who.Actor, who.OrganizationID, iam.LinkedAccountProvider(req.Body.Provider))
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return &StartLinkedAccountResponse{Body: api.SuccessResponse(nil, LinkedAccountStart(*start))}, nil
}

func (c *Controller) Connect(ctx context.Context, req *ConnectLinkedAccountRequest) (*LinkedAccountResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	link, err := c.service.ConnectLinkedAccount(ctx, who.Actor, iam.ConnectLinkedAccountInput{
		OrganizationID: who.OrganizationID,
		Provider:       iam.LinkedAccountProvider(req.Body.Provider),
		State:          req.Body.State,
		Code:           req.Body.Code,
	})
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return &LinkedAccountResponse{Body: api.SuccessResponse(nil, link.Snapshot())}, nil
}

func (c *Controller) Disconnect(ctx context.Context, req *DisconnectLinkedAccountRequest) (*struct{}, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.service.DisconnectLinkedAccount(ctx, who.Actor, who.OrganizationID, req.LinkedAccountID); err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return nil, nil
}

// translateToHttpError turns a service error into the HTTP error the API
// returns. Anything unexpected is logged and becomes a 500 with no detail.
func translateToHttpError(ctx context.Context, err error) error {
	var invalid *iam.ErrInvalidInput
	var approval *authorization.ApprovalRequiredError

	switch {
	case errors.As(err, &invalid):
		return huma.Error422UnprocessableEntity(invalid.Message)
	case errors.Is(err, iam.ErrProviderUnsupported):
		return huma.Error422UnprocessableEntity("the provider is not set up for this installation")
	case errors.Is(err, iam.ErrAccountTaken):
		return huma.Error409Conflict("this account already belongs to someone else in the organization")
	case errors.Is(err, iam.ErrAnotherAccountLinked):
		return huma.Error409Conflict("you already connected another account at this provider; disconnect it first")
	case errors.Is(err, iam.ErrAlreadyExists):
		return huma.Error409Conflict("the account was connected meanwhile")
	case errors.Is(err, iam.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, iam.ErrProviderUnavailable):
		return huma.Error502BadGateway("the provider is unavailable")
	case errors.As(err, &approval):
		return huma.Error403Forbidden("the change needs approval; decision " + approval.DecisionID)
	case errors.Is(err, authorization.ErrDenied):
		return huma.Error403Forbidden("you are not allowed to do that")
	}
	return api.InternalError(ctx, err)
}
