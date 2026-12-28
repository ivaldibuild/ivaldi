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

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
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

func TestScopedInstallationTokenRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		permissions string
		missing     []string
	}{
		"read only":               {`{"contents":"read","pull_requests":"read"}`, []string{"Contents: Read and write", "Pull requests: Read and write"}},
		"no pull requests":        {`{"contents":"write"}`, []string{"Pull requests: Read and write"}},
		"repository out of reach": {`{"contents":"write","pull_requests":"write"}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tokenPath {
					w.WriteHeader(http.StatusUnprocessableEntity)
					return
				}
				assert.Equal(t, "/app/installations/42", r.URL.Path)
				_, _ = io.WriteString(w, `{"permissions":`+tt.permissions+`}`)
			}))
			defer server.Close()
			_, _, err := testClient(t, server).ScopedInstallationToken(t.Context(), endpoint(server), []string{"99"})
			if tt.missing == nil {
				require.ErrorIs(t, err, vcs.ErrNotFound)
				return
			}
			var refused *vcs.PermissionError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, tt.missing, refused.Missing)
			require.ErrorIs(t, err, vcs.ErrUnauthorized)
		})
	}
}
