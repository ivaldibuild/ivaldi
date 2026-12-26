package versioncontrol

import (
	"context"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// ConnectionRepository persists Connections. Every method but the
// webhook-route lookups is scoped to an Organization. It returns ErrNotFound
// when no row matches.
type ConnectionRepository interface {
	CreateConnection(ctx context.Context, c *Connection) error
	GetConnection(ctx context.Context, organizationID, connectionID string) (*Connection, error)
	// GetConnectionForUpdate locks the Connection until the transaction ends.
	GetConnectionForUpdate(ctx context.Context, organizationID, connectionID string) (*Connection, error)
	// GetConnectionByWebhookRouteKey returns the Connection with the
	// platform-wide webhook route key. Archived Connections are not
	// returned.
	GetConnectionByWebhookRouteKey(ctx context.Context, routeKey string) (*Connection, error)
	// GetConnectionByWebhookRouteKeyForUpdate is
	// GetConnectionByWebhookRouteKey with the Connection locked until the
	// transaction ends.
	GetConnectionByWebhookRouteKeyForUpdate(ctx context.Context, routeKey string) (*Connection, error)
	ListConnections(ctx context.Context, organizationID string, includeArchived bool) ([]*Connection, error)
	UpdateConnection(ctx context.Context, c *Connection) error
}

// WebhookDeliveryRepository records handled webhook deliveries for
// deduplication.
type WebhookDeliveryRepository interface {
	// RecordWebhookDelivery inserts the delivery and reports whether it
	// was new. A duplicate is not an error. Call it inside the transaction
	// that handles the delivery: recorded on its own, a delivery whose
	// handling then fails would be treated as handled, and the provider's
	// redelivery would be dropped as a duplicate.
	RecordWebhookDelivery(ctx context.Context, d WebhookDelivery) (bool, error)
}

// ListSourcesQuery lists the Sources under a Project or a Workspace. It
// sorts by "created_at" (the default) or "full_name", with the ID breaking
// ties.
type ListSourcesQuery struct {
	OrganizationID  string
	ProjectID       string
	WorkspaceID     string
	IncludeArchived bool
	Page            pagination.Query
}

// SourceRepository persists Sources. Every method is scoped to an
// Organization. It returns ErrNotFound when no row matches, and
// ErrAlreadyExists for a repository another active Source connects.
type SourceRepository interface {
	CreateSource(ctx context.Context, s *Source) error
	GetSource(ctx context.Context, organizationID, sourceID string) (*Source, error)
	// GetSourceForUpdate locks the Source until the transaction ends.
	GetSourceForUpdate(ctx context.Context, organizationID, sourceID string) (*Source, error)
	// GetSourceByRepositoryKey returns the active Source with the key.
	GetSourceByRepositoryKey(ctx context.Context, organizationID, repositoryKey string) (*Source, error)
	// GetSourceByRepositoryKeyForUpdate is GetSourceByRepositoryKey with the
	// Source locked until the transaction ends.
	GetSourceByRepositoryKeyForUpdate(ctx context.Context, organizationID, repositoryKey string) (*Source, error)
	ListSources(ctx context.Context, query ListSourcesQuery) (*pagination.Result[*Source], error)
	UpdateSource(ctx context.Context, s *Source) error
	ConnectedRepositories
}

// ConnectedRepositories reports which repositories active Sources already
// connect, by repository key.
type ConnectedRepositories interface {
	// ConnectedRepositoryKeys returns those of keys that an active Source in
	// the Organization connects.
	ConnectedRepositoryKeys(ctx context.Context, organizationID string, keys []string) ([]string, error)
}

// AvailableRepository is a repository a Connection's account lets Ivaldi
// read, and whether an active Source in the Organization connects it.
type AvailableRepository struct {
	Repository vcs.Repository
	Connected  bool
}

// Workspaces reads the Project a Source sits under. workspace.Lookups
// provides it.
type Workspaces interface {
	LookupProject(ctx context.Context, organizationID, projectID string) (*workspace.Project, error)
}

// CreateConnectionInput describes a new Connection.
type CreateConnectionInput struct {
	OrganizationID      string
	Provider            vcs.ProviderKind
	HostURL             string
	AuthKind            AuthKind
	ExternalAccountID   string
	ExternalAccountName *string
	LookupFrom          vcs.LookupFrom
	LookupPool          *string
}

// StateSealer seals the state an install flow carries through the provider,
// so it comes back unchanged and only until it expires. IAM's session codec
// implements it.
type StateSealer interface {
	// Encode seals v, readable as name until ttl passes.
	Encode(name string, v any, ttl time.Duration) (string, error)
	// Decode opens a value Encode sealed under name into v.
	Decode(name, value string, v any) error
}

// InstallationStart is where to send a person to connect a provider account.
type InstallationStart struct {
	// URL is where to install Ivaldi's app on the account.
	URL string
	// AuthorizeURL is where to go instead when the app is already installed
	// there: the provider returns the person without an installation ID, and
	// ListInstallations gives the ones they can choose from.
	AuthorizeURL string
	ExpiresAt    time.Time
}

// CompleteInstallationInput is what the provider sent back to the frontend
// after an install: the state from StartInstallation, an authorization
// code, and the installation ID.
type CompleteInstallationInput struct {
	OrganizationID string
	Provider       vcs.ProviderKind
	State          string
	Code           string
	InstallationID string
}

// ListInstallationsInput is what the provider sent back to the frontend
// after the person authorized at InstallationStart.AuthorizeURL.
type ListInstallationsInput struct {
	OrganizationID string
	Provider       vcs.ProviderKind
	State          string
	Code           string
}

// InstallationChoices are the app's installations a person can access, and
// the sealed proof of it that ConnectInstallation takes. The authorization
// code works only once, so the proof is what lets them choose afterwards.
type InstallationChoices struct {
	Installations []InstallationChoice
	Proof         string
	ExpiresAt     time.Time
}

// InstallationChoice is one installation a person can access.
type InstallationChoice struct {
	Installation vcs.Installation
	// Connected says an Organization, this one or another, already has an
	// active Connection to it.
	Connected bool
}

// ConnectInstallationInput chooses one of the InstallationChoices.
type ConnectInstallationInput struct {
	OrganizationID string
	Provider       vcs.ProviderKind
	Proof          string
	InstallationID string
}

// CreateSourceInput describes a new Source.
type CreateSourceInput struct {
	OrganizationID       string
	ProjectID            string
	ConnectionID         string
	ExternalRepositoryID string
}

// ConnectionService manages an Organization's provider Connections.
type ConnectionService interface {
	// CreateConnection records a Connection that does not use an app
	// installation. App installations are connected only through
	// StartInstallation and CompleteInstallation, where the provider
	// confirms the person can access the installation.
	CreateConnection(ctx context.Context, actor identity.Actor, in CreateConnectionInput) (*Connection, error)
	GetConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*Connection, error)
	ListConnections(ctx context.Context, actor identity.Actor, organizationID string, includeArchived bool) ([]*Connection, error)
	ArchiveConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*Connection, error)
	// SuspendConnection marks a Connection unusable, such as when its
	// provider suspends the installation.
	SuspendConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*Connection, error)
	// RevokeConnection marks a Connection unusable for good; it can then
	// only be archived.
	RevokeConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*Connection, error)
	// ReactivateConnection makes a suspended Connection usable again.
	ReactivateConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*Connection, error)
	// ListRepositories lists the repositories the Connection's account lets
	// Ivaldi read, by full name, as the provider reports them now. They are
	// what a Source can connect.
	ListRepositories(ctx context.Context, actor identity.Actor, organizationID, connectionID string) ([]AvailableRepository, error)
	// StartInstallation returns where to send the actor to install Ivaldi's
	// app, or to authorize it where it is already installed, with state
	// bound to the actor and the Organization.
	StartInstallation(ctx context.Context, actor identity.Actor, organizationID string, provider vcs.ProviderKind) (*InstallationStart, error)
	// CompleteInstallation creates the Connection once the provider
	// confirms the actor can access the installation.
	CompleteInstallation(ctx context.Context, actor identity.Actor, in CompleteInstallationInput) (*Connection, error)
	// ListInstallations returns the app's installations that the provider
	// confirms the actor can access.
	ListInstallations(ctx context.Context, actor identity.Actor, in ListInstallationsInput) (*InstallationChoices, error)
	// ConnectInstallation creates the Connection for one of the
	// installations ListInstallations returned to the actor.
	ConnectInstallation(ctx context.Context, actor identity.Actor, in ConnectInstallationInput) (*Connection, error)
}

// SourceService manages the Sources under a Project.
type SourceService interface {
	CreateSource(ctx context.Context, actor identity.Actor, in CreateSourceInput) (*Source, error)
	GetSource(ctx context.Context, actor identity.Actor, organizationID, sourceID string) (*Source, error)
	ListSources(ctx context.Context, actor identity.Actor, query ListSourcesQuery) (*pagination.Result[*Source], error)
	ArchiveSource(ctx context.Context, actor identity.Actor, organizationID, sourceID string) (*Source, error)
	RestoreSource(ctx context.Context, actor identity.Actor, organizationID, sourceID string) (*Source, error)
	// RefreshSource updates a Source from the provider's current view of
	// the repository.
	RefreshSource(ctx context.Context, actor identity.Actor, organizationID, sourceID string) (*Source, error)
}
