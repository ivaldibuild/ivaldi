package config

import (
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Mode returns the deployment mode.
func (c *Config) Mode() DeploymentMode { return DeploymentMode(c.DeploymentMode) }

// IssuerURL is ExternalURL without a trailing slash. It is the OAuth issuer,
// the API's resource identifier, and its access tokens' audience, which must
// all be the same string.
func (c *Config) IssuerURL() string { return strings.TrimRight(c.ExternalURL, "/") }

// ValidationError lists every problem with a configuration, so an operator
// can fix them all at once.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "invalid configuration:\n  - " + strings.Join(e.Problems, "\n  - ")
}

// Validate checks what the control plane needs before it starts, beyond what
// parsing checks. It reads the files that hold secrets, so a missing one is
// found at start rather than at the first sign-in.
func (c *Config) Validate() error {
	v := &validator{}

	switch c.Mode() {
	case DeploymentModeSelfHosted, DeploymentModeCloud:
	default:
		v.addf("deployment_mode %q must be %q or %q", c.DeploymentMode, DeploymentModeSelfHosted, DeploymentModeCloud)
	}
	v.externalURL(c.ExternalURL)
	c.validateAuth(v)
	c.validateBootstrap(v)
	c.validateVersionControl(v)
	c.validateRedis(v)
	c.validatePlatform(v)
	c.validateNotificationEmail(v)

	if len(v.problems) > 0 {
		return &ValidationError{Problems: v.problems}
	}
	return nil
}

func (c *Config) validateAuth(v *validator) {
	// The control plane sends these intervals to runtime agents, which have
	// no flags of their own: a zero would tell a runtime agent to poll constantly.
	for name, d := range map[string]int64{
		"runners.heartbeat_interval":   int64(c.Runners.HeartbeatInterval),
		"runners.agent_poll_interval":  int64(c.Runners.AgentPollInterval),
		"runners.agent_watch_interval": int64(c.Runners.AgentWatchInterval),
	} {
		if d <= 0 {
			v.addf("%s must be positive", name)
		}
	}

	a := c.Auth
	for _, aud := range a.SessionTokenAudiences {
		if aud == "" || strings.TrimSpace(aud) != aud {
			v.addf("auth.session_token_audiences must contain non-empty audience identifiers without surrounding spaces")
		}
	}
	apiFiles, apiPEM, err := a.SigningKeySource()
	if err != nil {
		v.addf("%v", err)
	} else if len(apiFiles) == 0 && apiPEM == "" && !a.EphemeralSigningKey {
		v.addf("auth.signing_key_files or auth.signing_keys needs at least one PEM private key, or set auth.ephemeral_signing_key for local development")
	}
	fedFiles, fedPEM, err := c.SecretStores.Federation.SigningKeySource()
	if err != nil {
		v.addf("%v", err)
	}
	// A store that trusts the federation issuer must never accept an API
	// access token, so the two never share a key.
	for _, f := range fedFiles {
		if slices.Contains(apiFiles, f) {
			v.addf("secret_stores.federation.signing_key_files must not share a key with auth.signing_key_files: %s is in both", f)
		}
	}
	if fedPEM != "" && apiPEM != "" && fedPEM == apiPEM {
		v.addf("secret_stores.federation.signing_keys must not share a key with auth.signing_keys")
	}
	// Session token timestamps are encoded in whole seconds.
	if a.SessionCredentialTTL < time.Second {
		v.addf("auth.session_credential_ttl must be at least one second")
	}
	for name, d := range map[string]int64{
		"auth.access_token_ttl":       int64(a.AccessTokenTTL),
		"auth.refresh_token_ttl":      int64(a.RefreshTokenTTL),
		"auth.authorization_code_ttl": int64(a.AuthorizationCodeTTL),
		"auth.sign_in_session_ttl":    int64(a.SignInSessionTTL),
	} {
		if d <= 0 {
			v.addf("%s must be positive", name)
		}
	}
	if a.LoginURL == "" {
		v.addf("auth.login_url is required: the frontend page the authorization server sends people to sign in")
	} else {
		v.redirectURI("auth.login_url", a.LoginURL)
	}
	for _, uri := range a.WebClient.RedirectURIs {
		v.redirectURI("auth.web_client.redirect_uris", uri)
	}

	p := a.Providers
	installation := p.Google.Enabled() || p.GitHub.Enabled() || p.OIDC.Enabled()
	platform := a.Platform.Google.Enabled() || a.Platform.GitHub.Enabled()
	switch c.Mode() {
	case DeploymentModeSelfHosted:
		if platform {
			v.addf("auth.platform providers are only used in %s mode; use auth.providers", DeploymentModeCloud)
		}
	case DeploymentModeCloud:
		if installation {
			v.addf("auth.providers are only used in %s mode; use auth.platform", DeploymentModeSelfHosted)
		}
	}

	if p.Google.Enabled() {
		if len(p.Google.AllowedDomains) == 0 && len(p.Google.AllowedEmails) == 0 {
			v.addf("auth.providers.google needs allowed_domains or allowed_emails, because Google admits any account")
		}
		v.secret("auth.providers.google client secret", p.Google.Secret)
	}
	if p.GitHub.Enabled() {
		if len(p.GitHub.AllowedOrganizations) == 0 && len(p.GitHub.AllowedEmails) == 0 {
			v.addf("auth.providers.github needs allowed_organizations or allowed_emails, because GitHub admits any account")
		}
		v.httpsURL("auth.providers.github.url", p.GitHub.URL)
		v.secret("auth.providers.github client secret", p.GitHub.Secret)
	}
	if p.OIDC.Enabled() {
		v.httpsURL("auth.providers.oidc.issuer_url", p.OIDC.IssuerURL)
		v.secret("auth.providers.oidc client secret", p.OIDC.Secret)
	}
	if a.Platform.Google.Enabled() {
		v.secret("auth.platform.google client secret", a.Platform.Google.Secret)
	}
	if a.Platform.GitHub.Enabled() {
		v.secret("auth.platform.github client secret", a.Platform.GitHub.Secret)
	}
}

