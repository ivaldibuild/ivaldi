package vcs

import "context"

// Installation is a provider account that the person who completed an
// install flow can access, as the provider reports it.
type Installation struct {
	Provider ProviderKind
	// HostURL is the provider's web address, such as https://github.com.
	HostURL string
	// InstallationID identifies the account, such as a GitHub App
	// installation ID.
	InstallationID string
	// AccountName is the account's name, such as the GitHub organization
	// login.
	AccountName string
	// Access is what the person is to the account. Being able to reach some
	// of its repositories is enough for the provider to list it, so only
	// AccessOwner may connect it.
	Access Access
}

// Access is what a person is to a provider account.
type Access string

const (
	// AccessOwner means the account is theirs, or they own the organization.
	AccessOwner Access = "owner"
	// AccessMember means they can reach some of the account's repositories
	// but do not own it.
	AccessMember Access = "member"
	// AccessUnverified means the provider did not let Ivaldi check, such as
	// when the app may not read the organization's members.
	AccessUnverified Access = "unverified"
)

// Installer connects a provider account through an install flow that a
// person completes at the provider. The provider, not the caller, vouches
// that the person can access the account, so an Organization cannot claim
// an account by naming its ID.
type Installer interface {
	// InstallURL returns where to send a person to install Ivaldi's app.
	// The provider sends state back with the result.
	InstallURL(state string) string
	// AuthorizeURL returns where to send a person to say who they are at the
	// provider without installing anything, for an account where the app is
	// already installed. The provider sends back state and an authorization
	// code for Installations, but no installation ID.
	AuthorizeURL(state string) string
	// Installations exchanges the authorization code the provider sent back,
	// and returns the app's installations that the person who authorized can
	// access. It returns ErrUnauthorized when the provider refuses the code.
	Installations(ctx context.Context, code string) ([]Installation, error)
	// VerifyInstallation exchanges the authorization code the provider sent
	// back, and returns the installation when the person who authorized can
	// access it. It returns ErrUnauthorized when the provider refuses the
	// code or the person cannot access the installation.
	VerifyInstallation(ctx context.Context, code, installationID string) (Installation, error)
}

// Account is a person's own account at a provider.
type Account struct {
	Provider ProviderKind
	HostURL  string
	// ExternalID is the provider's stable ID for the account, which survives
	// renaming it.
	ExternalID string
	// Username is for display only: it can change, and a freed one can be
	// taken by someone else.
	Username string
}

// AccountVerifier finds out which provider account a person holds, by having
// them authorize Ivaldi's app there. It needs no installation of the app.
type AccountVerifier interface {
	// VerifyAccountURL returns where to send the person. The provider sends
	// state back with an authorization code.
	VerifyAccountURL(state string) string
	// VerifyAccount exchanges the authorization code and returns the account
	// that authorized. It returns ErrUnauthorized when the provider refuses
	// the code.
	VerifyAccount(ctx context.Context, code string) (Account, error)
}
