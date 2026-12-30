package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestPersonalClaudeProxy(t *testing.T) {
	const owner = "prn_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	const first = "sk-ant-oat01-local-fake"
	const second = "sk-ant-oat02-new-fake"
	file := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(file, []byte(first), 0600))
	cfg := config.Worker{ModelCredentials: map[string]config.ModelCredential{
		"private": {Auth: config.ClaudeSubscription, KeyFile: file, OwnerPrincipalID: owner},
	}}
	var sent, masked []string
	p := New(cfg, keys.New(keys.Options{Config: cfg}), inferenceTransport(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "https://api.anthropic.com/v1/messages?beta=true", r.URL.String())
		assert.Equal(t, "oauth-test", r.Header.Get("Anthropic-Beta"))
		assert.Empty(t, r.Header.Get("x-api-key"))
		assert.Empty(t, r.Header.Get("Cookie"))
		sent = append(sent, r.Header.Get("Authorization"))
		r.Body.Close()
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("answer"))}, nil
	}))
	base := Session{Spec: w.ClaimedSession{Harness: "claude-code", Model: "anthropic/claude-test", ModelCredential: "private", ClaudeSubscription: true, DelegatorPrincipalID: owner}, Logger: logging.Nop(), Mask: func(s ...string) { masked = append(masked, s...) }}
	for _, change := range []func(*w.ClaimedSession){
		func(s *w.ClaimedSession) { s.DelegatorPrincipalID = "someone-else" },
		func(s *w.ClaimedSession) { s.DelegatorPrincipalID = "" },
		func(s *w.ClaimedSession) { s.ClaudeSubscription = false },
		func(s *w.ClaimedSession) { s.Harness = "opencode" },
		func(s *w.ClaimedSession) { s.Model = "bedrock/claude-test" },
	} {
		bad := base
		change(&bad.Spec)
		_, err := p.Session(bad)
		require.ErrorIs(t, err, config.ErrModelCredential)
	}
	handler, err := p.Session(base)
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	post := func(path, model string, want int) {
		req, err := http.NewRequest("POST", server.URL+ModelPath+path, strings.NewReader(`{"model":"`+model+`"}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer placeholder")
		req.Header.Set("X-Api-Key", "ignored")
		req.Header.Set("Anthropic-Beta", "oauth-test")
		req.Header.Set("Cookie", "ignored")
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, want, resp.StatusCode)
	}
	post("v1/models", "claude-test", 403)
	post("v1/messages", "other", 403)
	post("v1/messages?other=value", "claude-test", 403)
	post("v1/messages?beta=true", "claude-test", 200)
	require.NoError(t, os.WriteFile(file, []byte(second), 0600))
	post("v1/messages?beta=true", "claude-test", 200)
	require.NoError(t, os.WriteFile(file, []byte("api-key-instead"), 0600))
	post("v1/messages?beta=true", "claude-test", 502)
	require.Equal(t, []string{"Bearer " + first, "Bearer " + second}, sent)
	require.Equal(t, []string{first, second}, masked)
}

func TestSubscriptionExtendedContextModel(t *testing.T) {
	const model = "anthropic/claude-sonnet-4-6[1m]"
	assert.True(t, matchesModel([]byte(`{"model":"claude-sonnet-4-6"}`), model))
	assert.False(t, matchesModel([]byte(`{"model":"claude-opus-4-6"}`), model))
}

func TestSubscriptionRequiresOneUnambiguousModel(t *testing.T) {
	for _, body := range []string{
		`{"model":"different","model":"claude-test"}`,
		`{"model":"different","Model":"claude-test"}`,
		`{"model":"claude-test"}{}`,
		`{"message":{"model":"claude-test"}}`,
	} {
		assert.False(t, matchesModel([]byte(body), "anthropic/claude-test"))
	}
}