func (c *Config) validateBootstrap(v *validator) {
	b := c.Bootstrap
	set := b.OrganizationSlug != "" || b.OrganizationName != "" || b.AdminEmail != "" ||
		b.AdminPasswordFile != "" || b.AdminPassword != ""
	if !set {
		return
	}
	if c.Mode() == DeploymentModeCloud {
		v.addf("bootstrap is only used in %s mode; the managed cloud creates Organizations through sign-up", DeploymentModeSelfHosted)
		return
	}
	if b.OrganizationName == "" {
		v.addf("bootstrap.organization_name is required")
	}
	if b.AdminEmail == "" {
		v.addf("bootstrap.admin_email is required")
	} else if addr, err := mail.ParseAddress(b.AdminEmail); err != nil || addr.Address != b.AdminEmail {
		v.addf("bootstrap.admin_email %q is not an email address", b.AdminEmail)
	}
	passwordSet := b.AdminPasswordFile != "" || b.AdminPassword != ""
	if passwordSet {
		_, err := b.AdminPasswordSecret()
		if err != nil {
			v.addf("%v", err)
		}
		if !c.Auth.BuiltinAccounts {
			if b.AdminPasswordFile != "" {
				v.addf("bootstrap.admin_password_file needs auth.builtin_accounts")
			} else {
				v.addf("bootstrap.admin_password needs auth.builtin_accounts")
			}
		}
		if b.AdminPasswordFile != "" {
			if _, statErr := os.Stat(b.AdminPasswordFile); statErr != nil {
				v.addf("bootstrap.admin_password_file: %v", statErr)
			}
		}
	}
}

// validateRedis checks the files the Redis connection reads at startup, so a
// missing one is found then rather than when the relay first publishes.
func (c *Config) validateRedis(v *validator) {
	if err := c.Redis.ValidateClient(); err != nil {
		v.addf("%v", err)
	}
	connection, err := c.Redis.ClientConfig()
	if err == nil && (c.Redis.CAFile != "" || c.Redis.CACertificate != "") && !connection.TLS {
		if c.Redis.CAFile != "" {
			v.addf("redis.ca_file needs redis.tls")
		} else {
			v.addf("redis.ca needs redis.tls")
		}
	}
	for _, f := range []struct{ name, path string }{
		{"redis.password_file", c.Redis.PasswordFile},
		{"redis.ca_file", c.Redis.CAFile},
	} {
		if f.path == "" {
			continue
		}
		if _, err := os.Stat(f.path); err != nil {
			v.addf("%s: %v", f.name, err)
		}
	}
}

