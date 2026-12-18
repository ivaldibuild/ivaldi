package delivery

import "time"

// RuntimeAgentChartSources says where the runtime agent of a Cluster serving
// a Workspace last reported it can fetch charts from, so a chart repository
// it cannot fetch from is caught before a Deployment is refused for it. It is
// what the deploy plan's chart_source_supported check reads.
type RuntimeAgentChartSources struct {
	ClusterID   string `json:"cluster_id"`
	DisplayName string `json:"display_name"`
	// EnvironmentIDs are the Workspace's Environments the Cluster has
	// Targets in.
	EnvironmentIDs []string `json:"environment_ids" doc:"The Workspace's Environments the Cluster has active Targets in"`
	// LastReportedAt is nil until the runtime agent has reported.
	LastReportedAt *time.Time `json:"last_reported_at" doc:"When the runtime agent last reported; null until it has"`
	// ChartSources are Cluster.ChartSources: oci alone when the runtime
	// agent reported none.
	ChartSources []string `json:"chart_sources" doc:"Where the runtime agent can fetch charts from: oci for OCI registries, helm_http for Helm chart repositories; oci alone when it reported none"`
}
