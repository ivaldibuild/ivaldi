package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/env"
)

// validConfig is the defaults plus what Validate needs: a signing key.
func validConfig(t *testing.T) *Config {
	t.Helper()
	var c Config
	require.NoError(t, env.Parse(&c, env.Options{Source: lookup(nil)}))
	c.Auth.SigningKeyFiles = []string{"/keys/current.pem"}
	c.Auth.LoginURL = "http://localhost:3000/login"
	return &c
}

func writeFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}

func TestValidateAcceptsAValidConfig(t *testing.T) {
	t.Run("one-second Session credential lifetime", func(t *testing.T) {
		c := validConfig(t)
		c.Auth.SessionCredentialTTL = time.Second
		require.NoError(t, c.Validate())
	})
	t.Run("self-hosted with every provider and bootstrap", func(t *testing.T) {
		c := validConfig(t)
		c.ExternalURL = "https://ivaldi.example.com/"
		c.Auth.BuiltinAccounts = true
		c.Auth.WebClient.RedirectURIs = []string{"https://app.example.com/auth/callback", "http://localhost:3000/auth/callback"}
		c.Auth.Providers.Google = GoogleProvider{ClientID: "g", ClientSecret: "s", AllowedDomains: []string{"acme.com"}}
		c.Auth.Providers.GitHub = GitHubProvider{ClientID: "gh", ClientSecretFile: writeFile(t, "s\n"), URL: "https://github.com", AllowedOrganizations: []string{"acme"}}
		c.Auth.Providers.OIDC = OIDCProvider{ClientID: "o", ClientSecret: "s", IssuerURL: "https://sso.acme.com"}
		c.Bootstrap = Bootstrap{OrganizationName: "Acme", OrganizationSlug: "acme", AdminEmail: "ada@acme.com", AdminPasswordFile: writeFile(t, "pw")}

		assert.NoError(t, c.Validate())
	})
	t.Run("Resend beside leftover SMTP settings", func(t *testing.T) {
		c := validConfig(t)
		c.Notifications.Email = NotificationEmail{Provider: "resend", APIKeyValue: "re_x", From: "Ivaldi <ivaldi@example.com>", SMTPAddress: "smtp.resend.com:587", Username: "resend", PasswordValue: "re_x", TLS: "starttls"}

		assert.NoError(t, c.Validate())
		assert.True(t, c.Notifications.Email.Enabled())
	})
	t.Run("cloud with platform providers", func(t *testing.T) {
		c := validConfig(t)
		c.DeploymentMode = string(DeploymentModeCloud)
		c.ExternalURL = "https://cloud.ivaldi.dev"
		c.Auth.Platform.Google = PlatformGoogleProvider{ClientID: "g", ClientSecret: "s"}
		c.Auth.Platform.GitHub = PlatformGitHubProvider{ClientID: "gh", ClientSecret: "s"}

		assert.NoError(t, c.Validate())
	})
	t.Run("ephemeral signing key instead of key files", func(t *testing.T) {
		c := validConfig(t)
		c.Auth.SigningKeyFiles = nil
		c.Auth.EphemeralSigningKey = true

		assert.NoError(t, c.Validate())
	})
	t.Run("with a platform workload", func(t *testing.T) {
		c := validConfig(t)
		c.Platform.Workloads = []PlatformWorkload{
			{Name: "gateway", Component: "gateway", PublicKeyFiles: []string{publicKeyFile(t)}},
		}

		assert.NoError(t, c.Validate())
	})
	t.Run("signing keys from one environment PEM bundle", func(t *testing.T) {
		c := validConfig(t)
		c.Auth.SigningKeyFiles = nil
		c.Auth.SigningKeys = "PEM bundle"

		assert.NoError(t, c.Validate())
	})
	t.Run("gateway public keys from the environment", func(t *testing.T) {
		c := validConfig(t)
		c.Platform.GatewayPublicKeys = readFile(t, publicKeyFile(t)) + readFile(t, publicKeyFile(t))

		assert.NoError(t, c.Validate())
	})
	t.Run("Redis connection URL", func(t *testing.T) {
		c := validConfig(t)
		c.Redis.URL = "rediss://default:secret@redis.example.com:6380/2"

		assert.NoError(t, c.Validate())
	})
}

