package connections

import (
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
)

type ConnectionResponse struct {
	Body api.Response[versioncontrol.ConnectionSnapshot]
}

type ConnectionListResponse struct {
	Body api.Response[[]versioncontrol.ConnectionSnapshot]
}

func connectionResponse(c *versioncontrol.Connection) *ConnectionResponse {
	return &ConnectionResponse{Body: api.SuccessResponse(nil, c.Snapshot())}
}

func snapshots(connections []*versioncontrol.Connection) []versioncontrol.ConnectionSnapshot {
	out := make([]versioncontrol.ConnectionSnapshot, 0, len(connections))
	for _, c := range connections {
		out = append(out, c.Snapshot())
	}
	return out
}

// InstallationStartSnapshot tells the frontend where to send the person to
// connect a provider account.
type InstallationStartSnapshot struct {
	URL          string    `json:"url" doc:"Where to send the person to install the app"`
	AuthorizeURL string    `json:"authorize_url" doc:"Where to send the person instead when the app is already installed on the account; list-connection-installations takes what the provider sends back"`
	ExpiresAt    time.Time `json:"expires_at" doc:"When the install must be completed by"`
}

type InstallationStartResponse struct {
	Body api.Response[InstallationStartSnapshot]
}

// InstallationSnapshot is an installation of the provider's app that the
// caller can access.
type InstallationSnapshot struct {
	InstallationID string `json:"installation_id"`
	AccountName    string `json:"account_name" doc:"The account's name, such as the GitHub organization login"`
	HostURL        string `json:"host_url"`
	Access         string `json:"access" enum:"owner,member,unverified" doc:"What the caller is to the account; only an owner can connect it. unverified means the provider did not let Ivaldi check"`
	Connected      bool   `json:"connected" doc:"Whether an Organization, this one or another, already has a Connection to it"`
}

// InstallationChoicesSnapshot is what the caller can connect, and the proof
// connect-installation takes.
type InstallationChoicesSnapshot struct {
	Installations []InstallationSnapshot `json:"installations"`
	Proof         string                 `json:"proof" doc:"Proves the caller can access these installations; pass it to connect-installation"`
	ExpiresAt     time.Time              `json:"expires_at" doc:"When the proof stops working"`
}

type InstallationChoicesResponse struct {
	Body api.Response[InstallationChoicesSnapshot]
}

func installationChoicesResponse(choices *versioncontrol.InstallationChoices) *InstallationChoicesResponse {
	installations := make([]InstallationSnapshot, 0, len(choices.Installations))
	for _, choice := range choices.Installations {
		installations = append(installations, InstallationSnapshot{
			InstallationID: choice.Installation.InstallationID,
			AccountName:    choice.Installation.AccountName,
			HostURL:        choice.Installation.HostURL,
			Access:         string(choice.Installation.Access),
			Connected:      choice.Connected,
		})
	}
	return &InstallationChoicesResponse{Body: api.SuccessResponse(nil, InstallationChoicesSnapshot{
		Installations: installations,
		Proof:         choices.Proof,
		ExpiresAt:     choices.ExpiresAt,
	})}
}

// RepositorySnapshot is a repository a Connection's account lets Ivaldi
// read, as the provider reports it. ExternalID is what connecting it as a
// Source takes.
type RepositorySnapshot struct {
	ExternalID    string `json:"external_id" doc:"The provider's stable repository ID"`
	FullName      string `json:"full_name" doc:"The repository's name, such as acme/checkout"`
	DefaultBranch string `json:"default_branch"`
	Visibility    string `json:"visibility" doc:"public, private, or internal"`
	WebURL        string `json:"web_url"`
	Connected     bool   `json:"connected" doc:"Whether an active Source in the Organization already connects it"`
}

type RepositoryListResponse struct {
	Body api.Response[[]RepositorySnapshot]
}

func repositorySnapshots(repositories []versioncontrol.AvailableRepository) []RepositorySnapshot {
	out := make([]RepositorySnapshot, 0, len(repositories))
	for _, a := range repositories {
		r := a.Repository
		out = append(out, RepositorySnapshot{
			ExternalID: r.ExternalID, FullName: r.FullName, DefaultBranch: r.DefaultBranch,
			Visibility: r.Visibility, WebURL: r.WebURL, Connected: a.Connected,
		})
	}
	return out
}
