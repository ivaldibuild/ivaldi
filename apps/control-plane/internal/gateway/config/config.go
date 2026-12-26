// Package config is the gateway's configuration. It mirrors the parts of the
// shared configuration file the gateway needs, because a component must not
// import the control plane's config package.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/redisconn"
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

func resolveSecret(name string, value Secret, file string) (Secret, error) {
	switch {
	case value != "" && file != "":
		return "", fmt.Errorf("%s: set the value or the file, not both", name)
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		return Secret(strings.TrimRight(string(b), "\r\n")), nil
	default:
		return value, nil
	}
}

// Config is the gateway's configuration. It reads the same file as the
// control plane: external_url, logging, redis, events.stream, and
// version_control.github.web_url are shared, and gateway.* carries the
// gateway's own settings.
type Config struct {
	// ExternalURL is the control plane's address, as Session tokens name
	// their issuer.
	ExternalURL    string         `yaml:"external_url" env:"IVALDI_EXTERNAL_URL" envDefault:"http://localhost:8660"`
	Logging        Logging        `yaml:"logging"`
	Redis          Redis          `yaml:"redis"`
	Events         Events         `yaml:"events"`
	VersionControl VersionControl `yaml:"version_control"`
	Gateway        Gateway        `yaml:"gateway"`
}

// Logging is the gateway's logging configuration, with the same keys as the
// control plane's except file_prefix: the control plane's prefix in a shared
// file would send both processes' logs to one rotated file, so the gateway's
// is gateway.log_file_prefix.
type Logging struct {
	Level         string `yaml:"level" env:"IVALDI_LOG_LEVEL" envDefault:"info"`
	Output        string `yaml:"output" env:"IVALDI_LOG_OUTPUT" envDefault:"console"`
	Format        string `yaml:"format" env:"IVALDI_LOG_FORMAT" envDefault:"json"`
	Directory     string `yaml:"directory" env:"IVALDI_LOG_DIRECTORY" envDefault:"logs"`
	MaxFileSizeMB int    `yaml:"max_file_size_mb" env:"IVALDI_LOG_MAX_FILE_SIZE_MB" envDefault:"50"`
	MaxAgeDays    int    `yaml:"max_age_days" env:"IVALDI_LOG_MAX_AGE_DAYS" envDefault:"7"`
}

// Redis is the gateway's Redis connection. It mirrors the control plane's
// settings but may use its own ACL user and password.
type Redis struct {
	// URL carries the password, so it is read only from the environment.
	URL           Secret        `yaml:"-" env:"IVALDI_REDIS_URL"`
	Address       string        `yaml:"address" env:"IVALDI_REDIS_ADDRESS" envDefault:"localhost:6379"`
	Username      string        `yaml:"username" env:"IVALDI_REDIS_USERNAME"`
	PasswordFile  string        `yaml:"password_file" env:"IVALDI_REDIS_PASSWORD_FILE"`
	PasswordValue Secret        `yaml:"-" env:"IVALDI_REDIS_PASSWORD"`
	Database      int           `yaml:"database" env:"IVALDI_REDIS_DATABASE" envDefault:"0"`
	TLS           bool          `yaml:"tls" env:"IVALDI_REDIS_TLS" envDefault:"false"`
	CAFile        string        `yaml:"ca_file" env:"IVALDI_REDIS_CA_FILE"`
	CACertificate Secret        `yaml:"-" env:"IVALDI_REDIS_CA"`
	DialTimeout   time.Duration `yaml:"dial_timeout" env:"IVALDI_REDIS_DIAL_TIMEOUT" envDefault:"5s"`
}

// Password reads the Redis password from its value or file, or returns ""
// when none is configured.
func (r Redis) Password() (Secret, error) {
	return resolveSecret("redis.password", r.PasswordValue, r.PasswordFile)
}

// CA reads the Redis CA from its value or file.
func (r Redis) CA() (Secret, error) {
	return resolveSecret("redis.ca", r.CACertificate, r.CAFile)
}

