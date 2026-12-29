package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/env"
)

func lookup(vars map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vars[k]
		return v, ok
	}
}

func TestDefaults(t *testing.T) {
	var c Config
	require.NoError(t, env.Parse(&c, env.Options{Source: lookup(nil)}))

	assert.Equal(t, "http://localhost:8660", c.ExternalURL)
	assert.Equal(t, 30*time.Second, c.ShutdownTimeout)
	assert.Equal(t, time.Hour, c.Runners.EnrollmentTokenTTL)
	assert.Equal(t, 24*time.Hour, c.Runners.WorkloadCredentialTTL)
	assert.Equal(t, 15*time.Minute, c.Auth.AccessTokenTTL)
	assert.Equal(t, 15*time.Minute, c.Auth.SessionCredentialTTL)
	assert.False(t, c.Auth.BuiltinAccounts, "built-in accounts are opt-in")
	assert.False(t, c.Auth.EphemeralSigningKey)
	assert.Equal(t, 12*time.Hour, c.Auth.SignInSessionTTL)
	assert.Equal(t, EncryptionLocal, c.Encryption.Provider)
	assert.Equal(t, "localhost:6379", c.Redis.Address)
	assert.Equal(t, 5*time.Second, c.Redis.DialTimeout)
	assert.Equal(t, "ivaldi:gateway:events", c.Events.Stream)
	assert.Equal(t, "control-plane", c.Events.ConsumerGroup)
	assert.Equal(t, 5*time.Minute, c.Events.ClaimIdleTimeout)
	assert.Equal(t, 5, c.Events.MaxDeliveries)
	assert.Equal(t, "ivaldi:gateway:events:dead", c.Events.DeadLetterStream)
	assert.Equal(t, "ivaldi:control-plane:events", c.Outbox.Stream)
	assert.Equal(t, 8662, c.Telemetry.Port)
	assert.InDelta(t, 0.1, c.Telemetry.TraceSampleRatio, 1e-9)
	assert.False(t, c.Persistence.MigrateOnStart)
	assert.Equal(t, "logs", c.Logging.Directory)
}

