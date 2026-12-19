// Package deploy defines what a deployer does with an assignment, whatever
// it applies with: Helm today, Argo CD or Flux later, behind one interface.
package deploy

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/values"
	"github.com/ivaldibuild/ivaldi/pkg/binding"
)

// The labels and annotations a deployer puts on what it applies.
const (
	// LabelApplication goes on every workload and its Pod template, so the
	// agent can find an Application's workloads.
	LabelApplication = "ivaldi.build/application"
	// AnnotationDeployment and AnnotationRelease go on every object.
	AnnotationDeployment = "ivaldi.build/deployment"
	AnnotationRelease    = "ivaldi.build/release"
)

// Artifact is an artifact pinned by digest: in an OCI registry, or, when
// HTTP is set, a chart in a classic Helm chart repository.
type Artifact struct {
	Repository string
	Digest     string
	// HTTP locates a chart in a classic Helm chart repository; nil means
	// the artifact is in an OCI registry.
	HTTP *HTTPChart
}

// Chart sources are where a deployer fetches charts from, named as the
// control plane names Registry kinds.
const (
	ChartSourceOCI      = "oci"
	ChartSourceHelmHTTP = "helm_http"
)

// HTTPChart locates a chart in a classic Helm chart repository, one that
// serves an index.yaml, such as ChartMuseum. The chart is found through the
// index by name and version, and its archive must still match the
// Artifact's digest, the SHA-256 of the .tgz.
type HTTPChart struct {
	// Kind is the repository's protocol, ChartSourceHelmHTTP; a deployer
	// refuses one it does not know rather than guess.
	Kind string
	// URL is the repository's base address; the index is <URL>/index.yaml.
	URL     string
	Chart   string
	Version string
}

// Ref is the artifact's reference by digest.
func (a Artifact) Ref() string { return a.Repository + "@" + a.Digest }

// SecretPin is what a Deployment records about one secret it resolved: where
// it was read from, the store's version of it, and a keyed fingerprint of its
// value whose key never leaves the cluster. Never the value.
type SecretPin struct {
	// Name is the secret variable's name.
	Name string `json:"name"`
	// Path is the secret's path with its bindings filled in, as it was read.
	// The Release keeps the template.
	Path string `json:"path,omitempty"`
	// Version is the store's version the agent read; empty for a store that
	// has none.
	Version string `json:"version,omitempty"`
	// Fingerprint identifies the value without revealing it.
	Fingerprint string `json:"fingerprint"`
	// DeliveredAs is how the chart received the secret.
	DeliveredAs string `json:"delivered_as" enum:"secret,value"`
}

// Assignment is one Deployment to apply, in the terms every deployer uses.
type Assignment struct {
	DeploymentID  string
	ApplicationID string
	ReleaseID     string
	Version       string
	TargetID      string
	Namespace     string
	Deployer      string
	// Definition is the chart.
	Definition Artifact
	// Overlays are chart-relative values files, in the order they apply.
	Overlays  []string
	Images    map[string]values.Image
	Variables []values.Variable
	// System are the system variables overlays may bind.
	System map[string]string
	// HelmReleaseName is set when the deployer is helm.
	HelmReleaseName string
	// Reason is rollout, redeploy, or rollback. A rollback is applied like
	// any other assignment: the control plane builds it from the restored
	// Deployment's chart, images, and configuration, and the deployer
	// never uses its own rollback.
	Reason string
	// Restores is the Deployment a rollback replays.
	Restores string
	// SecretRefs are the secrets the Deployment uses, as the control plane
	// names them; the agent resolves them before applying.
	SecretRefs []apiclient.AssignmentSecret
	// Secrets are the resolved secrets, and SecretName the Kubernetes
	// Secret holding those delivered as a Secret.
	Secrets    []values.Secret
	SecretName string
	// SecretPins are what this attempt resolved, for the deployer to keep
	// with the apply. A retry that finds the Deployment already applied
	// reports them, not what it resolved again.
	SecretPins []SecretPin
}

// IsRollback reports whether the assignment replays an earlier Deployment.
func (a Assignment) IsRollback() bool { return a.Reason == ReasonRollback }

// ReasonRollback is the reason of an assignment that replays an earlier
// Deployment.
const ReasonRollback = "rollback"

// Step names a stage of an apply in progress reports.
type Step string

// The steps every deployer reports.
const (
	StepFetching    Step = "fetching"
	StepResolving   Step = "resolving"
	StepApplying    Step = "applying"
	StepInterrupted Step = "interrupted"
)

// Progress receives an apply's progress.
type Progress func(step Step, message string)

// Applied is what an apply produced, for the report.
type Applied struct {
	// Skipped is true when the Deployment had already been applied, by
	// an earlier attempt that died before reporting it.
	Skipped bool
	// Ref identifies what was applied in the deployer's own terms, such as
	// a Helm release and revision.
	Ref map[string]any
	// SecretsInValues names the secrets whose values went into the
	// deployer's values, and so into its own records.
	SecretsInValues []string
	// SecretPins are the pins the apply that committed used, which a
	// deployer returns when Skipped so the retry reports them, with that
	// apply's SecretsInValues. Nil when it kept none.
	SecretPins []SecretPin
}

