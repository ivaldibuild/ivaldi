package delivery

import (
	"fmt"
	"regexp"
	"strings"
)

// chartNamePattern is what a chart's name in a chart repository may be: it
// is the last segment of the artifact's name and a key in the repository's
// index, so no slashes, spaces, or leading dots.
var chartNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,249}$`)

// AssignmentChartRepository tells the runtime agent where to fetch a chart
// kept in a classic Helm chart repository rather than an OCI registry. It
// finds the archive through <url>/index.yaml by chart and exact version, and
// refuses it unless its SHA-256 is the Build's digest.
type AssignmentChartRepository struct {
	Kind RegistryKind `json:"kind" enum:"helm_http" doc:"The repository's protocol"`
	// URL is the repository's base address, from its Registry.
	URL     string `json:"url" doc:"The repository's base address; its index is at <url>/index.yaml"`
	Chart   string `json:"chart" doc:"The chart's name in the repository's index"`
	Version string `json:"version" doc:"The chart version to fetch"`
}

// CheckArtifactRegistry checks that an artifact may be looked up in a
// Registry. Any artifact may use an OCI Registry. Only a Helm chart may use
// a chart repository, and its name must be the repository's address without
// its scheme, then the chart's name, such as charts.example.com/acme/api for
// the chart api in https://charts.example.com/acme: the name alone could not
// tell a chart repository from an OCI registry, and this keeps it readable
// wherever Builds are listed.
func CheckArtifactRegistry(a *Artifact, r *Registry) error {
	if r.Kind() != RegistryHelmHTTP {
		return nil
	}
	if a.ArtifactKind() != ArtifactHelmChart {
		return NewErrInvalidInput(fmt.Sprintf("only a helm_chart artifact can be in Helm chart repository %s, not a %s", r.Slug(), a.ArtifactKind()))
	}
	prefix := strings.TrimPrefix(strings.TrimPrefix(r.URL(), "https://"), "http://") + "/"
	chart, ok := strings.CutPrefix(a.ArtifactName(), prefix)
	if !ok || !chartNamePattern.MatchString(chart) {
		return NewErrInvalidInput(fmt.Sprintf("a chart in Helm chart repository %s is named %s<chart>, such as %sapi, not %q", r.Slug(), prefix, prefix, a.ArtifactName()))
	}
	return nil
}

// ChartRepositoryFor says where the runtime agent fetches a chart Build: nil
// when the artifact is in an OCI registry or names none. The repository's
// address comes from the Registry as it is now, so a repository that moved
// keeps serving older Releases once its Registry's URL is changed; the
// Build's digest still pins the archive. The chart is the last segment of
// the artifact's name.
func ChartRepositoryFor(a *Artifact, r *Registry, b *Build) (*AssignmentChartRepository, error) {
	if r == nil || r.Kind() != RegistryHelmHTTP {
		return nil, nil
	}
	if a.ArtifactKind() != ArtifactHelmChart {
		return nil, NewErrInvalidInput(fmt.Sprintf("artifact %s is a %s, which a Helm chart repository cannot hold", a.Name(), a.ArtifactKind()))
	}
	chart := a.ArtifactName()[strings.LastIndex(a.ArtifactName(), "/")+1:]
	if !chartNamePattern.MatchString(chart) {
		return nil, NewErrInvalidInput(fmt.Sprintf("artifact %s's name %q does not end in a chart name", a.Name(), a.ArtifactName()))
	}
	if err := CheckChartBuild(b); err != nil {
		return nil, err
	}
	return &AssignmentChartRepository{Kind: RegistryHelmHTTP, URL: r.URL(), Chart: chart, Version: *b.Version()}, nil
}

// CheckChartBuild checks a Build of a chart kept in a chart repository: the
// runtime agent finds it by version, so it needs one, and checks it by the
// SHA-256 of its archive, which is the only digest such a repository gives.
func CheckChartBuild(b *Build) error {
	if !strings.HasPrefix(b.Digest(), "sha256:") {
		return NewErrInvalidInput(fmt.Sprintf("a chart in a Helm chart repository is pinned by the sha256 digest of its archive, not %s", b.Digest()))
	}
	if b.Version() == nil {
		return NewErrInvalidInput(fmt.Sprintf("build %s@%s has no version: a chart in a Helm chart repository is fetched by its version, so report the chart's version with the build", b.ArtifactName(), b.Digest()))
	}
	return nil
}
