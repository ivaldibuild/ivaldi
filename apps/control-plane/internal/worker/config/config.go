// Package config is the worker's configuration. It mirrors the shared logging
// settings, because a component must not import the control plane's config
// package.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/id"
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
	// AllowInsecureHTTP permits http:// URLs below, which send credentials in
	// plaintext; for local development only.
	AllowInsecureHTTP bool `yaml:"allow_insecure_http" env:"IVALDI_WORKER_ALLOW_INSECURE_HTTP"`
	// CAFile adds CAs to the system's for the control plane's certificate.
	CAFile string `yaml:"ca_file" env:"IVALDI_WORKER_CA_FILE"`
	// EnrolmentToken, or the file holding it, is the one-time token from the
	// Worker Pool. A token already tried is ignored, so it may stay
	// configured. A new one enrols the worker again.
	EnrolmentToken     Secret `yaml:"-" env:"IVALDI_WORKER_ENROLMENT_TOKEN"`
	EnrolmentTokenFile string `yaml:"enrolment_token_file" env:"IVALDI_WORKER_ENROLMENT_TOKEN_FILE"`
	// StateFile keeps the credential between restarts.
	StateFile string `yaml:"state_file" env:"IVALDI_WORKER_STATE_FILE" envDefault:"/var/lib/ivaldi-worker/state.json"`
	// ModelCredentials are the credentials Agents name to reach their models,
	// keyed by that name. The egress proxy adds them; a sandbox never sees one.
	// Each wins over the Worker Pool's of the same name.
	ModelCredentials map[string]ModelCredential `yaml:"model_credentials"`
	// SecretStoreAddresses are the Vault and self-hosted Infisical servers the
	// worker may read its Worker Pool's keys from. A store at any other address
	// is refused, because the control plane says where stores are.
	SecretStoreAddresses []string `yaml:"secret_store_addresses" env:"IVALDI_WORKER_SECRET_STORE_ADDRESSES"`
	// Sandbox is where Sessions' sandboxes run.
	Sandbox Sandbox `yaml:"sandbox"`
	// MaxSessions is how many Sessions run at once, each in its own sandbox.
	MaxSessions int `yaml:"max_sessions" env:"IVALDI_WORKER_MAX_SESSIONS" envDefault:"4"`
	// MCPURL is the gateway's MCP endpoint. Empty means /mcp under
	// ControlPlaneURL, which Session tokens are issued for by default.
	MCPURL        string `yaml:"mcp_url" env:"IVALDI_WORKER_MCP_URL"`
	HealthHost    string `yaml:"health_host" env:"IVALDI_WORKER_HEALTH_HOST"`
	HealthPort    int    `yaml:"health_port" env:"IVALDI_WORKER_HEALTH_PORT" envDefault:"8664"`
	LogFilePrefix string `yaml:"log_file_prefix" env:"IVALDI_WORKER_LOG_FILE_PREFIX" envDefault:"ivaldi-worker"`
	// ShutdownTimeout covers pushing the commits of the Sessions that stopping
	// ends, and deleting their sandboxes.
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout" env:"IVALDI_WORKER_SHUTDOWN_TIMEOUT" envDefault:"2m"`
}

// The sandbox providers.
const (
	ProviderBoxd   = "boxd"
	ProviderExedev = "exedev"
)

// Sandbox holds the sandbox providers. A worker uses one of them.
type Sandbox struct {
	// Provider is exedev or boxd. It may be empty when one of them has a key
	// file, and is needed when the key is the Worker Pool's.
	Provider string `yaml:"provider" env:"IVALDI_WORKER_SANDBOX_PROVIDER"`
	Boxd     Boxd   `yaml:"boxd"`
	Exedev   Exedev `yaml:"exedev"`
}

// Kind is the provider that is set up, or empty.
func (s Sandbox) Kind() string {
	switch {
	case s.Provider != "":
		return s.Provider
	case s.Boxd.APIKeyFile != "":
		return ProviderBoxd
	case s.Exedev.APITokenFile != "":
		return ProviderExedev
	}
	return ""
}

// KeyFile is the file with the provider's key, or empty when the key is the
// Worker Pool's.
func (s Sandbox) KeyFile() string { return cmp.Or(s.Boxd.APIKeyFile, s.Exedev.APITokenFile) }

// FileKey reads KeyFile.
func (s Sandbox) FileKey() (string, error) {
	if s.Kind() == ProviderBoxd {
		return s.Boxd.APIKey()
	}
	return s.Exedev.APIToken()
}

// Exedev is an account at exe.dev.
type Exedev struct {
	// APITokenFile holds the API token. It is read again for every request, so
	// a new token needs no restart. Empty means the Worker Pool's key.
	APITokenFile string `yaml:"api_token_file" env:"IVALDI_WORKER_EXEDEV_API_TOKEN_FILE"`
}

// APIToken reads the API token.
func (e Exedev) APIToken() (string, error) {
	token, err := readKey(e.APITokenFile)
	if err != nil {
		return "", fmt.Errorf("worker.sandbox.exedev.api_token_file: %w", err)
	}
	return token, nil
}