// ClientConfig builds the connection settings, resolving a connection URL or
// the individual fields, but never both.
func (r Redis) ClientConfig() (redisconn.Config, error) {
	if r.URL != "" {
		if r.Address != "" && r.Address != "localhost:6379" {
			return redisconn.Config{}, errors.New("redis: set either url or address, not both")
		}
		if r.Username != "" || r.PasswordValue != "" || r.PasswordFile != "" || r.Database != 0 || r.TLS {
			return redisconn.Config{}, errors.New("redis: set either url or address, username, password, database, and tls, not both")
		}
		parsed, err := redisconn.ParseURL(r.URL.Reveal())
		if err != nil {
			return redisconn.Config{}, err
		}
		ca, err := r.CA()
		if err != nil {
			return redisconn.Config{}, err
		}
		return redisconn.Config{
			Address:     parsed.Address,
			Username:    parsed.Username,
			Password:    parsed.Password,
			Database:    parsed.Database,
			TLS:         parsed.TLS,
			CAFile:      r.CAFile,
			CAPEM:       []byte(ca.Reveal()),
			DialTimeout: r.DialTimeout,
		}, nil
	}
	password, err := r.Password()
	if err != nil {
		return redisconn.Config{}, err
	}
	ca, err := r.CA()
	if err != nil {
		return redisconn.Config{}, err
	}
	return redisconn.Config{
		Address:     r.Address,
		Username:    r.Username,
		Password:    password.Reveal(),
		Database:    r.Database,
		TLS:         r.TLS,
		CAFile:      r.CAFile,
		CAPEM:       []byte(ca.Reveal()),
		DialTimeout: r.DialTimeout,
	}, nil
}

// Events is the stream the gateway publishes to.
type Events struct {
	Stream string `yaml:"stream" env:"IVALDI_EVENTS_STREAM" envDefault:"ivaldi:gateway:events"`
}

// VersionControl is the small part of the control plane's settings the
// gateway needs: the GitHub host its route keys are built from.
type VersionControl struct {
	GitHub GitHub `yaml:"github"`
}

// GitHub is the configured GitHub host.
type GitHub struct {
	WebURL string `yaml:"web_url" env:"IVALDI_VERSION_CONTROL_GITHUB_WEB_URL"`
}

// Host returns the GitHub host the gateway uses, defaulting to github.com.
func (g GitHub) Host() string {
	if strings.TrimSpace(g.WebURL) == "" {
		return "https://github.com"
	}
	return strings.TrimSuffix(g.WebURL, "/")
}

// Gateway is the gateway's own configuration. Its top level holds what every
// module shares: the listener, shutdown, logging, and the control plane's
// address. Each module, webhooks and MCP, has its own section.
type Gateway struct {
	Host            string        `yaml:"host" env:"IVALDI_GATEWAY_HOST"`
	Port            int           `yaml:"port" env:"IVALDI_GATEWAY_PORT" envDefault:"8663"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout" env:"IVALDI_GATEWAY_SHUTDOWN_TIMEOUT" envDefault:"30s"`
	LogFilePrefix   string        `yaml:"log_file_prefix" env:"IVALDI_GATEWAY_LOG_FILE_PREFIX" envDefault:"ivaldi-gateway"`
	ControlPlaneURL string        `yaml:"control_plane_url" env:"IVALDI_GATEWAY_CONTROL_PLANE_URL" envDefault:"http://localhost:8660"`
	Identity        Identity      `yaml:"identity"`
	Webhooks        Webhooks      `yaml:"webhooks"`
	MCP             MCP           `yaml:"mcp"`
}

// MCP configures the module that serves Ivaldi's own tools to agent Sessions.
type MCP struct {
	Enabled bool   `yaml:"enabled" env:"IVALDI_GATEWAY_MCP_ENABLED" envDefault:"false"`
	Path    string `yaml:"path" env:"IVALDI_GATEWAY_MCP_PATH" envDefault:"/mcp"`
	// Resource is the endpoint's public URL, which Session tokens name as an
	// audience. Empty means path under external_url. Another URL must also be
	// in the control plane's auth.session_token_audiences.
	Resource string `yaml:"resource" env:"IVALDI_GATEWAY_MCP_RESOURCE"`
}

// Issuer is what Session tokens name as their issuer.
func (c *Config) Issuer() string { return strings.TrimRight(c.ExternalURL, "/") }

