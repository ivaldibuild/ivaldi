package deploy

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/apiclient"
)

func TestFromAPI_PullsTheChartFromWhereItIsPublished(t *testing.T) {
	var a apiclient.DeploymentAssignment
	a.Apply.Definition = apiclient.AssignmentArtifact{
		ArtifactName: "chart", PublishedAs: "ghcr.io/acme/charts/payments", Digest: "sha256:chart",
	}

	got := FromAPI(a, "prod-eu")

	assert.Equal(t, "ghcr.io/acme/charts/payments@sha256:chart", got.Definition.Ref())
	assert.Nil(t, got.Definition.HTTP, "a chart in an OCI registry")
}

func TestFromAPI_FetchesFromTheChartRepositoryTheControlPlaneNames(t *testing.T) {
	var a apiclient.DeploymentAssignment
	a.Apply.Definition = apiclient.AssignmentArtifact{
		ArtifactName: "chart", PublishedAs: "charts.example.com/acme/payments", Digest: "sha256:chart",
		ChartRepository: &apiclient.AssignmentChartRepository{
			Kind: apiclient.AssignmentChartRepositoryKindHelmHttp, Url: "https://charts.example.com/acme", Chart: "payments", Version: "1.2.3",
		},
	}

	got := FromAPI(a, "prod-eu")

	assert.Equal(t, "sha256:chart", got.Definition.Digest)
	assert.Equal(t, &HTTPChart{Kind: ChartSourceHelmHTTP, URL: "https://charts.example.com/acme", Chart: "payments", Version: "1.2.3"}, got.Definition.HTTP)
}