// Boxd is an account at boxd.sh.
type Boxd struct {
	// APIKeyFile holds the API key. It is read again for every request, so a
	// new key needs no restart. Empty means the Worker Pool's key.
	APIKeyFile string `yaml:"api_key_file" env:"IVALDI_WORKER_BOXD_API_KEY_FILE"`
	// APIURL chooses the region that the machines run in.
	APIURL string `yaml:"api_url" env:"IVALDI_WORKER_BOXD_API_URL" envDefault:"https://boxd.sh:9443"`
	// Org is the boxd organization that owns the machines. Empty is the key's.
	Org string `yaml:"org" env:"IVALDI_WORKER_BOXD_ORG"`
}

// APIKey reads the API key.
func (b Boxd) APIKey() (string, error) {
	key, err := readKey(b.APIKeyFile)
	if err != nil {
		return "", fmt.Errorf("worker.sandbox.boxd.api_key_file: %w", err)
	}
	return key, nil
}

// ModelCredential is a model provider's API and the key that opens it.
type ModelCredential struct {
	OwnerPrincipalID string `yaml:"owner_principal_id"`
	// AWS IAM uses the worker's identity. Neither the role nor the endpoint
	// for signed requests can be selected by the sandbox or the control plane.
	Auth    string `yaml:"auth"`
	Region  string `yaml:"region"`
	RoleARN string `yaml:"role_arn"`
	// BaseURL is what a sandbox's /model/ path leads to.
	BaseURL string `yaml:"base_url"`
	// Header carries the key, such as x-api-key. Empty means Authorization,
	// the one header where the key follows "Bearer ".
	Header string `yaml:"header"`
	// KeyFile holds the key. It is read for every request.
	KeyFile string `yaml:"key_file"`
}

const (
	AWSIAM             = "aws_iam"
	ClaudeSubscription = "claude_subscription"
	AnthropicURL       = "https://api.anthropic.com"
)

var awsRegion = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

// BedrockRegion recognizes the standard regional Bedrock runtime origin.
// Pool keys use that origin and bearer authentication just like key files.
func (c ModelCredential) BedrockRegion() string {
	region, ok := strings.CutPrefix(strings.TrimSuffix(c.BaseURL, "/"), "https://bedrock-runtime.")
	if !ok {
		return ""
	}
	region, ok = strings.CutSuffix(region, ".amazonaws.com")
	if !ok || !awsRegion.MatchString(region) {
		return ""
	}
	return region
}

func (c ModelCredential) ClaudeProvider() string {
	if c.BedrockRegion() != "" {
		if c.Header == "" || strings.EqualFold(c.Header, "Authorization") {
			return "bedrock"
		}
		return ""
	}
	if strings.EqualFold(c.Header, "x-api-key") || strings.TrimSuffix(c.BaseURL, "/") == AnthropicURL {
		return "anthropic"
	}
	return ""
}

// Authorize puts the key in the header that carries it.
func (c ModelCredential) Authorize(h http.Header, key string) {
	header := http.CanonicalHeaderKey(c.Header)
	if header == "" || header == "Authorization" {
		header, key = "Authorization", "Bearer "+key
	}
	h.Set(header, key)
}

var headerName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// maxModelCredentials is how many names a heartbeat may report.
const maxModelCredentials = 64

// minKey is the shortest secret that pkg/redact masks in logs.
const minKey = 4

// ErrModelCredential means that this worker cannot use the model credential
// that an Agent names.
var ErrModelCredential = errors.New("model credential not available on this worker")

// ModelKey returns the named credential with its key, or an error matching
// ErrModelCredential.
func (w Worker) ModelKey(name string) (ModelCredential, string, error) {
	c, ok := w.ModelCredentials[name]
	if !ok {
		return c, "", fmt.Errorf("%w: worker.model_credentials has no %q", ErrModelCredential, name)
	}
	if c.Auth == AWSIAM {
		c.BaseURL = "https://bedrock-runtime." + c.Region + ".amazonaws.com"
		return c, "", nil
	}
	if c.Auth == ClaudeSubscription {
		c.BaseURL = AnthropicURL
	}
	key, err := readKey(c.KeyFile)
	if err != nil {
		return c, "", fmt.Errorf("%w: worker.model_credentials.%s: %w", ErrModelCredential, name, err)
	}
	if c.Auth == ClaudeSubscription && (!IsClaudeToken(key) || strings.Contains(key, " ")) {
		return c, "", fmt.Errorf("%w: %s requires a token generated by claude setup-token", ErrModelCredential, name)
	}
	if c.Auth != ClaudeSubscription && IsClaudeToken(key) {
		return c, "", fmt.Errorf("%w: %s requires a personal Claude subscription configuration", ErrModelCredential, name)
	}
	return c, key, nil
}

// IsClaudeToken identifies the OAuth access token family, including rotated versions.
func IsClaudeToken(key string) bool { return strings.HasPrefix(key, "sk-ant-oat") }