// MCPResource is gateway.mcp.resource or its default.
func (c *Config) MCPResource() string {
	if c.Gateway.MCP.Resource != "" {
		return c.Gateway.MCP.Resource
	}
	return c.Issuer() + c.Gateway.MCP.Path
}

// Identity is who the gateway is when it calls the control plane: a platform
// workload (ADR 0015) whose public key the control plane's platform.workloads
// lists. Every module that calls the control plane uses it.
type Identity struct {
	// PrivateKeyFile holds the gateway's PEM Ed25519 or ECDSA P-256 private
	// key, which never leaves the gateway. PrivateKeyValue holds it directly,
	// for deployments without mounted files.
	PrivateKeyFile  string `yaml:"private_key_file" env:"IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY_FILE"`
	PrivateKeyValue Secret `yaml:"-" env:"IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY"`
}

// Webhooks configures the provider webhook module.
type Webhooks struct {
	// Enabled serves provider webhooks. A gateway with it off, such as one
	// serving only MCP, needs none of the settings below, nor Redis. It is a
	// pointer so that false in the YAML file is not mistaken for unset. Read
	// it with IsEnabled.
	Enabled       *bool         `yaml:"enabled" env:"IVALDI_GATEWAY_WEBHOOKS_ENABLED" envDefault:"true"`
	RouteCacheTTL time.Duration `yaml:"route_cache_ttl" env:"IVALDI_GATEWAY_WEBHOOKS_ROUTE_CACHE_TTL" envDefault:"5m"`
	MaxBodyBytes  int64         `yaml:"max_body_bytes" env:"IVALDI_GATEWAY_WEBHOOKS_MAX_BODY_BYTES" envDefault:"26214400"`
	// RequestTimeout bounds one webhook delivery: reading it, resolving its
	// route, and publishing it. The server sets no overall timeout, because
	// other modules keep long-lived connections.
	RequestTimeout time.Duration  `yaml:"request_timeout" env:"IVALDI_GATEWAY_WEBHOOKS_REQUEST_TIMEOUT" envDefault:"30s"`
	GitHub         WebhooksGitHub `yaml:"github"`
}

// IsEnabled reports whether the gateway serves provider webhooks, which it does
// unless told not to.
func (w Webhooks) IsEnabled() bool {
	return optional.Or(w.Enabled, true)
}

// WebhooksGitHub configures GitHub's webhooks.
type WebhooksGitHub struct {
	// SecretFile holds the GitHub App's webhook secret, and SecretValue holds
	// it directly for deployments without mounted files.
	SecretFile  string `yaml:"secret_file" env:"IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET_FILE"`
	SecretValue Secret `yaml:"-" env:"IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET"`
	Path        string `yaml:"path" env:"IVALDI_GATEWAY_WEBHOOKS_GITHUB_PATH" envDefault:"/webhooks/github"`
}

// ControlPlaneBaseURL returns the control plane's API base, without a
// trailing slash.
func (g Gateway) ControlPlaneBaseURL() (string, error) {
	raw := strings.TrimSuffix(g.ControlPlaneURL, "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("gateway.control_plane_url %q must be an absolute http or https URL", g.ControlPlaneURL)
	}
	return raw, nil
}

// Signer reads the gateway's private key and returns what signs its calls to
// the control plane.
func (c *Config) Signer() (identity.WorkloadKeySigner, error) {
	key, err := resolveSecret("gateway.identity.private_key", c.Gateway.Identity.PrivateKeyValue, c.Gateway.Identity.PrivateKeyFile)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, fmt.Errorf("gateway.identity.private_key_file is required unless gateway.identity.private_key is set")
	}
	signer, err := identity.NewWorkloadKeySigner([]byte(key.Reveal()))
	if err != nil {
		return nil, fmt.Errorf("gateway.identity.private_key: %w", err)
	}
	return signer, nil
}

// WebhookSecret reads the GitHub App's webhook signing secret.
func (c *Config) WebhookSecret() (string, error) {
	secret, err := resolveSecret("gateway.webhooks.github.secret", c.Gateway.Webhooks.GitHub.SecretValue, c.Gateway.Webhooks.GitHub.SecretFile)
	if err != nil {
		return "", err
	}
	if secret == "" {
		return "", fmt.Errorf("gateway.webhooks.github.secret_file is required unless gateway.webhooks.github.secret is set")
	}
	return secret.Reveal(), nil
}

