package federation

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
)

// Controller serves GET /v1/secret-stores/federation: where the issuer
// federated Secret Stores trust is, so the web app shows the address the
// control plane signs with rather than guessing it from its own. It needs
// an access token and nothing more: the issuer is public, in its discovery
// document.
type Controller struct {
	issuer *string
}

var _ api.Routes = (*Controller)(nil)

// NewController describes the issuer at issuerURL, or none when it is
// empty: the installation has no federation keys.
func NewController(issuerURL string) *Controller {
	c := &Controller{}
	if issuerURL != "" {
		c.issuer = &issuerURL
	}
	return c
}

func (c *Controller) RegisterRoutes(h huma.API) {
	huma.Register(h, huma.Operation{
		OperationID: "get-secret-store-federation",
		Method:      http.MethodGet,
		Path:        "/secret-stores/federation",
		Summary:     "Get the issuer federated Secret Stores trust, if this installation has one",
		Tags:        []string{"secret-stores"},
		Security:    []map[string][]string{{api.BearerAuth: {}}},
	}, c.GetFederation)
}

// Federation says whether the installation can sign JWTs for federated
// Secret Stores, and with which issuer.
type Federation struct {
	Issuer *string `json:"issuer" doc:"The issuer federated stores trust, from the control plane's external URL; null when the installation has no federation signing keys, and no store can be federated"`
}

type FederationResponse struct {
	Body api.Response[Federation]
}

func (c *Controller) GetFederation(context.Context, *struct{}) (*FederationResponse, error) {
	return &FederationResponse{Body: api.SuccessResponse(nil, Federation{Issuer: c.issuer})}, nil
}