// readKey reads a file that holds one key.
func readKey(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key, err := ParseKey(string(raw))
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// ParseKey returns the one key that a file or a secret holds, without the
// spaces around it.
func ParseKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	control := func(r rune) bool { return r < ' ' || r == 0x7f }
	if len(key) < minKey || strings.ContainsFunc(key, control) {
		return "", fmt.Errorf("must hold one key, of at least %d characters", minKey)
	}
	return key, nil
}

// CheckKeyFiles reads each key that is a file on this machine.
func (w Worker) CheckKeyFiles() error {
	for _, name := range slices.Sorted(maps.Keys(w.ModelCredentials)) {
		if _, _, err := w.ModelKey(name); err != nil {
			return err
		}
	}
	if w.Sandbox.KeyFile() != "" {
		_, err := w.Sandbox.FileKey()
		return err
	}
	return nil
}

// MCPEndpoint is MCPURL or its default.
func (w Worker) MCPEndpoint() string {
	return cmp.Or(w.MCPURL, strings.TrimRight(w.ControlPlaneURL, "/")+"/mcp")
}

// checkURL says what is wrong with a URL that credentials are sent to.
func checkURL(raw string, insecure bool) string {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
		return "must be an absolute https URL"
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return "must have no credentials, query, or fragment"
	case u.Scheme == "http" && !insecure:
		return "must use https, because the worker sends a credential to it; set worker.allow_insecure_http for local development"
	}
	return ""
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

	if w.ControlPlaneURL == "" {
		addf("worker.control_plane_url is required")
	} else if problem := checkURL(w.ControlPlaneURL, w.AllowInsecureHTTP); problem != "" {
		addf("worker.control_plane_url %s", problem)
	}
	if w.MCPURL != "" {
		if problem := checkURL(w.MCPURL, w.AllowInsecureHTTP); problem != "" {
			addf("worker.mcp_url %s", problem)
		}
	}
	if len(w.ModelCredentials) > maxModelCredentials {
		addf("worker.model_credentials may hold at most %d", maxModelCredentials)
	}
	for _, name := range slices.Sorted(maps.Keys(w.ModelCredentials)) {
		c := w.ModelCredentials[name]
		if name == "" || len(name) > 255 {
			addf("worker.model_credentials: a name must have 1 to 255 bytes")
		}
		if c.Auth == ClaudeSubscription {
			if !id.Valid("prn", c.OwnerPrincipalID) || c.KeyFile == "" || c.BaseURL != "" || c.Header != "" || c.Region != "" || c.RoleARN != "" {
				addf("worker.model_credentials.%s: claude_subscription requires only owner_principal_id and key_file", name)
			}
			continue
		}
		if c.OwnerPrincipalID != "" {
			addf("worker.model_credentials.%s: only claude_subscription accepts owner_principal_id", name)
		}
		if c.Auth == AWSIAM {
			if !awsRegion.MatchString(c.Region) || c.BaseURL != "" || c.KeyFile != "" || c.Header != "" {
				addf("worker.model_credentials.%s: aws_iam requires a region, optional role_arn and no key_file, header or base_url", name)
			}
			continue
		}
		if c.Auth != "" && c.Auth != "api_key" || c.Region != "" || c.RoleARN != "" {
			addf("worker.model_credentials.%s: set auth to aws_iam for a region or role, or use api_key", name)
		}
		if problem := checkURL(c.BaseURL, w.AllowInsecureHTTP); problem != "" {
			addf("worker.model_credentials.%s.base_url %s", name, problem)
		}
		if c.Header != "" && !headerName.MatchString(c.Header) {
			addf("worker.model_credentials.%s.header is not a header name", name)
		}
		if c.KeyFile == "" {
			addf("worker.model_credentials.%s.key_file is required", name)
		}
	}
	if p := w.Sandbox.Provider; p != "" && p != ProviderBoxd && p != ProviderExedev {
		addf("worker.sandbox.provider %q must be %s or %s", p, ProviderExedev, ProviderBoxd)
	}
	if w.Sandbox.Kind() == ProviderBoxd {
		if problem := checkURL(w.Sandbox.Boxd.APIURL, w.AllowInsecureHTTP); problem != "" {
			addf("worker.sandbox.boxd.api_url %s", problem)
		}
	}
	if w.Sandbox.Boxd.APIKeyFile != "" && w.Sandbox.Exedev.APITokenFile != "" {
		addf("worker.sandbox: set up boxd or exedev, not both")
	} else if p := w.Sandbox.Provider; (p == ProviderExedev && w.Sandbox.Boxd.APIKeyFile != "") ||
		(p == ProviderBoxd && w.Sandbox.Exedev.APITokenFile != "") {
		addf("worker.sandbox.provider is %s, but the key file is the other provider's", p)
	}
	for _, address := range w.SecretStoreAddresses {
		if problem := checkURL(address, w.AllowInsecureHTTP); problem != "" {
			addf("worker.secret_store_addresses: %s %s", address, problem)
		}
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
	if w.MaxSessions <= 0 {
		addf("worker.max_sessions must be at least 1")
	}
	if w.ShutdownTimeout <= 0 {
		addf("worker.shutdown_timeout must be positive")
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	return nil
}