// validateNotificationEmail checks how notifications are emailed, when email
// is on.
func (c *Config) validateNotificationEmail(v *validator) {
	e := c.Notifications.Email
	switch e.Provider {
	case EmailProviderResend:
		v.secret("notifications.email.api_key", e.APIKey)
		v.emailSender(e.From)
		return
	case "", EmailProviderSMTP:
		if e.APIKeyFile != "" || e.APIKeyValue != "" {
			v.addf("notifications.email.api_key needs notifications.email.provider resend")
		}
	default:
		v.addf("notifications.email.provider %q must be smtp or resend", e.Provider)
		return
	}
	if !e.Enabled() {
		return
	}
	host, _, err := net.SplitHostPort(e.SMTPAddress)
	if err != nil {
		v.addf("notifications.email.smtp_address %q must be host:port", e.SMTPAddress)
	}
	v.emailSender(e.From)
	switch e.TLS {
	case "starttls", "tls":
	case "none":
		if host != "localhost" && !net.ParseIP(host).IsLoopback() {
			v.addf("notifications.email.tls none sends in plain text, so it is only allowed for a server on this host")
		}
	default:
		v.addf("notifications.email.tls %q must be starttls, tls, or none", e.TLS)
	}
	if (e.PasswordFile != "" || e.PasswordValue != "") && e.Username == "" {
		if e.PasswordFile != "" {
			v.addf("notifications.email.password_file needs notifications.email.username")
		} else {
			v.addf("notifications.email.password needs notifications.email.username")
		}
	}
	if _, err := e.Password(); err != nil {
		v.addf("%v", err)
	}
}

// validatePlatform checks each platform workload's name, component, and
// keys. Which components may be platform workloads is IAM's rule, checked
// when bootstrap applies them.
func (c *Config) validatePlatform(v *validator) {
	workloads, err := c.Platform.ResolveWorkloads()
	if err != nil {
		v.addf("%v", err)
		return
	}
	names := map[string]bool{}
	for i, w := range workloads {
		switch {
		case w.Name == "":
			v.addf("platform.workloads[%d].name is required", i)
		case names[w.Name]:
			v.addf("platform.workloads: the name %q is used twice", w.Name)
		}
		names[w.Name] = true
		if w.Component == "" {
			v.addf("platform.workloads[%d].component is required", i)
		}
		if len(w.PublicKeyFiles) == 0 && w.PublicKeyPEM == "" {
			v.addf("platform.workloads[%d].public_key_files needs at least one key", i)
		}
		if _, err := w.PublicKeys(); err != nil {
			v.addf("%v", err)
		}
	}
}

type validator struct {
	problems []string
}

func (v *validator) addf(format string, args ...any) {
	v.problems = append(v.problems, fmt.Sprintf(format, args...))
}

// secret checks that an enabled provider's client secret resolves to a value.
func (v *validator) secret(name string, resolve func() (Secret, error)) {
	s, err := resolve()
	switch {
	case err != nil:
		v.addf("%v", err)
	case s == "":
		v.addf("%s is required", name)
	}
}

// emailSender checks the address notifications are emailed from.
func (v *validator) emailSender(from string) {
	if _, err := mail.ParseAddress(from); err != nil {
		v.addf("notifications.email.from %q must be an email address, such as Ivaldi <ivaldi@example.com>", from)
	}
}

// externalURL checks the address clients reach the control plane at. It is
// the OAuth issuer, which RFC 8414 requires to have no query or fragment;
// paths are refused too, because the well-known documents sit at the root.
func (v *validator) externalURL(raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		v.addf("external_url %q must be an absolute http or https URL", raw)
		return
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		v.addf("external_url %q must have no path, query, or fragment", raw)
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		v.addf("external_url %q must use https unless it is a loopback address", raw)
	}
}

// httpsURL checks an identity provider's address. Tokens and secrets travel
// to it, so it must use https.
func (v *validator) httpsURL(field, raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != "https" {
		v.addf("%s %q must be an absolute https URL", field, raw)
	}
}

func (v *validator) redirectURI(field, raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" {
		v.addf("%s %q must be an absolute URL without a fragment", field, raw)
		return
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		v.addf("%s %q must use https unless it is a loopback address", field, raw)
	}
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
