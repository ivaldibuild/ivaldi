package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/env"
)

func load(t *testing.T, yaml string, vars map[string]string) Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.yml")
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))
	var cfg Config
	require.NoError(t, env.Load(&cfg, env.Options{YAMLPath: path, Source: func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}}))
	return cfg
}

func TestDefaultsAndEnvironmentOverTheFile(t *testing.T) {
	cfg := load(t, `
logging:
  level: debug
worker:
  control_plane_url: https://file.example.com
`, map[string]string{
		"IVALDI_WORKER_CONTROL_PLANE_URL": "https://env.example.com",
		"IVALDI_WORKER_ENROLMENT_TOKEN":   "iwe_secret",
	})
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "debug", cfg.Logging.Level)
	assert.Equal(t, "https://env.example.com", cfg.Worker.ControlPlaneURL)
	assert.Equal(t, "/var/lib/ivaldi-worker/state.json", cfg.Worker.StateFile)
	assert.Equal(t, 8664, cfg.Worker.HealthPort)
	assert.Equal(t, 2*time.Minute, cfg.Worker.ShutdownTimeout)
	assert.Equal(t, 4, cfg.Worker.MaxSessions)
	assert.Equal(t, "iwe_secret", cfg.Worker.EnrolmentToken.Reveal())
	assert.NotContains(t, fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg), "iwe_secret")
}

func TestModelCredentials(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("sk-secret\n"), 0o600))
	cfg := load(t, `
worker:
  control_plane_url: https://ivaldi.example.com/
  model_credentials:
    openai: {base_url: https://api.openai.com, key_file: `+key+`}
    anthropic: {base_url: https://api.anthropic.com, header: x-api-key, key_file: `+key+`}
`, nil)
	require.NoError(t, cfg.Validate())
	require.NoError(t, cfg.Worker.CheckKeyFiles())
	credential, value, err := cfg.Worker.ModelKey("anthropic")
	require.NoError(t, err)
	assert.Equal(t, "x-api-key", credential.Header)
	assert.Equal(t, "sk-secret", value)
	assert.Equal(t, "https://ivaldi.example.com/mcp", cfg.Worker.MCPEndpoint())

	for _, bad := range []string{"\n", "abc", "sk-one\nsk-two", "sk-\x00secret"} {
		require.NoError(t, os.WriteFile(key, []byte(bad), 0o600))
		assert.ErrorIs(t, cfg.Worker.CheckKeyFiles(), ErrModelCredential, "%q", bad)
	}
}

func TestBoxd(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(key, []byte("bxd_secret\n"), 0o600))
	cfg := load(t, `
worker:
  control_plane_url: https://ivaldi.example.com/
  sandbox:
    boxd: {api_key_file: `+key+`, org: acme}
`, nil)
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "https://boxd.sh:9443", cfg.Worker.Sandbox.Boxd.APIURL)
	assert.Equal(t, "acme", cfg.Worker.Sandbox.Boxd.Org)
	value, err := cfg.Worker.Sandbox.Boxd.APIKey()
	require.NoError(t, err)
	assert.Equal(t, "bxd_secret", value)

	require.NoError(t, os.Remove(key))
	_, err = cfg.Worker.Sandbox.Boxd.APIKey()
	assert.ErrorContains(t, err, "worker.sandbox.boxd.api_key_file")
}

func TestExedev(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("exe1.secret\n"), 0o600))
	cfg := load(t, `
worker:
  control_plane_url: https://ivaldi.example.com/
  sandbox:
    exedev: {api_token_file: `+token+`}
`, nil)
	require.NoError(t, cfg.Validate())
	value, err := cfg.Worker.Sandbox.Exedev.APIToken()
	require.NoError(t, err)
	assert.Equal(t, "exe1.secret", value)

	require.NoError(t, os.Remove(token))
	_, err = cfg.Worker.Sandbox.Exedev.APIToken()
	assert.ErrorContains(t, err, "worker.sandbox.exedev.api_token_file")
}

