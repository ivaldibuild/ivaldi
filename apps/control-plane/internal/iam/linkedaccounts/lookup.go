package linkedaccounts

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
)

// gitHubDotCom is the host platform sign-in with GitHub always uses.
const gitHubDotCom = "github.com"

// Repositories are what finding an account's User reads.
type Repositories struct {
	LinkedAccounts     iam.LinkedAccountRepository
	AccountIdentities  iam.AccountIdentityRepository
	ExternalIdentities iam.ExternalIdentityRepository
	IdentityProviders  iam.IdentityProviderRepository
	Users              iam.UserRepository
}

func (r Repositories) check() error {
	for _, d := range []struct {
		name string
		ok   bool
	}{
		{"LinkedAccounts", r.LinkedAccounts != nil},
		{"AccountIdentities", r.AccountIdentities != nil},
		{"ExternalIdentities", r.ExternalIdentities != nil},
		{"IdentityProviders", r.IdentityProviders != nil},
		{"Users", r.Users != nil},
	} {
		if !d.ok {
			return fmt.Errorf("%s repository is required", d.name)
		}
	}
	return nil
}

// account names one account at a provider. Its host is normalized.
type account struct {
	organizationID string
	provider       iam.LinkedAccountProvider
	host           string
	externalUserID string
}

// holders returns the principal IDs of the Users the account belongs to,
// active or not, the one who linked it first. There is almost always at most
// one: connecting refuses an account someone else signs in with.
func (r Repositories) holders(ctx context.Context, a account) ([]string, error) {
	var out []string
	add := func(principalID string) {
		if !slices.Contains(out, principalID) {
			out = append(out, principalID)
		}
	}

	linked, err := r.LinkedAccounts.GetByExternalUser(ctx, a.organizationID, a.provider, a.host, a.externalUserID)
	if err == nil {
		add(linked.PrincipalID())
	} else if !errors.Is(err, iam.ErrNotFound) {
		return nil, fmt.Errorf("read linked account: %w", err)
	}
	if a.provider != iam.LinkedAccountGitHub {
		return out, nil
	}

	if a.host == gitHubDotCom {
		user, err := r.platformUser(ctx, a)
		if err == nil {
			add(user.ID())
		} else if !errors.Is(err, iam.ErrNotFound) {
			return nil, err
		}
	}

	providers, err := r.IdentityProviders.List(ctx, a.organizationID)
	if err != nil {
		return nil, fmt.Errorf("list identity providers: %w", err)
	}
	for _, p := range providers {
		if p.Protocol() != iam.ProtocolGitHub || gitHubHost(p) != a.host {
			continue
		}
		identity, err := r.ExternalIdentities.GetBySubject(ctx, a.organizationID, p.ID(), a.externalUserID)
		if err == nil {
			add(identity.PrincipalID())
		} else if !errors.Is(err, iam.ErrNotFound) {
			return nil, fmt.Errorf("read external identity: %w", err)
		}
	}
	return out, nil
}

// platformUser finds who signs in to the managed cloud with the GitHub
// account, as a User of the Organization.
func (r Repositories) platformUser(ctx context.Context, a account) (*iam.User, error) {
	identity, err := r.AccountIdentities.GetBySubject(ctx, iam.PlatformGitHub, a.externalUserID)
	if err != nil {
		return nil, fmt.Errorf("read account identity: %w", err)
	}
	user, err := r.Users.GetByAccount(ctx, a.organizationID, identity.AccountID())
	if err != nil {
		return nil, fmt.Errorf("read the account's user: %w", err)
	}
	return user, nil
}

// gitHubHost is the host a GitHub identity provider signs people in at.
func gitHubHost(p *iam.IdentityProvider) string {
	if base := p.Config().BaseURL; base != "" {
		return iam.ProviderHost(base)
	}
	return gitHubDotCom
}

type lookup struct {
	repos    Repositories
	contacts iam.ContactReader
}

// NewLookup returns the LinkedAccountLookup. contacts says which Users are
// active.
func NewLookup(repos Repositories, contacts iam.ContactReader) (iam.LinkedAccountLookup, error) {
	if err := repos.check(); err != nil {
		return nil, fmt.Errorf("linked account lookup: %w", err)
	}
	if contacts == nil {
		return nil, errors.New("linked account lookup: a ContactReader is required")
	}
	return &lookup{repos: repos, contacts: contacts}, nil
}

func (l *lookup) UserByAccount(ctx context.Context, organizationID string, provider iam.LinkedAccountProvider, host, externalUserID string) (string, error) {
	holders, err := l.repos.holders(ctx, account{
		organizationID: organizationID,
		provider:       provider,
		host:           iam.ProviderHost(host),
		externalUserID: externalUserID,
	})
	if err != nil {
		return "", err
	}
	active, err := l.contacts.ActiveUsers(ctx, organizationID, holders)
	if err != nil {
		return "", fmt.Errorf("read active users: %w", err)
	}
	for _, holder := range holders {
		if slices.ContainsFunc(active, func(c iam.Contact) bool { return c.PrincipalID == holder }) {
			return holder, nil
		}
	}
	return "", fmt.Errorf("%w: no active user holds the account", iam.ErrNotFound)
}
