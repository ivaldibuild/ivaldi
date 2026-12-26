package gateway

import (
	"net/http"

	gatewayconfig "github.com/ivaldibuild/ivaldi-control-plane/internal/gateway/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/gateway/mcp"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// jwksPath is where the control plane publishes the keys that sign tokens.
const jwksPath = "/.well-known/jwks.json"

// mountMCP adds the module that serves Ivaldi's own tools to agent Sessions.
func mountMCP(cfg *gatewayconfig.Config, version string, logger logging.Logger, mux *http.ServeMux) error {
	signer, err := cfg.Signer()
	if err != nil {
		return err
	}
	controlPlaneURL, err := cfg.Gateway.ControlPlaneBaseURL()
	if err != nil {
		return err
	}
	keys, err := identity.NewRemoteKeySource(controlPlaneURL+jwksPath, nil)
	if err != nil {
		return err
	}
	verifier, err := identity.NewVerifier(identity.VerifierConfig{
		Issuer:   cfg.Issuer(),
		Audience: cfg.MCPResource(),
		Keys:     keys,
		Leeway:   identity.DefaultLeeway,
	})
	if err != nil {
		return err
	}
	err = mcp.Mount(mux, cfg.Gateway.MCP.Path, mcp.Config{
		Resource:        cfg.MCPResource(),
		Issuer:          cfg.Issuer(),
		ControlPlaneURL: controlPlaneURL,
		Verifier:        verifier,
		Signer:          signer,
		Version:         version,
		Logger:          logger,
	})
	if err != nil {
		return err
	}
	logger.Info("MCP enabled",
		logging.F("path", cfg.Gateway.MCP.Path),
		logging.F("resource", cfg.MCPResource()))
	return nil
}
