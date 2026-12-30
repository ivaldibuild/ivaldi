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

type inferenceTransport func(*http.Request) (*http.Response, error)

func (f inferenceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBedrockOnlyForSelectedModel(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("bedrock-secret"), 0600))
	const host = "bedrock-runtime.eu-west-1.amazonaws.com"
	cfg := config.Worker{ModelCredentials: map[string]config.ModelCredential{"team": {KeyFile: key, BaseURL: "https://" + host}}}
	p := New(cfg, keys.New(keys.Options{Config: cfg}), inferenceTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, host, req.URL.Host)
		assert.Equal(t, "/model/anthropic.claude-test:0/invoke-with-response-stream", req.URL.Path)
		assert.Empty(t, req.Header.Get("X-Amz-Security-Token"))
		assert.Empty(t, req.Header.Get("X-Api-Key"))
		assert.Equal(t, "Bearer bedrock-secret", req.Header.Get("Authorization"))
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}}, Body: io.NopCloser(strings.NewReader("events"))}, nil
	}))
	handler, err := p.Session(Session{Spec: w.ClaimedSession{Harness: "claude-code", Model: "bedrock/anthropic.claude-test:0", ModelCredential: "team"}, Mask: func(...string) {}, Logger: logging.Nop()})
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	for path, status := range map[string]int{
		"model/anthropic.claude-test%3A0/invoke-with-response-stream": 200,
		"model/other/invoke":                              403,
		"model/anthropic.claude-test:0/invoke?redirect=1": 403,
		"inference-profiles":                              403,
	} {
		req, err := http.NewRequest("POST", server.URL+ModelPath+path, strings.NewReader("{}"))
		require.NoError(t, err)
		req.Header.Set("X-Amz-Security-Token", "sandbox-token")
		req.Header.Set("X-Api-Key", "placeholder")
		resp, err := server.Client().Do(req)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, status, resp.StatusCode, path)
		if status == 200 {
			require.Equal(t, "events", string(raw))
		}
	}
}

func TestBedrockSignsOnlyWorkerRequests(t *testing.T) {
	// Use a local SDK credential chain. No request leaves this process.
	t.Setenv("AWS_ACCESS_KEY_ID", "worker-id")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "worker-secret")
	t.Setenv("AWS_SESSION_TOKEN", "worker-token")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	cfg := config.Worker{ModelCredentials: map[string]config.ModelCredential{"team": {Auth: config.AWSIAM, Region: "us-east-1"}}}
	p := New(cfg, keys.New(keys.Options{Config: cfg}), inferenceTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "https://bedrock-runtime.us-east-1.amazonaws.com/model/us.anthropic.claude-test:0/invoke", req.URL.String())
		assert.Contains(t, req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=worker-id/")
		assert.Equal(t, "worker-token", req.Header.Get("X-Amz-Security-Token"))
		assert.Empty(t, req.Header.Get("X-Amz-Target"))
		body, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		assert.Equal(t, "{}", string(body))
		req.Body.Close()
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody}, nil
	}))
	handler, err := p.Session(Session{Spec: w.ClaimedSession{Harness: "claude-code", Model: "bedrock/us.anthropic.claude-test:0", ModelCredential: "team"}, Mask: func(...string) {}, Logger: logging.Nop()})
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	req, err := http.NewRequest("POST", server.URL+ModelPath+"model/us.anthropic.claude-test%3A0/invoke", strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer fake")
	req.Header.Set("X-Amz-Target", "sandbox")
	req.Header.Set("X-Amz-Security-Token", "sandbox")
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}