// Deployer applies assignments.
// ChartFetcher is a Deployer that fetches charts. ChartSources says from
// where, for the heartbeat: the control plane refuses a Deployment whose
// chart no runtime agent deployer can fetch.
type ChartFetcher interface {
	ChartSources() []string
}

type Deployer interface {
	// Name is the deployer's name in assignments and heartbeats.
	Name() string
	// Committed reports whether an earlier attempt already applied a, and
	// if so what it kept, as a Skipped Applied. It changes nothing, so the
	// agent asks before it reads any secret: a retry reports what committed,
	// and is not failed by a secret that rotated or a store that is down
	// since.
	Committed(ctx context.Context, a Assignment) (Applied, bool, error)
	// Apply applies a, reporting progress as it goes. It is idempotent: an
	// assignment already applied is skipped, as Committed reports it. A
	// failure the person must act on is a *Failure.
	Apply(ctx context.Context, a Assignment, progress Progress) (Applied, error)
}

// Failure is an apply that failed for a reason worth showing on the
// Deployment, as opposed to the agent stopping mid-apply.
type Failure struct {
	Reason string
	// Detail is shown with the reason, such as a command that clears a
	// stuck release.
	Detail map[string]any
	Err    error
}

func (f *Failure) Error() string {
	if f.Err == nil {
		return f.Reason
	}
	return f.Reason + ": " + f.Err.Error()
}

func (f *Failure) Unwrap() error { return f.Err }

// Failf returns a *Failure with a formatted reason.
func Failf(format string, args ...any) *Failure {
	return &Failure{Reason: fmt.Sprintf(format, args...)}
}

// AsFailure returns err as a *Failure, wrapping any other error.
func AsFailure(err error) *Failure {
	var f *Failure
	if errors.As(err, &f) {
		return f
	}
	return &Failure{Reason: err.Error()}
}

// FromAPI converts the control plane's assignment. clusterSlug is the
// agent's Cluster, for the system variables.
func FromAPI(a apiclient.DeploymentAssignment, clusterSlug string) Assignment {
	images := make(map[string]values.Image, len(a.Apply.Images))
	artifacts := make(map[string]binding.Artifact, len(a.Apply.Images))
	for name, image := range a.Apply.Images {
		version := ""
		if image.Version != nil {
			version = *image.Version
		}
		images[name] = values.Image{Repository: image.Repository, Digest: image.Digest, Version: version}
		artifacts[name] = binding.Artifact{Repository: image.Repository, Digest: image.Digest, Version: version}
	}
	var variables []values.Variable
	for _, v := range a.Apply.Variables {
		if v.Kind != "text" {
			continue
		}
		variable := values.Variable{Name: v.Name, Value: v.Value}
		if v.ValuesPath != nil {
			variable.ValuesPath = *v.ValuesPath
		}
		variables = append(variables, variable)
	}
	out := Assignment{
		DeploymentID:  a.Deployment.Id,
		ApplicationID: a.Deployment.ApplicationId,
		ReleaseID:     a.Release.Id,
		Version:       a.Release.Version,
		TargetID:      a.Target.Id,
		Namespace:     a.Apply.Namespace,
		Deployer:      string(a.Apply.Deployer),
		// The chart is pulled from where it is published; ArtifactName is
		// the Application's name for it, such as "chart".
		Definition: definition(a.Apply.Definition),
		Overlays:   a.Apply.Overlays,
		Images:     images,
		Variables:  variables,
		System: binding.System{
			ApplicationID:   a.Deployment.ApplicationId,
			ClusterSlug:     clusterSlug,
			DeploymentID:    a.Deployment.Id,
			EnvironmentID:   a.Environment.Id,
			EnvironmentSlug: a.Environment.Slug,
			ReleaseID:       a.Release.Id,
			ReleaseVersion:  a.Release.Version,
			TargetID:        a.Target.Id,
			TargetNamespace: a.Apply.Namespace,
			TargetSlug:      a.Target.Slug,
			Artifacts:       artifacts,
		}.Map(),
	}
	if a.Apply.Helm != nil {
		out.HelmReleaseName = a.Apply.Helm.ReleaseName
	}
	out.Reason = string(a.Apply.Reason)
	out.SecretRefs = a.Apply.Secrets
	if a.Apply.Restores != nil {
		out.Restores = *a.Apply.Restores
	}
	return out
}

// Values builds the assignment's values from its chart's overlay files.
func (a Assignment) Values(ctx context.Context, overlays []values.Document) (values.Result, error) {
	return values.Build(ctx, values.Input{
		Overlays:   overlays,
		System:     a.System,
		Variables:  a.Variables,
		Secrets:    a.Secrets,
		SecretName: a.SecretName,
		Generated: values.Generated{
			Application: a.ApplicationID,
			Release:     a.ReleaseID,
			Deployment:  a.DeploymentID,
			Version:     a.Version,
			Artifacts:   a.Images,
		},
	})
}

// definition is where the chart an assignment applies is fetched from: its
// OCI repository, or the Helm chart repository the control plane names.
func definition(a apiclient.AssignmentArtifact) Artifact {
	out := Artifact{Repository: a.PublishedAs, Digest: a.Digest}
	if r := a.ChartRepository; r != nil {
		out.HTTP = &HTTPChart{Kind: string(r.Kind), URL: r.Url, Chart: r.Chart, Version: r.Version}
	}
	return out
}
