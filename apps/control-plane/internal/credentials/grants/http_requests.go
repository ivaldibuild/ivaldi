package grants

type GrantRequest struct {
	DeploymentID string `path:"deployment_id" doc:"The applying Deployment whose secrets the runtime agent is about to read"`
}
