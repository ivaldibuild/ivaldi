package secretstores

import "github.com/ivaldibuild/ivaldi-control-plane/internal/credentials"

type ListSecretStoresRequest struct {
	WorkspaceID     string `path:"workspace_id" doc:"The Workspace to list Secret Stores in"`
	IncludeArchived bool   `query:"include_archived" doc:"Include archived Secret Stores"`
}

type ListRuntimeAgentsRequest struct {
	WorkspaceID string `path:"workspace_id" doc:"The Workspace whose Environments the runtime agents serve"`
}

type SecretStoreRequest struct {
	SecretStoreID string `path:"secret_store_id" doc:"The Secret Store's ID"`
}

type UpdateSecretStoreRequest struct {
	SecretStoreID string `path:"secret_store_id" doc:"The Secret Store's ID"`
	Body          struct {
		DisplayName    *string       `json:"display_name,omitempty" required:"false" minLength:"1" doc:"New display name"`
		Slug           *string       `json:"slug,omitempty" required:"false" doc:"New slug"`
		Settings       *SettingsBody `json:"settings,omitempty" required:"false" doc:"New settings for the store's kind"`
		Access         *AccessBody   `json:"access,omitempty" required:"false" doc:"New access, replacing the store's"`
		EnvironmentIDs *[]string     `json:"environment_ids,omitempty" required:"false" doc:"The Environments that may read the store, replacing the list; empty allows every Environment"`
	}
}

type CreateSecretStoreRequest struct {
	WorkspaceID string `path:"workspace_id" doc:"The Workspace the Secret Store belongs to"`
	Body        struct {
		DisplayName    string        `json:"display_name" required:"true" minLength:"1" doc:"The display name for the store"`
		Slug           *string       `json:"slug,omitempty" required:"false" doc:"Url slug for the store; derived from the display name when omitted"`
		Kind           string        `json:"kind" required:"true" enum:"kubernetes,aws_secrets_manager,vault,doppler,infisical" doc:"The secret manager"`
		Settings       *SettingsBody `json:"settings,omitempty" required:"false" doc:"Where the store is; none for kubernetes"`
		Access         *AccessBody   `json:"access,omitempty" required:"false" doc:"How the store is opened; runtime_agent mode with no settings when omitted"`
		EnvironmentIDs []string      `json:"environment_ids,omitempty" required:"false" doc:"The Environments whose Deployments may read the store; every Environment in the Workspace when omitted. Required for doppler"`
	}
}

// SettingsBody says where a store is: only the block for its kind.
type SettingsBody struct {
	AWS       *credentials.AWSSettings       `json:"aws,omitempty" required:"false" doc:"For aws_secrets_manager: the region"`
	Vault     *credentials.VaultSettings     `json:"vault,omitempty" required:"false" doc:"For vault: the address, KV v2 mount, and Enterprise namespace"`
	Doppler   *credentials.DopplerSettings   `json:"doppler,omitempty" required:"false" doc:"For doppler: the project and config; optional when the store is read with a service token, which implies them"`
	Infisical *credentials.InfisicalSettings `json:"infisical,omitempty" required:"false" doc:"For infisical: the site URL (Infisical Cloud's when omitted), project ID, environment slug, and the folder references are relative to (/ when omitted)"`
}

// AccessBody is how a store is opened.
type AccessBody struct {
	Mode       string `json:"mode" required:"true" enum:"runtime_agent,federated,brokered" doc:"How the store is opened: runtime_agent, with the runtime agent's own identity or a credential its operator configured; federated, with a JWT the control plane signs for each Deployment, which the store trusts; or brokered, with a short-lived credential the control plane mints for each Deployment with the store's minting credential"`
	Method     string `json:"method,omitempty" required:"false" enum:"kubernetes,universal_auth,oidc,jwt" doc:"For infisical: how the runtime agent logs in; kubernetes (with identity_id) or universal_auth (with credential) in runtime_agent mode, and oidc or jwt (with identity_id) in federated mode"`
	RoleARN    string `json:"role_arn,omitempty" required:"false" doc:"For aws_secrets_manager: the role to assume, on top of the runtime agent's own AWS identity in runtime_agent mode, with the JWT in federated mode, or by the control plane in brokered mode, where it is required"`
	Role       string `json:"role,omitempty" required:"false" doc:"For vault: the auth role the runtime agent logs in as"`
	AuthMount  string `json:"auth_mount,omitempty" required:"false" doc:"For vault: the auth method's mount; kubernetes in runtime_agent mode, jwt in federated mode, and approle in brokered mode when omitted"`
	TokenRole  string `json:"token_role,omitempty" required:"false" doc:"For vault in brokered mode: the token role the control plane creates each Deployment's token from"`
	Credential string `json:"credential,omitempty" required:"false" doc:"For doppler in runtime_agent mode, or infisical with universal_auth: the name of the credential, configured on the runtime agent, that holds the Doppler token or the Universal Auth client ID and secret"`
	IdentityID string `json:"identity_id,omitempty" required:"false" doc:"For doppler in federated mode: the service account identity that trusts the federation issuer. For infisical with kubernetes, oidc, or jwt: the machine identity the runtime agent logs in as"`
}

func (b *AccessBody) access() credentials.Access {
	if b == nil {
		return credentials.Access{}
	}
	return credentials.Access{
		Mode:       credentials.AccessMode(b.Mode),
		Method:     credentials.AuthMethod(b.Method),
		RoleARN:    b.RoleARN,
		Role:       b.Role,
		AuthMount:  b.AuthMount,
		TokenRole:  b.TokenRole,
		Credential: b.Credential,
		IdentityID: b.IdentityID,
	}
}

func (b *SettingsBody) settings() credentials.Settings {
	if b == nil {
		return credentials.Settings{}
	}
	return credentials.Settings{AWS: b.AWS, Vault: b.Vault, Doppler: b.Doppler, Infisical: b.Infisical}
}

type SetSecretStoreCredentialRequest struct {
	SecretStoreID string `path:"secret_store_id" doc:"The Secret Store's ID"`
	Body          MintingCredentialBody
}

// MintingCredentialBody is a brokered store's minting credential: only the
// fields its kind takes. It is kept encrypted and never read back.
type MintingCredentialBody struct {
	Token        string `json:"token,omitempty" required:"false" doc:"For doppler: a service account token that can manage the config's service tokens"`
	RoleID       string `json:"role_id,omitempty" required:"false" doc:"For vault: the AppRole's role ID"`
	SecretID     string `json:"secret_id,omitempty" required:"false" doc:"For vault: the AppRole's secret ID"`
	ClientID     string `json:"client_id,omitempty" required:"false" doc:"For infisical: the machine identity's Universal Auth client ID"`
	ClientSecret string `json:"client_secret,omitempty" required:"false" doc:"For infisical: the machine identity's Universal Auth client secret"`
}

func (b MintingCredentialBody) credential() credentials.MintingCredential {
	return credentials.MintingCredential{
		Token: b.Token, RoleID: b.RoleID, SecretID: b.SecretID, ClientID: b.ClientID, ClientSecret: b.ClientSecret,
	}
}
