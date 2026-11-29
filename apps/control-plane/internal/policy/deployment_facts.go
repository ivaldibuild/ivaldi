package policy

// DeploymentFacts describe one Deployment being requested: the proposal of
// its deployment.create request on the Environment. Delivery states them
// from records it already loaded to authorize the request, and approval
// rules match on them alone, since policy cannot read delivery's records
// (docs/design/approval-rules.md). WorkspaceID is the Environment's
// Workspace, whose rules apply.
type DeploymentFacts struct {
	WorkspaceID     string          `json:"workspace_id"`
	ProjectID       string          `json:"project_id"`
	ApplicationID   string          `json:"application_id"`
	ReleaseID       string          `json:"release_id"`
	TargetID        string          `json:"target_id"`
	EnvironmentID   string          `json:"environment_id"`
	EnvironmentTier EnvironmentTier `json:"environment_tier"`
	// Rollback says the Deployment rolls the Target back to the Release the
	// current one replaced when it was rolled out, replaying the Deployment
	// Ivaldi ran then with its variables and secret versions. Moving forward
	// again to a Release the Target backed out of is not one. A rule that
	// exempts rollbacks lets such a Deployment start without approval.
	Rollback bool `json:"rollback"`
}
