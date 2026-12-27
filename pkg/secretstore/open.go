package secretstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Grant is the access the control plane granted to one store: a JWT for a
// federated store, or a credential it minted for a brokered one.
type Grant struct {
	JWT        string
	Credential *Credential
}

// Credential is a minted credential: a token, or AWS session credentials.
type Credential struct {
	Token           string
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// Secrets lists what must be masked in the grant.
func (g Grant) Secrets() []string {
	secrets := []string{g.JWT}
	if c := g.Credential; c != nil {
		secrets = append(secrets, c.Token, c.SecretAccessKey, c.SessionToken)
	}
	return slices.DeleteFunc(secrets, func(s string) bool { return s == "" })
}

// Addresses are the servers a reader's operator lets it send a grant to. A
// store's address comes from the control plane, where whoever manages a
// Workspace's stores sets it, so a store at any other address is refused.
// Doppler's API, AWS, and Infisical Cloud are always allowed, because a store
// cannot name another address for them.
type Addresses []string

// Allow reports whether the operator listed address.
func (a Addresses) Allow(address string) bool {
	return slices.ContainsFunc(a, func(allowed string) bool {
		return trimAddress(allowed) != "" && trimAddress(allowed) == trimAddress(address)
	})
}

// AllowInfisical reports whether site is Infisical Cloud's or listed.
func (a Addresses) AllowInfisical(site string) bool {
	return slices.Contains(InfisicalSites, trimAddress(site)) || a.Allow(site)
}

// OwnAddress is where a store runs when it is not a provider's own service,
// and so what a reader's operator must list. It is empty for the others.
func (s StoreSettings) OwnAddress() string {
	switch {
	case s.Vault != nil:
		return s.Vault.Address
	case s.Infisical != nil && !slices.Contains(InfisicalSites, trimAddress(s.Infisical.SiteURL)):
		return s.Infisical.SiteURL
	}
	return ""
}

func trimAddress(a string) string { return strings.TrimRight(strings.TrimSpace(a), "/") }

// ErrNoGrant means that the control plane granted no access to a store whose
// mode needs a grant.
var ErrNoGrant = errors.New("the control plane granted no access")

// AddressError means that the reader's operator did not list a store's address.
type AddressError struct {
	StoreID string
	Kind    Kind
	Address string
}

func (e *AddressError) Error() string {
	name := "a Vault"
	if e.Kind == KindInfisical {
		name = "an Infisical"
	}
	return fmt.Sprintf("secret store %s is %s at %s, which is not set up as an address to log in to", e.StoreID, name, e.Address)
}

// Opener opens stores with what the control plane granted.
type Opener struct {
	Addresses Addresses
	// SessionName is what AWS records the reads of a federated store under.
	SessionName string
	// Mask is given each credential that a store gives in exchange for a JWT.
	Mask func(string)
}

// Open opens a federated or a brokered store. A store logs in on first use,
// and once, so a retry reads with the same credential.
func (o Opener) Open(ctx context.Context, s StoreSettings, g Grant) (Store, error) {
	switch s.Access.Mode {
	case StoreAccessFederated:
		if g.JWT == "" {
			return nil, noGrant(s)
		}
	case StoreAccessBrokered:
		if g.Credential == nil {
			return nil, noGrant(s)
		}
	default:
		return nil, fmt.Errorf("secret store %s in %q mode is not opened with a grant", s.ID, s.Access.Mode)
	}
	switch s.Kind {
	case KindAWSSecretsManager:
		return o.aws(ctx, s, g)
	case KindVault:
		return o.vault(s, g)
	case KindDoppler:
		return o.doppler(s, g)
	case KindInfisical:
		return o.infisical(s, g)
	}
	return nil, fmt.Errorf("%q secret stores cannot be opened in %s mode", s.Kind, s.Access.Mode)
}

func noGrant(s StoreSettings) error {
	return fmt.Errorf("%w to secret store %s, which is in %s mode", ErrNoGrant, s.ID, s.Access.Mode)
}

func noSettings(s StoreSettings) error {
	return fmt.Errorf("secret store %s has no %s settings", s.ID, s.Kind)
}

func (o Opener) aws(ctx context.Context, s StoreSettings, g Grant) (Store, error) {
	if s.AWS == nil {
		return nil, noSettings(s)
	}
	var api SecretsManagerAPI
	var err error
	if c := g.Credential; c != nil {
		api, err = NewAWSSessionClient(ctx, s.AWS.Region, c.AccessKeyID, c.SecretAccessKey, c.SessionToken)
	} else {
		api, err = NewAWSWebIdentityClient(ctx, s.AWS.Region, s.Access.RoleARN, o.SessionName, g.JWT)
	}
	if err != nil {
		return nil, fmt.Errorf("secret store %s: %w", s.ID, err)
	}
	return NewAWS(api), nil
}

func (o Opener) vault(s StoreSettings, g Grant) (Store, error) {
	if s.Vault == nil {
		return nil, noSettings(s)
	}
	if !o.Addresses.Allow(s.Vault.Address) {
		return nil, &AddressError{StoreID: s.ID, Kind: s.Kind, Address: s.Vault.Address}
	}
	cfg := VaultConfig{Address: s.Vault.Address, Mount: s.Vault.Mount, Namespace: s.Vault.Namespace}
	if g.Credential != nil {
		cfg.Token = g.Credential.Token
		return NewVault(cfg), nil
	}
	cfg.AuthRole, cfg.AuthMount = s.Access.Role, s.Access.AuthMount
	if cfg.AuthMount == "" {
		cfg.AuthMount = "jwt"
	}
	cfg.JWT = func() (string, error) { return g.JWT, nil }
	return NewVault(cfg), nil
}

func (o Opener) doppler(s StoreSettings, g Grant) (Store, error) {
	if s.Doppler == nil {
		return nil, noSettings(s)
	}
	return NewDoppler(DopplerConfig{
		Project: s.Doppler.Project,
		Config:  s.Doppler.Config,
		Token: o.token(g, func(ctx context.Context) (string, error) {
			return DopplerOIDC(ctx, nil, "", s.Access.IdentityID, g.JWT)
		}),
	}), nil
}

func (o Opener) infisical(s StoreSettings, g Grant) (Store, error) {
	if s.Infisical == nil {
		return nil, noSettings(s)
	}
	if !o.Addresses.AllowInfisical(s.Infisical.SiteURL) {
		return nil, &AddressError{StoreID: s.ID, Kind: s.Kind, Address: s.Infisical.SiteURL}
	}
	methods := map[StoreAuthMethod]InfisicalMethod{StoreAuthOIDC: InfisicalOIDC, StoreAuthJWT: InfisicalJWT}
	method, ok := methods[s.Access.Method]
	if !ok && g.Credential == nil {
		return nil, fmt.Errorf("secret store %s cannot log in to Infisical with method %q in federated mode", s.ID, s.Access.Method)
	}
	return NewInfisical(InfisicalConfig{
		SiteURL:     s.Infisical.SiteURL,
		ProjectID:   s.Infisical.ProjectID,
		Environment: s.Infisical.Environment,
		SecretPath:  s.Infisical.SecretPath,
		Token: o.token(g, func(ctx context.Context) (string, error) {
			return InfisicalLogin(ctx, nil, s.Infisical.SiteURL, method, s.Access.IdentityID, g.JWT)
		}),
	}), nil
}

// token returns the minted token, or what login gives.
func (o Opener) token(g Grant, login func(context.Context) (string, error)) func(context.Context) (string, error) {
	if g.Credential != nil {
		return func(context.Context) (string, error) { return g.Credential.Token, nil }
	}
	return LoginOnce(login, o.Mask)
}

// LoginOnce logs in on the first call and masks and keeps what it gave. It is
// not safe for concurrent use.
func LoginOnce(login func(context.Context) (string, error), mask func(string)) func(context.Context) (string, error) {
	var token string
	return func(ctx context.Context) (string, error) {
		if token != "" {
			return token, nil
		}
		t, err := login(ctx)
		if err != nil {
			return "", err
		}
		if mask != nil {
			mask(t)
		}
		token = t
		return t, nil
	}
}
