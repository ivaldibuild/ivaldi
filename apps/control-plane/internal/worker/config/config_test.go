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
	assert.Equal(t, 30*time.Second, cfg.Worker.ShutdownTimeout)
	assert.Equal(t, "iwe_secret", cfg.Worker.EnrolmentToken.Reveal())
	assert.NotContains(t, fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg), "iwe_secret")
}

func TestValidateNamesEachKey(t *testing.T) {
	valid := Worker{ControlPlaneURL: "https://ivaldi.example.com", StateFile: "state", HealthPort: 8664, ShutdownTimeout: time.Second}
	for key, change := range map[string]func(*Worker){
		"worker.control_plane_url is required":     func(w *Worker) { w.ControlPlaneURL = "" },
		"worker.control_plane_url must be":         func(w *Worker) { w.ControlPlaneURL = "ivaldi.example.com" },
		"worker.control_plane_url must have no":    func(w *Worker) { w.ControlPlaneURL = "https://a:b@ivaldi.example.com" },
		"worker.control_plane_url must use https":  func(w *Worker) { w.ControlPlaneURL = "http://ivaldi.example.com" },
		"worker.enrolment_token: set the value or": func(w *Worker) { w.EnrolmentToken, w.EnrolmentTokenFile = "x", "y" },
		"worker.state_file is required":            func(w *Worker) { w.StateFile = "" },
		"worker.health_port 70000":                 func(w *Worker) { w.HealthPort = 70000 },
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