func TestProviders(t *testing.T) {
	secretFile := filepath.Join(t.TempDir(), "github-secret")
	require.NoError(t, os.WriteFile(secretFile, []byte("gh-secret\n"), 0o600))
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
auth:
  providers:
    google:
      client_id: 123.apps.googleusercontent.com
      client_secret: ignored-in-yaml
      allowed_domains: [acme.com]
    github:
      client_id: Iv1.abc
      client_secret_file: `+secretFile+`
      allowed_organizations: [acme]
`), 0o600))

	var c Config
	require.NoError(t, env.Load(&c, env.Options{YAMLPath: path, Source: lookup(map[string]string{
		"IVALDI_AUTH_GOOGLE_CLIENT_SECRET": "g-secret",
	})}))
	p := c.Auth.Providers

	assert.True(t, p.Google.Enabled())
	assert.True(t, p.GitHub.Enabled())
	assert.False(t, p.OIDC.Enabled(), "a provider without a client ID is off")

	google, err := p.Google.Secret()
	require.NoError(t, err)
	assert.Equal(t, "g-secret", google.Reveal(), "the secret comes from the environment; YAML cannot set it")
	assert.Equal(t, []string{"acme.com"}, p.Google.AllowedDomains)

	github, err := p.GitHub.Secret()
	require.NoError(t, err)
	assert.Equal(t, "gh-secret", github.Reveal(), "read from the file, without its trailing newline")
	assert.Equal(t, "https://github.com", p.GitHub.URL)
	assert.Equal(t, []string{"acme"}, p.GitHub.AllowedOrganizations)

	assert.Equal(t, []string{"email", "profile"}, p.OIDC.Scopes)
	assert.Equal(t, "Single sign-on", p.OIDC.DisplayName)
}

func TestProviderSecretNeedsOneSource(t *testing.T) {
	both := GitHubProvider{ClientSecret: "x", ClientSecretFile: "/run/secret"}
	_, err := both.Secret()
	assert.ErrorContains(t, err, "not both")

	missing := GitHubProvider{ClientSecretFile: filepath.Join(t.TempDir(), "absent")}
	_, err = missing.Secret()
	assert.Error(t, err)

	none, err := GitHubProvider{}.Secret()
	require.NoError(t, err)
	assert.Empty(t, none.Reveal())
}

func TestSecretIsRedacted(t *testing.T) {
	c := Config{Auth: Auth{Providers: Providers{GitHub: GitHubProvider{ClientID: "Iv1.abc", ClientSecret: "hunter2"}}}}

	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.NotContains(t, fmt.Sprintf(format, c), "hunter2", format)
	}
	b, err := json.Marshal(c)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "hunter2")
	assert.Contains(t, string(b), redacted)
	assert.Equal(t, "hunter2", c.Auth.Providers.GitHub.ClientSecret.Reveal())
	assert.Empty(t, Secret("").String(), "an unset secret prints as empty, so it is clear it is unset")
}

func TestEnvironmentOverridesYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
external_url: https://ivaldi.example.com
auth:
  signing_key_files: [/keys/current.pem, /keys/previous.pem]
  access_token_ttl: 5m
encryption:
  provider: aws-kms
  aws_kms_key_id: alias/ivaldi
redis:
  address: redis.internal:6380
  tls: true
events:
  consumer_name: cp-0
`), 0o600))

	var c Config
	require.NoError(t, env.Load(&c, env.Options{YAMLPath: path, Source: lookup(map[string]string{
		"IVALDI_AUTH_ACCESS_TOKEN_TTL": "10m",
		"IVALDI_EVENTS_CONCURRENCY":    "32",
	})}))

	assert.Equal(t, "https://ivaldi.example.com", c.ExternalURL)
	assert.Equal(t, []string{"/keys/current.pem", "/keys/previous.pem"}, c.Auth.SigningKeyFiles)
	assert.Equal(t, 10*time.Minute, c.Auth.AccessTokenTTL)
	assert.Equal(t, 720*time.Hour, c.Auth.RefreshTokenTTL, "unset keys keep their defaults")
	assert.Equal(t, EncryptionAWSKMS, c.Encryption.Provider)
	assert.Equal(t, "alias/ivaldi", c.Encryption.AWSKMSKeyID)
	assert.Equal(t, "redis.internal:6380", c.Redis.Address)
	assert.True(t, c.Redis.TLS)
	assert.Equal(t, "cp-0", c.Events.ConsumerName)
	assert.Equal(t, 32, c.Events.Concurrency)
	assert.Equal(t, "control-plane", c.Events.ConsumerGroup, "unset keys keep their defaults")
}

func TestSecretValuesFromEnvironment(t *testing.T) {
	var c Config
	require.NoError(t, env.Parse(&c, env.Options{Source: lookup(map[string]string{
		"IVALDI_DATABASE_URL":                          "postgres://user:pass@db/ivaldi",
		"IVALDI_REDIS_PASSWORD":                        "redis-pass",
		"IVALDI_REDIS_CA":                              "ca-pem",
		"IVALDI_BOOTSTRAP_ADMIN_PASSWORD":              "bootstrap-pass",
		"IVALDI_ENCRYPTION_LOCAL_KEY":                  "kek-value",
		"IVALDI_ENCRYPTION_VAULT_TOKEN":                "vault-token",
		"IVALDI_VERSION_CONTROL_GITHUB_PRIVATE_KEY":    "github-pem",
		"IVALDI_NOTIFICATIONS_EMAIL_PASSWORD":          "smtp-pass",
		"IVALDI_NOTIFICATIONS_EMAIL_API_KEY":           "email-key",
		"IVALDI_AUTH_SIGNING_KEYS":                     "signing-pem",
		"IVALDI_SECRET_STORES_FEDERATION_SIGNING_KEYS": "federation-pem",
		"IVALDI_PLATFORM_GATEWAY_PUBLIC_KEYS":          "public-pem",
	})}))

	pw, err := c.Redis.Password()
	require.NoError(t, err)
	assert.Equal(t, "redis-pass", pw.Reveal())
	ca, err := c.Redis.CA()
	require.NoError(t, err)
	assert.Equal(t, "ca-pem", ca.Reveal())
	admin, err := c.Bootstrap.AdminPasswordSecret()
	require.NoError(t, err)
	assert.Equal(t, "bootstrap-pass", admin.Reveal())
	kek, err := c.Encryption.LocalKeySecret()
	require.NoError(t, err)
	assert.Equal(t, "kek-value", kek.Reveal())
	vault, err := c.Encryption.VaultToken()
	require.NoError(t, err)
	assert.Equal(t, "vault-token", vault.Reveal())
	ghKey, err := c.VersionControl.GitHub.PrivateKey()
	require.NoError(t, err)
	assert.Equal(t, "github-pem", string(ghKey))
	smtp, err := c.Notifications.Email.Password()
	require.NoError(t, err)
	assert.Equal(t, "smtp-pass", smtp.Reveal())
	emailKey, err := c.Notifications.Email.APIKey()
	require.NoError(t, err)
	assert.Equal(t, "email-key", emailKey.Reveal())

	files, pem, err := c.Auth.SigningKeySource()
	require.NoError(t, err)
	assert.Empty(t, files)
	assert.Equal(t, "signing-pem", pem.Reveal())
	files, pem, err = c.SecretStores.Federation.SigningKeySource()
	require.NoError(t, err)
	assert.Empty(t, files)
	assert.Equal(t, "federation-pem", pem.Reveal())
	assert.Equal(t, "public-pem", c.Platform.GatewayPublicKeys)
}

