package delivery

// ServingCluster is an active Cluster with active Targets in a Workspace,
// and the Workspace's active Environments those Targets are in: the
// Environments whose Deployments its runtime agent applies.
type ServingCluster struct {
	Cluster        *Cluster
	EnvironmentIDs []string
}
