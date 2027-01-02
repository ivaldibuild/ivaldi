package vcs

import "time"

// WebhookAction is a normalized action a provider reported through a webhook.
type WebhookAction string

const (
	WebhookRepositoryChanged       WebhookAction = "repository_changed"
	WebhookRepositoryArchived      WebhookAction = "repository_archived"
	WebhookRepositoryUnarchived    WebhookAction = "repository_unarchived"
	WebhookInstallationSuspended   WebhookAction = "installation_suspended"
	WebhookInstallationUnsuspended WebhookAction = "installation_unsuspended"
	WebhookInstallationDeleted     WebhookAction = "installation_deleted"
	WebhookPullRequestChanged      WebhookAction = "pull_request_changed"
	WebhookCommentAdded            WebhookAction = "comment_added"
)

// Event names the gateway publishes a normalized webhook under.
const (
	EventProviderRepositoryChanged   = "versioncontrol.v1.provider.repository_changed"
	EventProviderInstallationChanged = "versioncontrol.v1.provider.installation_changed"
	EventProviderPullRequestChanged  = "versioncontrol.v1.provider.pull_request_changed"
	EventProviderCommentAdded        = "versioncontrol.v1.provider.comment_added"
)

// WebhookEvent is the normalized payload the gateway publishes and the
// control plane consumes. Its JSON form is the contract in
// schemas/version-control-webhook.v1.json.
type WebhookEvent struct {
	DeliveryID     string             `json:"delivery_id"`
	RouteKey       string             `json:"route_key"`
	Provider       ProviderKind       `json:"provider"`
	HostURL        string             `json:"host_url"`
	Action         WebhookAction      `json:"action"`
	InstallationID string             `json:"installation_id,omitempty"`
	Repository     *WebhookRepository `json:"repository,omitempty"`
	// PullRequest is the one that was merged, closed, or reopened, or that has
	// a new comment.
	PullRequest *WebhookPullRequest `json:"pull_request,omitempty"`
	// Comment is the one that was added.
	Comment *Comment `json:"comment,omitempty"`
	// OccurredAt is the provider's timestamp for the change, which orders a
	// repository's or installation's events. It is zero when the provider
	// gave none; such an event applies without being ordered.
	OccurredAt time.Time `json:"occurred_at"`
}

// WebhookRepository is the repository a webhook event reports.
type WebhookRepository struct {
	ExternalID    string `json:"external_id"`
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Visibility    string `json:"visibility"`
	CloneURL      string `json:"clone_url"`
	WebURL        string `json:"web_url"`
	Archived      bool   `json:"archived"`
}

// WebhookPullRequest names a pull request in the event's repository. It says
// nothing of its state: events can arrive late or out of order, so whoever
// needs the state asks the provider.
type WebhookPullRequest struct {
	Number int `json:"number"`
}

// ProviderCommentAdded is the payload of a normalized comment event. Its JSON
// shape is WebhookEvent's.
type ProviderCommentAdded struct {
	WebhookEvent
}

func (ProviderCommentAdded) EventName() string {
	return EventProviderCommentAdded
}

// ProviderRepositoryChanged is the payload of a normalized repository event.
// Its JSON shape is WebhookEvent's.
type ProviderRepositoryChanged struct {
	WebhookEvent
}

func (ProviderRepositoryChanged) EventName() string {
	return EventProviderRepositoryChanged
}

// ProviderInstallationChanged is the payload of a normalized installation
// event. Its JSON shape is WebhookEvent's.
type ProviderInstallationChanged struct {
	WebhookEvent
}

func (ProviderInstallationChanged) EventName() string {
	return EventProviderInstallationChanged
}

// ProviderPullRequestChanged is the payload of a normalized pull request
// event. Its JSON shape is WebhookEvent's.
type ProviderPullRequestChanged struct {
	WebhookEvent
}

func (ProviderPullRequestChanged) EventName() string {
	return EventProviderPullRequestChanged
}

// WebhookRoute is where a platform-wide webhook route key resolves.
type WebhookRoute struct {
	OrganizationID string       `json:"organization_id"`
	ConnectionID   string       `json:"connection_id"`
	Provider       ProviderKind `json:"provider"`
	HostURL        string       `json:"host_url"`
}
