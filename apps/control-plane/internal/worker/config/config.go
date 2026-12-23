// Package config is the worker's configuration. It mirrors the shared logging
// settings, because a component must not import the control plane's config
// package.
package config

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Secret is a configuration value that must not be printed. Formatting or
// marshaling it gives "[redacted]"; Reveal returns the value where it is used.
type Secret string

// Reveal returns the secret's value.
func (s Secret) Reveal() string { return string(s) }

func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return "[redacted]"
}

func (s Secret) GoString() string { return s.String() }

// MarshalText keeps the value out of JSON, YAML, and other encodings.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// Config is the worker's configuration. The logging keys are the control
// plane's, so one file can serve both in development.
type Config struct {
	Logging Logging `yaml:"logging"`
	Worker  Worker  `yaml:"worker"`
}

// Logging has the control plane's keys except file_prefix, which would send
// both processes' logs to one rotated file; the worker's is
// worker.log_file_prefix.
type Logging struct {
	Level         string `yaml:"level" env:"IVALDI_LOG_LEVEL" envDefault:"info"`
	Output        string `yaml:"output" env:"IVALDI_LOG_OUTPUT" envDefault:"console"`
	Format        string `yaml:"format" env:"IVALDI_LOG_FORMAT" envDefault:"json"`
	Directory     string `yaml:"directory" env:"IVALDI_LOG_DIRECTORY" envDefault:"logs"`
	MaxFileSizeMB int    `yaml:"max_file_size_mb" env:"IVALDI_LOG_MAX_FILE_SIZE_MB" envDefault:"50"`
	MaxAgeDays    int    `yaml:"max_age_days" env:"IVALDI_LOG_MAX_AGE_DAYS" envDefault:"7"`
}

// Worker is the worker's own configuration. The heartbeat interval and the
// inbox wait are not here: the control plane sends them.
type Worker struct {
	// ControlPlaneURL is the control plane's external URL.
	ControlPlaneURL string `yaml:"control_plane_url" env:"IVALDI_WORKER_CONTROL_PLANE_URL"`
	// AllowInsecureHTTP permits an http:// control plane URL, which sends the
	// credential in plaintext; for local development only.
	AllowInsecureHTTP bool `yaml:"allow_insecure_http" env:"IVALDI_WORKER_ALLOW_INSECURE_HTTP"`
	// CAFile adds CAs to the system's for the control plane's certificate.
	CAFile string `yaml:"ca_file" env:"IVALDI_WORKER_CA_FILE"`
	// EnrolmentToken, or the file holding it, is the one-time token from the
	// Worker Pool. A token already tried is ignored, so it may stay
	// configured. A new one enrols the worker again.
	EnrolmentToken     Secret `yaml:"-" env:"IVALDI_WORKER_ENROLMENT_TOKEN"`
	EnrolmentTokenFile string `yaml:"enrolment_token_file" env:"IVALDI_WORKER_ENROLMENT_TOKEN_FILE"`
	// StateFile keeps the credential between restarts.
	StateFile       string        `yaml:"state_file" env:"IVALDI_WORKER_STATE_FILE" envDefault:"/var/lib/ivaldi-worker/state.json"`
	HealthHost      string        `yaml:"health_host" env:"IVALDI_WORKER_HEALTH_HOST"`
	HealthPort      int           `yaml:"health_port" env:"IVALDI_WORKER_HEALTH_PORT" envDefault:"8664"`
	LogFilePrefix   string        `yaml:"log_file_prefix" env:"IVALDI_WORKER_LOG_FILE_PREFIX" envDefault:"ivaldi-worker"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout" env:"IVALDI_WORKER_SHUTDOWN_TIMEOUT" envDefault:"30s"`
}

// ValidationError lists every problem with a configuration.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "invalid worker configuration:\n  - " + strings.Join(e.Problems, "\n  - ")
}

// Validate checks what the worker needs before it starts.
func (c *Config) Validate() error {
	var problems []string
	addf := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	w := c.Worker

	u, err := url.Parse(w.ControlPlaneURL)
	switch {
	case w.ControlPlaneURL == "":
		addf("worker.control_plane_url is required")
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
		addf("worker.control_plane_url must be an absolute https URL")
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		addf("worker.control_plane_url must have no credentials, query, or fragment")
	case u.Scheme == "http" && !w.AllowInsecureHTTP:
		addf("worker.control_plane_url must use https, because the worker sends its credential to it; set worker.allow_insecure_http for local development")
	}
	if w.EnrolmentToken != "" && w.EnrolmentTokenFile != "" {
		addf("worker.enrolment_token: set the value or the file, not both")
	}
	if w.StateFile == "" {
		addf("worker.state_file is required")
	}
	if w.HealthPort <= 0 || w.HealthPort > 65535 {
		addf("worker.health_port %d must be between 1 and 65535", w.HealthPort)
	}
	if w.ShutdownTimeout <= 0 {
		addf("worker.shutdown_timeout must be positive")
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}
