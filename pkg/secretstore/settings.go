package secretstore

// StoreSettings is where a store is, and how a reader opens it. The control
// plane sends it to whoever reads the store. It never carries a credential.
type StoreSettings struct {
	ID         string           `json:"id"`
	Kind       Kind             `json:"kind" enum:"kubernetes,aws_secrets_manager,vault,doppler,infisical"`
	Access     StoreAccess      `json:"access"`
	Kubernetes *KubernetesStore `json:"kubernetes,omitempty"`
	AWS        *AWSStore        `json:"aws,omitempty"`
	Vault      *VaultStore      `json:"vault,omitempty"`
	Doppler    *DopplerStore    `json:"doppler,omitempty"`
	Infisical  *InfisicalStore  `json:"infisical,omitempty"`
}

// StoreAccessMode is how a reader opens a store.
type StoreAccessMode string

const (
	// StoreAccessRuntimeAgent: with the runtime agent's own identity, or a
	// credential its operator configured under the name the access gives.
	StoreAccessRuntimeAgent StoreAccessMode = "runtime_agent"
	// StoreAccessFederated: with a JWT the control plane grants, which the
	// reader exchanges at the store.
	StoreAccessFederated StoreAccessMode = "federated"
	// StoreAccessBrokered: with a credential the control plane mints, which
	// the reader uses as it is.
	StoreAccessBrokered StoreAccessMode = "brokered"
)

// StoreAuthMethod is how a reader logs in to a store whose kind has several
// ways to, in its mode. Only infisical has several.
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

// StoreAccess is how a reader opens a store, and that mode's settings.
type StoreAccess struct {
	Mode StoreAccessMode `json:"mode" enum:"runtime_agent,federated,brokered"`
	// Method is, for infisical, how the reader logs in.
	Method StoreAuthMethod `json:"method,omitempty" enum:"kubernetes,universal_auth,oidc,jwt"`
	// RoleARN is, for aws_secrets_manager, assumed on top of the runtime
	// agent's own AWS identity, or with the federated JWT.
	RoleARN string `json:"role_arn,omitempty"`
	// Role is, for vault, the auth role the reader logs in as.
	Role string `json:"role,omitempty"`
	// AuthMount is, for vault, the auth method's mount; empty means
	// "kubernetes" in runtime_agent mode and "jwt" in federated mode.
	AuthMount string `json:"auth_mount,omitempty"`
	// Credential is, for doppler in runtime_agent mode and infisical with
	// universal_auth, the name of a credential the runtime agent's operator
	// configured.
	Credential string `json:"credential,omitempty"`
	// IdentityID is, for doppler in federated mode, the service account
	// identity the reader exchanges the JWT with; for infisical, the machine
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