func TestValidateRefuses(t *testing.T) {
	tests := []struct {
		name   string
		change func(t *testing.T, c *Config)
		want   string
	}{
		{"unknown deployment mode", func(_ *testing.T, c *Config) { c.DeploymentMode = "hybrid" }, `deployment_mode "hybrid"`},
		{"relative external URL", func(_ *testing.T, c *Config) { c.ExternalURL = "ivaldi.example.com" }, "absolute http or https"},
		{"external URL with a path", func(_ *testing.T, c *Config) { c.ExternalURL = "https://example.com/ivaldi" }, "no path"},
		{"plain http to a public host", func(_ *testing.T, c *Config) { c.ExternalURL = "http://ivaldi.example.com" }, "must use https"},
		{"no signing key", func(_ *testing.T, c *Config) { c.Auth.SigningKeyFiles = nil }, "signing_key_files"},
		{"a federation key that signs access tokens", func(_ *testing.T, c *Config) {
			c.SecretStores.Federation.SigningKeyFiles = []string{"/keys/current.pem"}
		}, "must not share a key with auth.signing_key_files"},
		{"no login page", func(_ *testing.T, c *Config) { c.Auth.LoginURL = "" }, "auth.login_url is required"},
		{"login page over plain http", func(_ *testing.T, c *Config) { c.Auth.LoginURL = "http://app.example.com/login" }, "auth.login_url"},
		{"zero Session credential lifetime", func(_ *testing.T, c *Config) { c.Auth.SessionCredentialTTL = 0 }, "auth.session_credential_ttl must be at least one second"},
		{"sub-second Session credential lifetime", func(_ *testing.T, c *Config) { c.Auth.SessionCredentialTTL = time.Second - time.Nanosecond }, "auth.session_credential_ttl must be at least one second"},
		{"blank Session audience", func(_ *testing.T, c *Config) { c.Auth.SessionTokenAudiences = []string{" "} }, "auth.session_token_audiences"},
		{"zero token lifetime", func(_ *testing.T, c *Config) { c.Auth.AccessTokenTTL = 0 }, "auth.access_token_ttl must be positive"},
		{"zero agent poll interval", func(_ *testing.T, c *Config) { c.Runners.AgentPollInterval = 0 }, "runners.agent_poll_interval must be positive"},
		{"negative agent watch interval", func(_ *testing.T, c *Config) { c.Runners.AgentWatchInterval = -time.Second }, "runners.agent_watch_interval must be positive"},
		{"web redirect over plain http", func(_ *testing.T, c *Config) {
			c.Auth.WebClient.RedirectURIs = []string{"http://app.example.com/cb"}
		}, "must use https"},
		{"web redirect with a fragment", func(_ *testing.T, c *Config) {
			c.Auth.WebClient.RedirectURIs = []string{"https://app.example.com/cb#x"}
		}, "without a fragment"},
		{"unrestricted Google", func(_ *testing.T, c *Config) {
			c.Auth.Providers.Google = GoogleProvider{ClientID: "g", ClientSecret: "s"}
		}, "google needs allowed_domains or allowed_emails"},
		{"unrestricted GitHub", func(_ *testing.T, c *Config) {
			c.Auth.Providers.GitHub = GitHubProvider{ClientID: "gh", ClientSecret: "s", URL: "https://github.com"}
		}, "github needs allowed_organizations or allowed_emails"},
		{"provider without a secret", func(_ *testing.T, c *Config) {
			c.Auth.Providers.OIDC = OIDCProvider{ClientID: "o", IssuerURL: "https://sso.acme.com"}
		}, "auth.providers.oidc client secret is required"},
		{"provider secret file missing", func(t *testing.T, c *Config) {
			c.Auth.Providers.OIDC = OIDCProvider{ClientID: "o", ClientSecretFile: filepath.Join(t.TempDir(), "absent"), IssuerURL: "https://sso.acme.com"}
		}, "oidc client secret"},
		{"OIDC without an issuer", func(_ *testing.T, c *Config) {
			c.Auth.Providers.OIDC = OIDCProvider{ClientID: "o", ClientSecret: "s"}
		}, "issuer_url"},
		{"OIDC issuer over plain http", func(_ *testing.T, c *Config) {
			c.Auth.Providers.OIDC = OIDCProvider{ClientID: "o", ClientSecret: "s", IssuerURL: "http://localhost:8080/realms/acme"}
		}, "must be an absolute https URL"},
		{"platform providers when self-hosted", func(_ *testing.T, c *Config) {
			c.Auth.Platform.GitHub = PlatformGitHubProvider{ClientID: "gh", ClientSecret: "s"}
		}, "auth.platform providers are only used in cloud mode"},
		{"installation providers in the cloud", func(_ *testing.T, c *Config) {
			c.DeploymentMode = string(DeploymentModeCloud)
			c.Auth.Providers.GitHub = GitHubProvider{ClientID: "gh", ClientSecret: "s", URL: "https://github.com", AllowedEmails: []string{"a@b.c"}}
		}, "auth.providers are only used in self-hosted mode"},
		{"bootstrap in the cloud", func(_ *testing.T, c *Config) {
			c.DeploymentMode = string(DeploymentModeCloud)
			c.Bootstrap = Bootstrap{OrganizationName: "Acme", AdminEmail: "ada@acme.com"}
		}, "bootstrap is only used in self-hosted mode"},
		{"bootstrap without an admin", func(_ *testing.T, c *Config) {
			c.Bootstrap = Bootstrap{OrganizationName: "Acme"}
		}, "bootstrap.admin_email is required"},
		{"bootstrap with a malformed admin email", func(_ *testing.T, c *Config) {
			c.Bootstrap = Bootstrap{OrganizationName: "Acme", AdminEmail: "Ada <ada@acme.com>"}
		}, "is not an email address"},
		{"admin password without built-in accounts", func(t *testing.T, c *Config) {
			c.Bootstrap = Bootstrap{OrganizationName: "Acme", AdminEmail: "ada@acme.com", AdminPasswordFile: writeFile(t, "pw")}
		}, "admin_password_file needs auth.builtin_accounts"},
		{"redis password file missing", func(t *testing.T, c *Config) {
			c.Redis.PasswordFile = filepath.Join(t.TempDir(), "absent")
		}, "redis.password_file"},
		{"redis CA file missing", func(t *testing.T, c *Config) {
			c.Redis.TLS = true
			c.Redis.CAFile = filepath.Join(t.TempDir(), "absent")
		}, "redis.ca_file: stat"},
		{"redis CA file without TLS", func(t *testing.T, c *Config) {
			c.Redis.CAFile = writeFile(t, "ca")
		}, "redis.ca_file needs redis.tls"},
		{"email in plain text to another host", func(_ *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{SMTPAddress: "smtp.example.com:25", From: "ivaldi@example.com", TLS: "none"}
		}, "only allowed for a server on this host"},
		{"email without a sender", func(_ *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{SMTPAddress: "smtp.example.com:587", TLS: "starttls"}
		}, "notifications.email.from"},
		{"email password without a username", func(t *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{SMTPAddress: "smtp.example.com:587", From: "ivaldi@example.com", TLS: "starttls", PasswordFile: writeFile(t, "pw")}
		}, "password_file needs notifications.email.username"},
		{"unknown email provider", func(_ *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{Provider: "sendmail", From: "ivaldi@example.com"}
		}, "must be smtp or resend"},
		{"Resend without an API key", func(_ *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{Provider: "resend", From: "ivaldi@example.com"}
		}, "notifications.email.api_key is required"},
		{"Resend without a sender", func(_ *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{Provider: "resend", APIKeyValue: "re_x"}
		}, "notifications.email.from"},
		{"email API key without its provider", func(_ *testing.T, c *Config) {
			c.Notifications.Email = NotificationEmail{APIKeyValue: "re_x"}
		}, "api_key needs notifications.email.provider resend"},
		{"platform workload without a name", func(t *testing.T, c *Config) {
			c.Platform.Workloads = []PlatformWorkload{{Component: "gateway", PublicKeyFiles: []string{publicKeyFile(t)}}}
		}, "platform.workloads[0].name is required"},
		{"platform workload named twice", func(t *testing.T, c *Config) {
			w := PlatformWorkload{Name: "gateway", Component: "gateway", PublicKeyFiles: []string{publicKeyFile(t)}}
			c.Platform.Workloads = []PlatformWorkload{w, w}
		}, "the name \"gateway\" is used twice"},
		{"platform workload without keys", func(t *testing.T, c *Config) {
			c.Platform.Workloads = []PlatformWorkload{{Name: "gateway", Component: "gateway"}}
		}, "public_key_files needs at least one key"},
		{"platform workload key that is not a key", func(t *testing.T, c *Config) {
			c.Platform.Workloads = []PlatformWorkload{{Name: "gateway", Component: "gateway", PublicKeyFiles: []string{writeFile(t, "nope")}}}
		}, "expected a PEM"},
		{"gateway public keys and a gateway workload", func(t *testing.T, c *Config) {
			c.Platform.Workloads = []PlatformWorkload{{Name: "gateway", Component: "gateway", PublicKeyFiles: []string{publicKeyFile(t)}}}
			c.Platform.GatewayPublicKeys = readFile(t, publicKeyFile(t))
		}, "cannot be set with a gateway entry"},
		{"gateway public keys that are not a key", func(_ *testing.T, c *Config) {
			c.Platform.GatewayPublicKeys = "nope"
		}, "expected a PEM"},
		{"Redis URL and address", func(_ *testing.T, c *Config) {
			c.Redis.URL = "redis://redis.example.com:6379"
			c.Redis.Address = "other:6379"
		}, "either url or address"},
		{"Redis URL with a CA but no TLS", func(_ *testing.T, c *Config) {
			c.Redis.URL = "redis://redis.example.com:6379"
			c.Redis.CACertificate = "ca"
		}, "redis.ca needs redis.tls"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validConfig(t)
			tt.change(t, c)

			err := c.Validate()

			var verr *ValidationError
			require.ErrorAs(t, err, &verr)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	c := validConfig(t)
	c.DeploymentMode = "hybrid"
	c.Auth.SigningKeyFiles = nil
	c.Bootstrap.OrganizationName = "Acme"

	var verr *ValidationError
	require.ErrorAs(t, c.Validate(), &verr)
	assert.Len(t, verr.Problems, 3)
}

func TestJITProvisioning(t *testing.T) {
	path := writeFile(t, `
auth:
  providers:
    github:
      jit_provisioning: false
`)
	var c Config
	require.NoError(t, env.Load(&c, env.Options{YAMLPath: path, Source: lookup(nil)}))

	assert.False(t, c.Auth.Providers.GitHub.JIT(), "YAML can turn it off; the default does not override false")
	assert.True(t, c.Auth.Providers.Google.JIT(), "on by default")
	assert.True(t, OIDCProvider{}.JIT(), "on when unset")
}

func TestGitHubInstallCallbackURL(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  Config
		want string
	}{
		"derived from the sign-in page's host": {
			cfg:  Config{Auth: Auth{LoginURL: "https://app.example.com/login?x=1"}},
			want: "https://app.example.com/settings/connections/github/callback",
		},
		"set explicitly": {
			cfg: Config{
				Auth:           Auth{LoginURL: "https://app.example.com/login"},
				VersionControl: VersionControl{GitHub: GitHubApp{InstallCallbackURL: "https://web.example.com/gh"}},
			},
			want: "https://web.example.com/gh",
		},
		"no sign-in page": {cfg: Config{}, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.cfg.GitHubInstallCallbackURL())
		})
	}
}

// publicKeyFile writes a PEM Ed25519 public key and returns its path.
func publicKeyFile(t *testing.T) string {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(public)
	require.NoError(t, err)
	return writeFile(t, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}
