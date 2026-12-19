package delivery

import (
	"github.com/ivaldibuild/ivaldi/pkg/binding"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

// DeployerKind names how a runtime agent applies a Release. Helm is the only
// deployer so far; Argo CD and Flux add their own value and sub-object
// without changing the rest of the assignment.
type DeployerKind string

const (
	DeployerHelm DeployerKind = "helm"
)

// ApplyAssignment is the deployer-neutral part of an assignment: what to
// apply, where, and with which values. The deployer's own settings sit in its
// optional sub-object.
type ApplyAssignment struct {
	Deployer  DeployerKind `json:"deployer" enum:"helm"`
	Namespace string       `json:"namespace"`
	// Definition is the artifact that holds the deployment definition.
	Definition AssignmentArtifact `json:"definition"`
	// Overlays are the chart's values files, applied in order.
	Overlays []string `json:"overlays"`
	// Images are the images to run, by the Application's artifact name.
	Images map[string]AssignmentImage `json:"images"`
	// Variables are the winning values for this Target. Secrets are fetched
	// by the runtime agent, not carried here.
	Variables []AssignmentVariable `json:"variables"`
	Secrets   []AssignmentSecret   `json:"secrets"`
	// Helm is set when Deployer is helm.
	Helm *HelmApply `json:"helm,omitempty"`
	// Reason says why the Deployment was requested.
	Reason DeploymentReason `json:"reason" enum:"rollout,redeploy,rollback"`
	// Restores is the Deployment a rollback replays, when Reason is rollback.
	Restores *string `json:"restores,omitempty"`
}

// AssignmentImage is one image an executed Deployment runs.
type AssignmentImage struct {
	ArtifactID string `json:"artifact_id"`
	// Repository is where the image is published, without a tag or digest.
	Repository string `json:"repository"`
	Digest     string `json:"digest"`
	// Image is Repository@Digest, the form a chart receives.
	Image string `json:"image"`
	// Version is the version CI gave the image's Build, if any.
	Version *string `json:"version"`
}

// ReleaseImages returns the images a Release runs, by the Application's
// artifact name: the Build of each of its container image artifacts.
// builds holds the Release's Builds by artifact ID.
func ReleaseImages(artifacts []*Artifact, builds map[string]*Build) map[string]AssignmentImage {
	images := map[string]AssignmentImage{}
	for _, a := range artifacts {
		b := builds[a.ID()]
		if b == nil || a.ArtifactKind() != ArtifactContainerImage {
			continue
		}
		images[a.Name()] = AssignmentImage{
			ArtifactID: a.ID(), Repository: b.ArtifactName(), Digest: b.Digest(),
			Image: b.ArtifactName() + "@" + b.Digest(), Version: b.Version(),
		}
	}
	return images
}

// ImageBindings returns images as the system variables name them, such as
// Ivaldi.Artifacts.api.Digest.
func ImageBindings(images map[string]AssignmentImage) map[string]binding.Artifact {
	out := make(map[string]binding.Artifact, len(images))
	for name, image := range images {
		out[name] = binding.Artifact{Repository: image.Repository, Digest: image.Digest, Version: optional.Or(image.Version, "")}
	}
	return out
}

// HelmApply is the Helm deployer's settings.
type HelmApply struct {
	// ReleaseName is the Helm release the runtime agent installs or upgrades.
	ReleaseName string `json:"release_name"`
}

// VariableSource says which owner's value won.
type VariableSource string

const (
	VariableSourceProject     VariableSource = "project"
	VariableSourceApplication VariableSource = "application"
)

// VariableKind is what a variable carries.
type VariableKind string

const (
	VariableKindText   VariableKind = "text"
	VariableKindSecret VariableKind = "secret"
)

// VariableDeliverAs says how a secret reaches the chart.
type VariableDeliverAs string

const (
	VariableDeliverAsSecret VariableDeliverAs = "secret"
	VariableDeliverAsValue  VariableDeliverAs = "value"
)

// AssignmentVariable is one winning value for the Deployment's Target.
type AssignmentVariable struct {
	Name   string         `json:"name"`
	Source VariableSource `json:"source" enum:"project,application"`
	Kind   VariableKind   `json:"kind" enum:"text,secret"`
	// ValuesPath is where the chart receives it, when it has a path.
	ValuesPath string            `json:"values_path,omitempty"`
	DeliverAs  VariableDeliverAs `json:"deliver_as,omitempty" enum:"secret,value"`
	// Value is a text value, which may contain bindings.
	Value string `json:"value"`
}

// AssignmentSecret is one secret variable the runtime agent resolves.
type AssignmentSecret struct {
	// Name is the variable's name and the Kubernetes Secret key it becomes.
	Name       string            `json:"name"`
	Source     VariableSource    `json:"source" enum:"project,application"`
	ValuesPath string            `json:"values_path,omitempty"`
	DeliverAs  VariableDeliverAs `json:"deliver_as" enum:"secret,value"`
	Store      StoreSettings     `json:"store"`
	Ref        SecretRef         `json:"ref"`
	// Fingerprint pins a value a rollback replays.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// StoreKind names a secret manager the runtime agent can read.
type StoreKind string

const (
	StoreKubernetes        StoreKind = "kubernetes"
	StoreAWSSecretsManager StoreKind = "aws_secrets_manager"
	StoreVault             StoreKind = "vault"
	StoreDoppler           StoreKind = "doppler"
	StoreInfisical         StoreKind = "infisical"
)

// StoreSettings is where a secret store is, and how the runtime agent opens it, for
// one Deployment. It never carries a credential.
type StoreSettings struct {
	ID         string           `json:"id"`
	Kind       StoreKind        `json:"kind" enum:"kubernetes,aws_secrets_manager,vault,doppler,infisical"`
	Access     StoreAccess      `json:"access"`
	Kubernetes *KubernetesStore `json:"kubernetes,omitempty"`
	AWS        *AWSStore        `json:"aws,omitempty"`
	Vault      *VaultStore      `json:"vault,omitempty"`
	Doppler    *DopplerStore    `json:"doppler,omitempty"`
	Infisical  *InfisicalStore  `json:"infisical,omitempty"`
}

// StoreAccessMode is how the runtime agent opens a store.
type StoreAccessMode string

const (
	// StoreAccessRuntimeAgent: with the runtime agent's own identity, or a credential its
	// operator configured under the name the access gives.
	StoreAccessRuntimeAgent StoreAccessMode = "runtime_agent"
	// StoreAccessFederated: with a JWT the control plane grants for the
	// Deployment, which the runtime agent exchanges at the store.
	StoreAccessFederated StoreAccessMode = "federated"
	// StoreAccessBrokered: with a credential the control plane mints for
	// the Deployment, which the runtime agent uses as it is.
	StoreAccessBrokered StoreAccessMode = "brokered"
)

// StoreAuthMethod is how the runtime agent logs in to a store whose kind has
// several ways to, in its mode. Only infisical has several.
type StoreAuthMethod string

const (
	// StoreAuthKubernetes: with the runtime agent's service-account token.
	StoreAuthKubernetes StoreAuthMethod = "kubernetes"
	// StoreAuthUniversal: with the client ID and secret in a named
	// credential.
	StoreAuthUniversal StoreAuthMethod = "universal_auth"
	// StoreAuthOIDC and StoreAuthJWT: with the federated JWT.
	StoreAuthOIDC StoreAuthMethod = "oidc"
	StoreAuthJWT  StoreAuthMethod = "jwt"
)

// StoreAccess is how the runtime agent opens a store, and that mode's settings.
type StoreAccess struct {
	Mode StoreAccessMode `json:"mode" enum:"runtime_agent,federated,brokered"`
	// Method is, for infisical, how the runtime agent logs in.
	Method StoreAuthMethod `json:"method,omitempty" enum:"kubernetes,universal_auth,oidc,jwt"`
	// RoleARN is, for aws_secrets_manager, assumed on top of the runtime agent's
	// own AWS identity, or with the federated JWT.
	RoleARN string `json:"role_arn,omitempty"`
	// Role is, for vault, the auth role the runtime agent logs in as.
	Role string `json:"role,omitempty"`
	// AuthMount is, for vault, the auth method's mount; empty means
	// "kubernetes" in runtime_agent mode and "jwt" in federated mode.
	AuthMount string `json:"auth_mount,omitempty"`
	// Credential is, for doppler in runtime_agent mode and infisical with
	// universal_auth, the name of a credential the runtime agent's operator
	// configured.
	Credential string `json:"credential,omitempty"`
	// IdentityID is, for doppler in federated mode, the service account
	// identity the runtime agent exchanges the JWT with; for infisical, the machine
	// identity it logs in as.
	IdentityID string `json:"identity_id,omitempty"`
}

// KubernetesStore reads a Secret in the Target's namespace.
type KubernetesStore struct{}

type AWSStore struct {
	Region string `json:"region"`
}

type VaultStore struct {
	Address string `json:"address"`
	Mount   string `json:"mount"`
	// Namespace is a Vault Enterprise namespace.
	Namespace string `json:"namespace,omitempty"`
}

// DopplerStore names the config to read; both are empty when the store is
// read with a service token, which implies them.
type DopplerStore struct {
	Project string `json:"project,omitempty"`
	Config  string `json:"config,omitempty"`
}

// InfisicalStore is one environment of an Infisical project, under one
// folder.
type InfisicalStore struct {
	SiteURL     string `json:"site_url"`
	ProjectID   string `json:"project_id"`
	Environment string `json:"environment"`
	// SecretPath is the folder a reference's path is relative to.
	SecretPath string `json:"secret_path"`
}

// SecretRef is where a secret is, and which version to fetch.
type SecretRef struct {
	// Path is a Secret name, AWS secret ID or ARN, Vault path, Doppler name,
	// or Infisical name or folder/NAME.
	Path string `json:"path"`
	// Field is the key inside a map or JSON secret.
	Field string `json:"field,omitempty"`
	// Version is the provider's version; empty means the latest.
	Version string `json:"version,omitempty"`
}