func TestValidateNamesEachKey(t *testing.T) {
	valid := Worker{ControlPlaneURL: "https://ivaldi.example.com", StateFile: "state", HealthPort: 8664, MaxSessions: 1, ShutdownTimeout: time.Second}
	for key, change := range map[string]func(*Worker){
		"worker.control_plane_url is required":     func(w *Worker) { w.ControlPlaneURL = "" },
		"worker.control_plane_url must be":         func(w *Worker) { w.ControlPlaneURL = "ivaldi.example.com" },
		"worker.control_plane_url must have no":    func(w *Worker) { w.ControlPlaneURL = "https://a:b@ivaldi.example.com" },
		"worker.control_plane_url must use https":  func(w *Worker) { w.ControlPlaneURL = "http://ivaldi.example.com" },
		"worker.enrolment_token: set the value or": func(w *Worker) { w.EnrolmentToken, w.EnrolmentTokenFile = "x", "y" },
		"worker.state_file is required":            func(w *Worker) { w.StateFile = "" },
		"worker.health_port 70000":                 func(w *Worker) { w.HealthPort = 70000 },
		"worker.mcp_url must use https":            func(w *Worker) { w.MCPURL = "http://gateway/mcp" },
		"worker.sandbox.boxd.api_url must use https": func(w *Worker) {
			w.Sandbox.Boxd = Boxd{APIKeyFile: "k", APIURL: "http://boxd.sh"}
		},
		"worker.sandbox: set up boxd or exedev": func(w *Worker) {
			w.Sandbox = Sandbox{Boxd: Boxd{APIKeyFile: "k", APIURL: "https://boxd.sh"}, Exedev: Exedev{APITokenFile: "k"}}
		},
		"worker.model_credentials.a.base_url must": func(w *Worker) { w.ModelCredentials = map[string]ModelCredential{"a": {KeyFile: "k"}} },
		"worker.model_credentials.a.key_file is": func(w *Worker) {
			w.ModelCredentials = map[string]ModelCredential{"a": {BaseURL: "https://x"}}
		},
		"worker.model_credentials.a.header is": func(w *Worker) {
			w.ModelCredentials = map[string]ModelCredential{"a": {BaseURL: "https://x", KeyFile: "k", Header: "a b"}}
		},
		"worker.max_sessions must be at least 1":   func(w *Worker) { w.MaxSessions = 0 },
		"worker.shutdown_timeout must be positive": func(w *Worker) { w.ShutdownTimeout = 0 },
	} {
		cfg := Config{Worker: valid}
		change(&cfg.Worker)
		assert.ErrorContains(t, cfg.Validate(), key)
	}

	cfg := Config{Worker: valid}
	cfg.Worker.ControlPlaneURL, cfg.Worker.AllowInsecureHTTP = "http://localhost:8660", true
	assert.NoError(t, cfg.Validate())
}

func TestSandboxProviderWithThePoolsKey(t *testing.T) {
	cfg := load(t, `
worker:
  control_plane_url: https://ivaldi.example.com
  sandbox: {provider: exedev}
  secret_store_addresses: [https://vault.example.com]
`, nil)
	require.NoError(t, cfg.Validate())
	assert.Equal(t, ProviderExedev, cfg.Worker.Sandbox.Kind())
	assert.Empty(t, cfg.Worker.Sandbox.KeyFile())
	assert.Equal(t, []string{"https://vault.example.com"}, cfg.Worker.SecretStoreAddresses)

	cfg.Worker.Sandbox.Boxd.APIKeyFile = "key"
	assert.ErrorContains(t, cfg.Validate(), "the other provider's")
	cfg.Worker.Sandbox = Sandbox{Provider: "docker"}
	assert.ErrorContains(t, cfg.Validate(), "worker.sandbox.provider")
}

func TestBedrockIAM(t *testing.T) {
	cfg := load(t, `
worker:
  control_plane_url: https://ivaldi.example.com
  model_credentials:
    inference:
      auth: aws_iam
      region: us-east-1
      role_arn: arn:aws:iam::123456789012:role/inference
`, nil)
	require.NoError(t, cfg.Validate())
	require.NoError(t, cfg.Worker.CheckKeyFiles())
	c, key, err := cfg.Worker.ModelKey("inference")
	require.NoError(t, err)
	assert.Empty(t, key)
	assert.Equal(t, "bedrock", c.ClaudeProvider())
	assert.Equal(t, "https://bedrock-runtime.us-east-1.amazonaws.com", c.BaseURL)
	assert.Equal(t, "arn:aws:iam::123456789012:role/inference", c.RoleARN)
	for _, invalid := range []ModelCredential{
		{Auth: AWSIAM, Region: "us-east-1.attacker.com/"},
		{Auth: AWSIAM, Region: "us-east-1", KeyFile: "other"},
		{Auth: AWSIAM, Region: "us-east-1", BaseURL: "https://example.com"},
		{Auth: "api_key", Region: "us-east-1", KeyFile: "file", BaseURL: "https://example.com"},
		{Auth: "subscription", KeyFile: "file", BaseURL: "https://api.anthropic.com"},
	} {
		cfg.Worker.ModelCredentials["inference"] = invalid
		require.Error(t, cfg.Validate())
	}
}

func TestPersonalClaudeCredential(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	cfg := load(t, `
worker:
  control_plane_url: https://ivaldi.example.com
  model_credentials:
    personal:
      auth: claude_subscription
      owner_principal_id: prn_01ARZ3NDEKTSV4RRFFQ69G5FAV
      key_file: `+file, nil)
	require.NoError(t, cfg.Validate())
	require.NoError(t, os.WriteFile(file, []byte("sk-ant-oat01-test-value\n"), 0600))
	require.NoError(t, cfg.Worker.CheckKeyFiles())
	c, key, err := cfg.Worker.ModelKey("personal")
	require.NoError(t, err)
	assert.Equal(t, AnthropicURL, c.BaseURL)
	assert.Equal(t, "sk-ant-oat01-test-value", key)
	assert.Equal(t, "anthropic", c.ClaudeProvider())
	cfg.Worker.ModelCredentials["personal"] = c
	require.Error(t, cfg.Validate(), "custom subscription hosts must be refused")
	c.BaseURL = ""
	c.OwnerPrincipalID = ""
	cfg.Worker.ModelCredentials["personal"] = c
	require.Error(t, cfg.Validate(), "subscription must have a person")
	c.Auth = "api_key"
	c.BaseURL = AnthropicURL
	cfg.Worker.ModelCredentials["personal"] = c
	require.Error(t, cfg.Worker.CheckKeyFiles(), "personal token in shared API credential")
}
