package iam

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
)

// LinkedAccountProvider is a provider whose accounts people link.
type LinkedAccountProvider string

// LinkedAccountGitHub links GitHub accounts. Their external user ID is the
// numeric user ID.
const LinkedAccountGitHub LinkedAccountProvider = "github"

// LinkedAccount says that a User holds an account at a provider, such as
// GitHub, so Ivaldi recognizes them there. The User proved it by authorizing
// Ivaldi at the provider. It never signs anyone in: unlike ExternalIdentity
// and AccountIdentity, sign-in does not read it.
//
// In an Organization, an account links to one User, and a User links at most
// one account on each provider host. A link does not change: it is
// disconnected and connected again.
type LinkedAccount struct {
	aggregate.Root
	organizationID string
	principalID    string
	provider       LinkedAccountProvider
	host           string
	externalUserID string
	username       string
	createdAt      time.Time
}

// LinkedAccountSnapshot is a LinkedAccount's state, for repositories, audit
// records, and events. Its JSON form is part of the LinkedAccount events'
// contract.
type LinkedAccountSnapshot struct {
	ID             string                `json:"id"`
	OrganizationID string                `json:"organization_id"`
	PrincipalID    string                `json:"principal_id"`
	Provider       LinkedAccountProvider `json:"provider" enum:"github"`
	Host           string                `json:"host"`
	ExternalUserID string                `json:"external_user_id"`
	Username       string                `json:"username"`
	CreatedAt      time.Time             `json:"created_at"`
}

// NewLinkedAccountProps describes a LinkedAccount. A new one leaves CreatedAt
// nil; a repository loading a stored one sets it.
type NewLinkedAccountProps struct {
	OrganizationID string
	// PrincipalID is the User's.
	PrincipalID string
	Provider    LinkedAccountProvider
	// Host is the provider's host or address, such as github.com or
	// https://github.com.
	Host           string
	ExternalUserID string
	// Username is for display only.
	Username  string
	CreatedAt *time.Time
}

// NewLinkedAccount returns a LinkedAccount, with a new ID unless
// linkedAccountID gives a stored one.
func NewLinkedAccount(props NewLinkedAccountProps, linkedAccountID *string) (*LinkedAccount, error) {
	if err := validateID("organization ID", Organization{}.Prefix(), props.OrganizationID); err != nil {
		return nil, err
	}
	root, err := newRoot(LinkedAccount{}.Prefix(), linkedAccountID)
	if err != nil {
		return nil, err
	}
	if err := validateID("principal ID", principalPrefix, props.PrincipalID); err != nil {
		return nil, err
	}
	if props.Provider != LinkedAccountGitHub {
		return nil, NewErrInvalidInput(fmt.Sprintf("linked account provider %q must be github", props.Provider))
	}
	host := ProviderHost(props.Host)
	if err := validateName("host", host, maxNameLength); err != nil {
		return nil, err
	}
	if err := validateName("external user ID", props.ExternalUserID, maxExternalIDLength); err != nil {
		return nil, err
	}
	if err := validateName("username", props.Username, maxNameLength); err != nil {
		return nil, err
	}

	l := &LinkedAccount{
		Root:           root,
		organizationID: props.OrganizationID,
		principalID:    props.PrincipalID,
		provider:       props.Provider,
		host:           host,
		externalUserID: props.ExternalUserID,
		username:       props.Username,
		createdAt:      timeOr(props.CreatedAt, clock.Now()),
	}
	if l.IsNew() {
		l.RecordEvent(LinkedAccountConnected{l.Snapshot()})
	}
	return l, nil
}

// ProviderHost returns the lowercase host of a provider's address, so
// https://github.com and github.com name the same provider. A port is kept.
func ProviderHost(address string) string {
	host := address
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		host = u.Host
	}
	return strings.ToLower(strings.TrimSuffix(host, "/"))
}

func (LinkedAccount) Prefix() string                     { return "lac" }
func (l *LinkedAccount) OrganizationID() string          { return l.organizationID }
func (l *LinkedAccount) PrincipalID() string             { return l.principalID }
func (l *LinkedAccount) Provider() LinkedAccountProvider { return l.provider }
func (l *LinkedAccount) Host() string                    { return l.host }
func (l *LinkedAccount) ExternalUserID() string          { return l.externalUserID }
func (l *LinkedAccount) Username() string                { return l.username }
func (l *LinkedAccount) CreatedAt() time.Time            { return l.createdAt }

// Disconnect records that the account is no longer linked. The repository
// deletes it.
func (l *LinkedAccount) Disconnect() {
	l.RecordEvent(LinkedAccountDisconnected{l.Snapshot()})
}

func (l *LinkedAccount) Snapshot() LinkedAccountSnapshot {
	return LinkedAccountSnapshot{
		ID:             l.ID(),
		OrganizationID: l.organizationID,
		PrincipalID:    l.principalID,
		Provider:       l.provider,
		Host:           l.host,
		ExternalUserID: l.externalUserID,
		Username:       l.username,
		CreatedAt:      l.createdAt,
	}
}