// ValidationError lists every problem with a configuration.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "invalid gateway configuration:\n  - " + strings.Join(e.Problems, "\n  - ")
}

// Validate checks what the gateway needs before it starts: the settings every
// module shares, and each enabled module's own. A disabled module's settings
// are not checked, so they may be left out.
func (c *Config) Validate() error {
	v := &validator{}
	g := c.Gateway

	if g.Port <= 0 || g.Port > 65535 {
		v.addf("gateway.port %d must be between 1 and 65535", g.Port)
	}
	if g.ShutdownTimeout <= 0 {
		v.addf("gateway.shutdown_timeout must be positive")
	}
	if !g.Webhooks.IsEnabled() && !g.MCP.Enabled {
		v.addf("no gateway module is enabled: set gateway.webhooks.enabled or gateway.mcp.enabled")
	} else {
		v.absoluteURL("gateway.control_plane_url", g.ControlPlaneURL)
		if _, err := c.Signer(); err != nil {
			v.addf("%v", err)
		}
	}
	if g.Webhooks.IsEnabled() {
		c.validateWebhooks(v)
	}
	if g.MCP.Enabled {
		c.validateMCP(v)
	}

	if len(v.problems) > 0 {
		return &ValidationError{Problems: v.problems}
	}
	return nil
}

func (c *Config) validateMCP(v *validator) {
	v.absoluteURL("external_url", c.ExternalURL)
	path := c.Gateway.MCP.Path
	switch {
	case !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "{} "):
		v.addf("gateway.mcp.path %q must start with / and hold no braces or spaces", path)
	case path == "/" || path == "/healthz" || (c.Gateway.Webhooks.IsEnabled() && path == c.Gateway.Webhooks.GitHub.Path):
		v.addf("gateway.mcp.path %q is already used", path)
	}
	if c.Gateway.MCP.Resource != "" {
		v.absoluteURL("gateway.mcp.resource", c.Gateway.MCP.Resource)
	}
}

// validateWebhooks checks what only the webhook module needs: its own
// settings, and the Redis stream it publishes to.
func (c *Config) validateWebhooks(v *validator) {
	g := c.Gateway
	if g.Webhooks.RouteCacheTTL <= 0 {
		v.addf("gateway.webhooks.route_cache_ttl must be positive")
	}
	if g.Webhooks.MaxBodyBytes <= 0 {
		v.addf("gateway.webhooks.max_body_bytes must be positive")
	}
	if g.Webhooks.RequestTimeout <= 0 {
		v.addf("gateway.webhooks.request_timeout must be positive")
	}
	if g.Webhooks.GitHub.Path == "" || !strings.HasPrefix(g.Webhooks.GitHub.Path, "/") {
		v.addf("gateway.webhooks.github.path %q must start with /", g.Webhooks.GitHub.Path)
	}
	v.httpsURL("version_control.github.web_url", c.VersionControl.GitHub.Host())
	if _, err := c.WebhookSecret(); err != nil {
		v.addf("%v", err)
	}
	if c.Events.Stream == "" {
		v.addf("events.stream is required")
	}
	if c.Redis.URL == "" && c.Redis.Address == "" {
		v.addf("redis.address is required")
	}
	if c.Redis.DialTimeout <= 0 {
		v.addf("redis.dial_timeout must be positive")
	}
	connection, err := c.Redis.ClientConfig()
	if err != nil {
		v.addf("%v", err)
	} else if (c.Redis.CAFile != "" || c.Redis.CACertificate != "") && !connection.TLS {
		if c.Redis.CAFile != "" {
			v.addf("redis.ca_file needs redis.tls")
		} else {
			v.addf("redis.ca needs redis.tls")
		}
	}
}

type validator struct {
	problems []string
}

func (v *validator) addf(format string, args ...any) {
	v.problems = append(v.problems, fmt.Sprintf(format, args...))
}

func (v *validator) absoluteURL(name, raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		v.addf("%s %q must be an absolute http or https URL", name, raw)
	}
}

func (v *validator) httpsURL(name, raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != "https" {
		v.addf("%s %q must be an absolute https URL", name, raw)
	}
}
