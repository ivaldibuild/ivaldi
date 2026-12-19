package deploy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// A chart that reads its image from its own values, as most published
// charts do, gets the Release's image through variables that bind it.
func TestFromAPI_VariablesBindTheImagesTheReleaseRuns(t *testing.T) {
	version := "1.4.0"
	var a apiclient.DeploymentAssignment
	a.Apply.Images = map[string]apiclient.AssignmentImage{
		"api": {Repository: "ghcr.io/acme/api", Digest: "sha256:abc", Image: "ghcr.io/acme/api@sha256:abc", Version: &version},
	}
	repository, digest, tag := "image.repository", "image.digest", "image.tag"
	a.Apply.Variables = []apiclient.AssignmentVariable{
		{Name: "Image.Repository", Kind: "text", ValuesPath: &repository, Value: "#{Ivaldi.Artifacts.api.Repository}"},
		{Name: "Image.Digest", Kind: "text", ValuesPath: &digest, Value: "#{Ivaldi.Artifacts.api.Digest}"},
		{Name: "Image.Tag", Kind: "text", ValuesPath: &tag, Value: "#{Ivaldi.Artifacts.api.Version}"},
	}

	got, err := FromAPI(a, "prod-eu").Values(t.Context(), nil)

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"repository": "ghcr.io/acme/api", "digest": "sha256:abc", "tag": "1.4.0"}, got.Values["image"])
}
