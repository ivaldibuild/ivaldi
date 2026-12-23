package github

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScopedInstallationToken(t *testing.T) {
	calls := 0
	expiry := time.Now().Add(55 * time.Minute).UTC().Truncate(time.Second)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, tokenPath, r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"repository_ids":[42,73],"permissions":{"contents":"write","pull_requests":"read"}}`, string(body))
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "restricted", "expires_at": expiry})
	}))
	defer server.Close()
	c := testClient(t, server)
	c.tokens["42"] = installationToken{"broad", expiry}
	for _, ids := range [][]string{nil, {"0"}, {"bad"}} {
		_, _, err := c.ScopedInstallationToken(t.Context(), endpoint(server), ids)
		require.Error(t, err)
	}
	for range 2 {
		token, at, err := c.ScopedInstallationToken(t.Context(), endpoint(server), []string{"42", "73"})
		require.NoError(t, err)
		require.Equal(t, "restricted", token)
		require.True(t, expiry.Equal(at))
	}
	require.Equal(t, 2, calls)
	require.Equal(t, "broad", c.tokens["42"].value)
}
