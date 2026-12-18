package delivery

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func domChartRepository(t *testing.T) *Registry {
	t.Helper()
	props := domRegistryProps()
	props.Kind, props.URL = RegistryHelmHTTP, "https://charts.example.com/acme/"
	r, err := NewRegistry(props, nil)
	require.NoError(t, err)
	return r
}

func domChart(t *testing.T, kind ArtifactKind, name string) *Artifact {
	t.Helper()
	props := domArtifactProps()
	props.Name, props.ArtifactKind, props.ArtifactName = "chart", kind, name
	a, err := NewArtifact(props, nil)
	require.NoError(t, err)
	return a
}

func TestRegistryKinds(t *testing.T) {
	r := domChartRepository(t)
	assert.Equal(t, RegistryHelmHTTP, r.Kind())
	assert.Equal(t, "https://charts.example.com/acme", r.URL(), "a chart repository's trailing slash is dropped")
	require.NoError(t, r.Update(UpdateRegistryProps{URL: new("https://charts.example.net/")}))
	assert.Equal(t, "https://charts.example.net", r.URL())

	props := domRegistryProps()
	props.Kind = "npm"
	_, err := NewRegistry(props, nil)
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestCheckArtifactRegistry(t *testing.T) {
	repository := domChartRepository(t)
	oci, err := NewRegistry(domRegistryProps(), nil)
	require.NoError(t, err)

	tests := []struct {
		name     string
		kind     ArtifactKind
		artifact string
		registry *Registry
		wantErr  string
	}{
		{"a chart named for its repository", ArtifactHelmChart, "charts.example.com/acme/api", repository, ""},
		{"anything in an OCI registry", ArtifactContainerImage, "ghcr.io/acme/api", oci, ""},
		{"an image in a chart repository", ArtifactContainerImage, "charts.example.com/acme/api", repository, "only a helm_chart artifact"},
		{"a chart named for another repository", ArtifactHelmChart, "charts.example.com/other/api", repository, "is named charts.example.com/acme/<chart>"},
		{"a chart in a path below the repository", ArtifactHelmChart, "charts.example.com/acme/team/api", repository, "is named"},
		{"the repository without a chart", ArtifactHelmChart, "charts.example.com/acme/", repository, "is named"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckArtifactRegistry(domChart(t, tt.kind, tt.artifact), tt.registry)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrInvalid)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestChartRepositoryFor(t *testing.T) {
	repository := domChartRepository(t)
	chart := domChart(t, ArtifactHelmChart, "charts.example.com/acme/api")
	build := func(digest string, version *string) *Build {
		props := domBuildProps()
		props.ArtifactKind, props.ArtifactName, props.Digest = ArtifactHelmChart, chart.ArtifactName(), digest
		props.Details = BuildDetails{Version: version}
		b, err := NewBuild(props, nil)
		require.NoError(t, err)
		return b
	}

	got, err := ChartRepositoryFor(chart, repository, build(domDigest, new("1.2.3")))
	require.NoError(t, err)
	assert.Equal(t, &AssignmentChartRepository{Kind: RegistryHelmHTTP, URL: "https://charts.example.com/acme", Chart: "api", Version: "1.2.3"}, got)

	t.Run("a repository that moved serves older Builds from its new address", func(t *testing.T) {
		moved := domChartRepository(t)
		require.NoError(t, moved.Update(UpdateRegistryProps{URL: new("https://charts.example.net")}))
		got, err := ChartRepositoryFor(chart, moved, build(domDigest, new("1.2.3")))
		require.NoError(t, err)
		assert.Equal(t, "https://charts.example.net", got.URL)
		assert.Equal(t, "api", got.Chart)
	})
	t.Run("nothing for an OCI registry or none", func(t *testing.T) {
		oci, err := NewRegistry(domRegistryProps(), nil)
		require.NoError(t, err)
		got, err := ChartRepositoryFor(chart, oci, build(domDigest, nil))
		require.NoError(t, err)
		assert.Nil(t, got)
		got, err = ChartRepositoryFor(chart, nil, build(domDigest, nil))
		require.NoError(t, err)
		assert.Nil(t, got)
	})
	t.Run("a Build without a version", func(t *testing.T) {
		_, err := ChartRepositoryFor(chart, repository, build(domDigest, nil))
		require.ErrorIs(t, err, ErrInvalid)
		assert.Contains(t, err.Error(), "has no version")
	})
	t.Run("a Build pinned by another digest", func(t *testing.T) {
		_, err := ChartRepositoryFor(chart, repository, build("sha512:"+strings.Repeat("a", 128), new("1.2.3")))
		require.ErrorIs(t, err, ErrInvalid)
		assert.Contains(t, err.Error(), "sha256")
	})
}

func TestClusterChartSources(t *testing.T) {
	props := domClusterProps()
	props.RuntimeAgentPrincipalID = new(domClusterAgent)
	c, err := NewCluster(props, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"oci"}, c.ChartSources(), "a runtime agent that reports none fetches from OCI only")
	require.NoError(t, c.RecordHeartbeat(domClusterAgent, map[string]any{"chart_sources": []any{"oci", "helm_http"}}))
	assert.Equal(t, []string{"oci", "helm_http"}, c.ChartSources())
}
