package workerapi

import (
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
)

// PoolKeyPurpose is what workers use a Worker Pool's key for.
type PoolKeyPurpose string

const (
	PoolKeySandboxProvider PoolKeyPurpose = "sandbox_provider"
	PoolKeyModel           PoolKeyPurpose = "model"
)

// PoolKeys are the keys of a worker's pool, with access to the Secret Stores
// that hold them. It carries credentials for the stores, never the keys.
type PoolKeys struct {
	Revision string         `json:"revision" doc:"Changes whenever one of the keys does"`
	Keys     []PoolKey      `json:"keys"`
	Stores   []PoolKeyStore `json:"stores"`
}

// PoolKey is where one key is.
type PoolKey struct {
	Purpose PoolKeyPurpose `json:"purpose" enum:"sandbox_provider,model"`
	Name    string         `json:"name" doc:"The model credential's name; empty for the sandbox provider's key"`
	StoreID string         `json:"store_id"`
	Path    string         `json:"path"`
	Field   string         `json:"field"`
	Version string         `json:"version"`
	BaseURL string         `json:"base_url" doc:"Where a model credential's key is sent"`
	Header  string         `json:"header" doc:"The header that carries a model credential's key; empty for Authorization"`
}

// PoolKeyStore is a store and the access granted to it, or why none was.
type PoolKeyStore struct {
	Settings   secretstore.StoreSettings `json:"settings"`
	ExpiresAt  *time.Time                `json:"expires_at,omitempty" doc:"When the access ends"`
	JWT        string                    `json:"jwt,omitempty" doc:"For a federated store, to exchange at it"`
	Credential *StoreCredential          `json:"credential,omitempty" doc:"For a brokered store, to read it with"`
	Refused    string                    `json:"refused,omitempty" doc:"Why the worker was given no access"`
	Transient  bool                      `json:"transient,omitempty" doc:"Whether access was refused only because the store could not be reached, so that a key already read still holds"`
}

// StoreCredential is a credential minted for one worker: a token, or AWS
// session credentials.
type StoreCredential struct {
	Token           string `json:"token,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	SessionToken    string `json:"session_token,omitempty"`
}

// PoolKeysReport is what a worker says of its keys in a heartbeat.
type PoolKeysReport struct {
	Revision string          `json:"revision" maxLength:"64" doc:"The revision the worker last read"`
	Keys     []PoolKeyStatus `json:"keys" maxItems:"129" doc:"Every key the worker uses or should use, never their values"`
}

// PoolKeyStatus says where a worker gets a key, and whether it has it.
type PoolKeyStatus struct {
	Purpose PoolKeyPurpose `json:"purpose" enum:"sandbox_provider,model"`
	Name    string         `json:"name" maxLength:"255"`
	Source  string         `json:"source" enum:"file,pool" doc:"Whether the key is a file on the worker's machine or the Worker Pool's"`
	Ready   bool           `json:"ready" doc:"Whether the worker has the key"`
	Problem string         `json:"problem,omitempty" maxLength:"1000" doc:"Why the worker could not read the key the last time it tried"`
	ReadAt  *time.Time     `json:"read_at,omitempty" doc:"When the worker last read the key from its Secret Store"`
}

// Values of PoolKeyStatus.Source.
const (
	KeyFromFile = "file"
	KeyFromPool = "pool"
)
