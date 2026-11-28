//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
	"github.com/stretchr/testify/require"
)

// dopplerVariable is the secret variable the test reads from a brokered
// Doppler store, when one is configured, and dopplerFederatedVariable the
// one it reads from a federated store, when an identity is configured too.
const (
	dopplerVariable          = "Doppler.Secret"
	dopplerFederatedVariable = "Doppler.Federated"
)

// doppler is a real Doppler config the test reads a secret from through a
// brokered store: the control plane mints a service token for each
// Deployment with token, and revokes it once the Deployment leaves applying.
type doppler struct {
	// token is a service account token that can manage the config's service
	// tokens, the store's minting credential.
	token, project, config string
	// secret is the name of a secret in the config.
	secret string
	// identityID is a service account identity that trusts the control
	// plane's federation issuer; empty skips the federated store.
	identityID string
}

// loadDoppler reads IVALDI_E2E_DOPPLER_TOKEN, _PROJECT, _CONFIG, _SECRET, and
// _IDENTITY_ID, and returns nil when the token is unset.
func loadDoppler(t *testing.T) *doppler {
	t.Helper()
	d := &doppler{
		token: os.Getenv("IVALDI_E2E_DOPPLER_TOKEN"), project: os.Getenv("IVALDI_E2E_DOPPLER_PROJECT"),
		config: os.Getenv("IVALDI_E2E_DOPPLER_CONFIG"), secret: os.Getenv("IVALDI_E2E_DOPPLER_SECRET"),
		identityID: os.Getenv("IVALDI_E2E_DOPPLER_IDENTITY_ID"),
	}
	if d.token == "" {
		return nil
	}
	require.True(t, d.project != "" && d.config != "" && d.secret != "",
		"IVALDI_E2E_DOPPLER_TOKEN needs IVALDI_E2E_DOPPLER_PROJECT, _CONFIG, and _SECRET")
	return d
}

// value reads the secret with the minting token, as the test's own source of
// what the cluster should receive.
func (d *doppler) value(t *testing.T) string {
	t.Helper()
	v, err := secretstore.NewDoppler(secretstore.DopplerConfig{
		Project: d.project, Config: d.config,
		Token: func(context.Context) (string, error) { return d.token, nil },
	}).Get(context.Background(), secretstore.Ref{Path: d.secret})
	require.NoError(t, err, "read %s from Doppler with the minting token", d.secret)
	require.NotEmpty(t, v.Value, "%s is empty in Doppler", d.secret)
	return v.Value
}

// tokenNames lists the names of the config's service tokens.
func (d *doppler) tokenNames(t *testing.T) []string {
	t.Helper()
	q := url.Values{"project": {d.project}, "config": {d.config}}
	req, err := http.NewRequest(http.MethodGet, secretstore.DefaultDopplerAPI+"/v3/configs/config/tokens?"+q.Encode(), nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "list the config's service tokens")
	var out struct {
		Tokens []struct {
			Name string `json:"name"`
		} `json:"tokens"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	names := make([]string, len(out.Tokens))
	for i, tok := range out.Tokens {
		names[i] = tok.Name
	}
	return names
}