func TestSecretValueAndFileCannotBothBeSet(t *testing.T) {
	path := writeFile(t, "from-file\n")

	assert.ErrorContains(t, func() error {
		_, err := (Redis{PasswordValue: "x", PasswordFile: path}).Password()
		return err
	}(), "not both")
	assert.ErrorContains(t, func() error {
		_, err := (NotificationEmail{PasswordValue: "x", PasswordFile: path}).Password()
		return err
	}(), "not both")
	assert.ErrorContains(t, func() error {
		_, err := (Bootstrap{AdminPassword: "x", AdminPasswordFile: path}).AdminPasswordSecret()
		return err
	}(), "not both")
	assert.ErrorContains(t, func() error {
		_, err := (Encryption{LocalKeyValue: "x", LocalKeyFile: path}).LocalKeySecret()
		return err
	}(), "not both")
	assert.ErrorContains(t, func() error {
		_, err := (GitHubApp{PrivateKeyValue: "x", PrivateKeyFile: path}).PrivateKey()
		return err
	}(), "not both")
	assert.ErrorContains(t, func() error {
		_, _, err := (Auth{SigningKeys: "x", SigningKeyFiles: []string{path}}).SigningKeySource()
		return err
	}(), "not both")
}

func TestLocalKeyFileIsReadUntrimmed(t *testing.T) {
	// A raw 32-byte key whose last byte is a newline must keep it.
	key := []byte("0123456789abcdef0123456789abcde\n")
	require.Len(t, key, 32)
	path := writeFile(t, string(key))

	got, err := (Encryption{LocalKeyFile: path}).LocalKeySecret()
	require.NoError(t, err)
	assert.Equal(t, string(key), got.Reveal())
}

func TestRedisURL(t *testing.T) {
	var c Config
	require.NoError(t, env.Parse(&c, env.Options{Source: lookup(map[string]string{
		"IVALDI_REDIS_URL":          "rediss://default:secret@redis.example.com:6380/2",
		"IVALDI_REDIS_CA":           "ca-pem",
		"IVALDI_REDIS_DIAL_TIMEOUT": "7s",
	})}))

	connection, err := c.Redis.ClientConfig()
	require.NoError(t, err)
	assert.Equal(t, "redis.example.com:6380", connection.Address)
	assert.Equal(t, "default", connection.Username)
	assert.Equal(t, "secret", connection.Password)
	assert.Equal(t, 2, connection.Database)
	assert.True(t, connection.TLS)
	assert.Equal(t, []byte("ca-pem"), connection.CAPEM)
	assert.Equal(t, 7*time.Second, connection.DialTimeout)

	c.Redis.Address = "other:6379"
	_, err = c.Redis.ClientConfig()
	assert.ErrorContains(t, err, "not both")
}
