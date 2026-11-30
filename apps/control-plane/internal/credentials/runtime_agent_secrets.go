package credentials

import "time"

// RuntimeAgentSecrets says what the runtime agent of a Cluster serving a
// Workspace last reported it can open Secret Stores with, so a store it
// cannot open is caught before a Deployment is refused for it. It is what
// the deploy plan's secret_stores_allowed check reads.
type RuntimeAgentSecrets struct {
	ClusterID   string `json:"cluster_id"`
	DisplayName string `json:"display_name"`
	// EnvironmentIDs are the Workspace's Environments the Cluster has
	// Targets in.
	EnvironmentIDs []string `json:"environment_ids" doc:"The Workspace's Environments the Cluster has active Targets in"`
	// LastReportedAt is nil until the runtime agent has reported, and until
	// then it can open no store.
	LastReportedAt *time.Time `json:"last_reported_at" doc:"When the runtime agent last reported; null until it has, and until then it opens no store"`
	Kinds          []string   `json:"secret_store_kinds" doc:"The kinds of store the runtime agent can read"`
	Modes          []string   `json:"secret_store_modes" doc:"The access modes the runtime agent can open stores in; when empty, runtime_agent mode only"`
	Credentials    []string   `json:"secret_store_credentials" doc:"The names of the credentials configured on the runtime agent"`
}
