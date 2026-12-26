// Package mcp serves Ivaldi's own tools to agent Sessions over the Model
// Context Protocol. It is an OAuth resource server (ADR 0002): it verifies each
// Session's token offline, and calls the control plane, which authorizes every
// tool call, with a token it trades for it.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

const (
	// maxRequestBytes holds the largest pull request description, escaped.
	maxRequestBytes = 1 << 20
	// metadataPrefix precedes the resource's path in its metadata's address
	// (RFC 9728 section 3.1).
	metadataPrefix = "/.well-known/oauth-protected-resource"
)

// Config is what the MCP endpoint needs.
type Config struct {
	// Resource is the endpoint's own URL, which Session tokens must name as
	// an audience.
	Resource string
	// Issuer is the control plane's external URL, which signs the tokens.
	Issuer string
	// ControlPlaneURL is where the gateway reaches the control plane.
	ControlPlaneURL string
	Verifier        identity.Verifier
	Signer          identity.WorkloadKeySigner
	Version         string
	Logger          logging.Logger
}

// Mount serves the endpoint at path, and its metadata, on mux.
func Mount(mux *http.ServeMux, path string, c Config) error {
	switch {
	case c.Verifier == nil, c.Signer == nil, c.Logger == nil:
		return errors.New("mcp: a verifier, signer and logger are required")
	case c.Issuer == "" || c.ControlPlaneURL == "":
		return errors.New("mcp: the issuer and the control plane's URL are required")
	}
	resource, err := url.Parse(c.Resource)
	if err != nil || resource.Host == "" {
		return fmt.Errorf("mcp: the resource %q is not an absolute URL", c.Resource)
	}
	tools := &tools{api: newControlPlane(c.ControlPlaneURL, c.Signer), logger: c.Logger}
	server := mcp.NewServer(&mcp.Implementation{Name: "ivaldi", Title: "Ivaldi", Version: c.Version}, nil)
	tools.register(server)
	server.AddReceivingMiddleware(tools.onlyAllowed)

	// Each request stands alone, so any replica of the gateway answers it.
	endpoint := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: maxRequestBytes,
		// The check compares the Host header with a loopback listener, which a
		// proxy on the same machine would fail. It guards servers without
		// authentication, and this one needs a Session's token.
		DisableLocalhostProtection: true,
	})
	metadata := *resource
	metadata.Path = metadataPrefix + resource.Path
	authenticate := auth.RequireBearerToken(verifySession(c.Verifier, c.Logger), &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: metadata.String(),
		ClockSkew:           identity.DefaultLeeway,
	})
	mux.Handle(path, authenticate(endpoint))
	mux.Handle("GET "+metadata.Path, auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               c.Resource,
		AuthorizationServers:   []string{c.Issuer},
		BearerMethodsSupported: []string{"header"},
	}))
	return nil
}

// session is the Session that a request comes from.
type session struct {
	id    string
	token string
}

const sessionKey = "session"

// verifySession accepts only the tokens of agent Sessions.
func verifySession(v identity.Verifier, logger logging.Logger) auth.TokenVerifier {
	return func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		claims, err := v.Verify(ctx, token)
		if errors.Is(err, identity.ErrInvalidToken) || errors.Is(err, identity.ErrTokenExpired) {
			return nil, auth.ErrInvalidToken
		}
		if err != nil {
			logger.Error("verify a Session's token", logging.F("error", err.Error()))
			return nil, errUnavailable
		}
		if claims.Kind != identity.ActorAgentSession || claims.SessionID == "" {
			return nil, auth.ErrInvalidToken
		}
		httplog.Annotate(ctx,
			logging.F("principal_id", claims.Subject),
			logging.F("organization_id", claims.OrganizationID),
			logging.F("session_id", claims.SessionID))
		return &auth.TokenInfo{
			UserID:     claims.Subject,
			Expiration: claims.ExpiresAt,
			Extra:      map[string]any{sessionKey: session{id: claims.SessionID, token: token}},
		}, nil
	}
}

func sessionOf(req mcp.Request) (session, error) {
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		if s, ok := extra.TokenInfo.Extra[sessionKey].(session); ok {
			return s, nil
		}
	}
	return session{}, errSessionRefused
}

// onlyAllowed lists only the tools that the Session's Agent may call, so the
// model is not offered one that the control plane would refuse.
func (t *tools) onlyAllowed(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		list, ok := result.(*mcp.ListToolsResult)
		if err != nil || !ok {
			return result, err
		}
		s, err := sessionOf(req)
		if err != nil {
			return nil, err
		}
		data, err := t.api.call(ctx, s.token, http.MethodGet, "/v1/sessions/"+url.PathEscape(s.id), nil)
		if err != nil {
			return nil, t.explain("tools/list", s, err)
		}
		var run struct {
			Tools []string `json:"tools"`
		}
		if err := json.Unmarshal(data, &run); err != nil {
			return nil, t.explain("tools/list", s, err)
		}
		allowed := *list
		allowed.Tools = slices.DeleteFunc(slices.Clone(list.Tools), func(tool *mcp.Tool) bool {
			return !slices.Contains(run.Tools, tool.Name)
		})
		return &allowed, nil
	}
}
