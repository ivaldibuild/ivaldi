package registries

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
)

// ServingClusters lists the Clusters serving a Workspace's Environments,
// whose runtime agents fetch the charts kept in its Registries.
type ServingClusters interface {
	ListServingClusters(ctx context.Context, organizationID, workspaceID string) ([]delivery.ServingCluster, error)
}
