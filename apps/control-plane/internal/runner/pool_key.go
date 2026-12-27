package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

var (
	// ErrNotWorker means the caller is not an active worker.
	ErrNotWorker        = errors.New("an active worker credential is required")
	ErrKeyNotFound      = errors.New("worker pool key not found")
	ErrKeyTaken         = errors.New("the worker pool already has this key")
	ErrStoreNotFound    = errors.New("secret store not found")
	ErrStoreNotForKeys  = errors.New("the secret store cannot hold a worker pool's keys")
	poolKeyHeader       = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	secretStoreIDPrefix = "sst"
)

const (
	AggregateWorkerPoolKey    = "runner.WorkerPoolKey"
	EventWorkerPoolKeyCreated = "worker_pool_key.created"
	EventWorkerPoolKeyUpdated = "worker_pool_key.updated"
	EventWorkerPoolKeyRemoved = "worker_pool_key.removed"

	ActionWorkerPoolListKeys  = "worker_pool.list_keys"
	ActionWorkerPoolSetKey    = "worker_pool.set_key"
	ActionWorkerPoolRemoveKey = "worker_pool.remove_key"

	// PermissionSecretStoreManage is the credentials capability's, which
	// imports runner. Choosing the secret that holds a key gives every worker
	// in the pool access to it.
	PermissionSecretStoreManage = "secret_store.manage"

	// maxModelKeys is how many names a heartbeat may report.
	maxModelKeys       = 64
	maxKeyNameLength   = 255
	maxKeyPathLength   = 512
	maxKeyFieldLength  = 255
	maxKeyURLLength    = 2048
	maxKeyHeaderLength = 255
)

func init() { id.MustRegister(WorkerPoolKey{}.Prefix(), AggregateWorkerPoolKey) }

// KeyPurpose is what a pool's workers use a key for. The worker shares its
// definition.
type KeyPurpose = workerapi.PoolKeyPurpose

const (
	KeyForSandboxProvider = workerapi.PoolKeySandboxProvider
	KeyForModel           = workerapi.PoolKeyModel
)

// WorkerPoolKey is a key that a pool's workers read from a Secret Store: the
// sandbox provider's, or a model credential's. It holds where the key is,
// never the key.
type WorkerPoolKey struct {
	aggregate.Root
	state WorkerPoolKeySnapshot
}

type WorkerPoolKeySnapshot struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	WorkerPoolID   string     `json:"worker_pool_id"`
	Purpose        KeyPurpose `json:"purpose" enum:"sandbox_provider,model"`
	Name           string     `json:"name" doc:"The model credential's name, which Agents use; empty for the sandbox provider's key"`
	KeyLocation
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// KeyLocation is where a key is, and, for a model credential, where workers
// send it.
type KeyLocation struct {
	SecretStoreID string `json:"secret_store_id"`
	Path          string `json:"path" doc:"Where the key is in the store"`
	Field         string `json:"field" doc:"One field of a secret that has several; empty for the whole value"`
	Version       string `json:"version" doc:"A version of the secret; empty for the latest"`
	BaseURL       string `json:"base_url" doc:"The model provider's API; empty for the sandbox provider's key"`
	Header        string `json:"header" doc:"The header that carries the key; empty for Authorization"`
}

// SetWorkerPoolKeyInput describes a key to add.
type SetWorkerPoolKeyInput struct {
	OrganizationID string
	WorkerPoolID   string
	Purpose        KeyPurpose
	Name           string
	KeyLocation
}

func NewWorkerPoolKey(in SetWorkerPoolKeyInput) (*WorkerPoolKey, error) {
	now := clock.Now()
	return newWorkerPoolKey(WorkerPoolKeySnapshot{
		OrganizationID: in.OrganizationID,
		WorkerPoolID:   in.WorkerPoolID,
		Purpose:        in.Purpose,
		Name:           in.Name,
		KeyLocation:    in.KeyLocation,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, nil)
}

func LoadWorkerPoolKey(s WorkerPoolKeySnapshot) (*WorkerPoolKey, error) {
	return newWorkerPoolKey(s, &s.ID)
}

func newWorkerPoolKey(s WorkerPoolKeySnapshot, storedID *string) (*WorkerPoolKey, error) {
	root, err := aggregate.NewRoot(WorkerPoolKey{}.Prefix(), storedID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if !id.Valid("org", s.OrganizationID) || !id.Valid(WorkerPool{}.Prefix(), s.WorkerPoolID) {
		return nil, fmt.Errorf("%w: a key names its organization and worker pool", ErrInvalid)
	}
	switch s.Purpose {
	case KeyForSandboxProvider:
		if s.Name != "" {
			return nil, fmt.Errorf("%w: the sandbox provider's key has no name", ErrInvalid)
		}
	case KeyForModel:
		if strings.TrimSpace(s.Name) != s.Name || s.Name == "" || len(s.Name) > maxKeyNameLength || hasControl(s.Name) {
			return nil, fmt.Errorf("%w: a model credential's name must be 1-%d bytes, without spaces around it", ErrInvalid, maxKeyNameLength)
		}
	default:
		return nil, fmt.Errorf("%w: purpose must be sandbox_provider or model", ErrInvalid)
	}
	if err := s.KeyLocation.validate(s.Purpose); err != nil {
		return nil, err
	}
	s.ID = root.ID()
	k := &WorkerPoolKey{Root: root, state: s}
	if k.IsNew() {
		k.record(EventWorkerPoolKeyCreated)
	}
	return k, nil
}

func (l KeyLocation) validate(purpose KeyPurpose) error {
	switch {
	case !id.Valid(secretStoreIDPrefix, l.SecretStoreID):
		return fmt.Errorf("%w: %q is not a secret store ID", ErrInvalid, l.SecretStoreID)
	case strings.TrimSpace(l.Path) == "" || utf8.RuneCountInString(l.Path) > maxKeyPathLength || hasControl(l.Path):
		return fmt.Errorf("%w: a key's path must be 1-%d characters", ErrInvalid, maxKeyPathLength)
	case utf8.RuneCountInString(l.Field) > maxKeyFieldLength || utf8.RuneCountInString(l.Version) > maxKeyFieldLength ||
		hasControl(l.Field) || hasControl(l.Version):
		return fmt.Errorf("%w: a key's field and version can have at most %d characters", ErrInvalid, maxKeyFieldLength)
	}
	if purpose == KeyForSandboxProvider {
		if l.BaseURL != "" || l.Header != "" {
			return fmt.Errorf("%w: the worker's own configuration says where the sandbox provider's key is sent", ErrInvalid)
		}
		return nil
	}
	u, err := url.Parse(l.BaseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		len(l.BaseURL) > maxKeyURLLength {
		return fmt.Errorf("%w: base_url must be an https URL with no credentials, query, or fragment", ErrInvalid)
	}
	if l.Header != "" && (len(l.Header) > maxKeyHeaderLength || !poolKeyHeader.MatchString(l.Header)) {
		return fmt.Errorf("%w: %q is not a header name", ErrInvalid, l.Header)
	}
	return nil
}

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

func (WorkerPoolKey) Prefix() string                     { return "wpk" }
func (k *WorkerPoolKey) OrganizationID() string          { return k.state.OrganizationID }
func (k *WorkerPoolKey) WorkerPoolID() string            { return k.state.WorkerPoolID }
func (k *WorkerPoolKey) Purpose() KeyPurpose             { return k.state.Purpose }
func (k *WorkerPoolKey) Name() string                    { return k.state.Name }
func (k *WorkerPoolKey) Location() KeyLocation           { return k.state.KeyLocation }
func (k *WorkerPoolKey) Snapshot() WorkerPoolKeySnapshot { return k.state }

// Move changes where the key is, or where workers send it. It reports whether
// that changed anything.
func (k *WorkerPoolKey) Move(to KeyLocation) (bool, error) {
	if err := to.validate(k.state.Purpose); err != nil {
		return false, err
	}
	if k.state.KeyLocation == to {
		return false, nil
	}
	k.state.KeyLocation = to
	k.state.UpdatedAt = clock.Now()
	k.record(EventWorkerPoolKeyUpdated)
	return true, nil
}

// Remove records that the pool's workers no longer use the key.
func (k *WorkerPoolKey) Remove() { k.record(EventWorkerPoolKeyRemoved) }

type workerPoolKeyEvent struct {
	name string
	Key  WorkerPoolKeySnapshot `json:"worker_pool_key"`
}

func (e workerPoolKeyEvent) EventName() string { return "runner.v1." + e.name }
func (k *WorkerPoolKey) record(name string) {
	k.RecordEvent(workerPoolKeyEvent{name: name, Key: k.state})
}

// CheckRoomFor refuses a model credential beyond what a worker can report.
func CheckRoomFor(key *WorkerPoolKey, existing []*WorkerPoolKey) error {
	models := 0
	for _, k := range existing {
		if k.Purpose() == KeyForModel {
			models++
		}
	}
	if key.Purpose() == KeyForModel && models >= maxModelKeys {
		return fmt.Errorf("%w: a worker pool can have at most %d model credentials", ErrInvalid, maxModelKeys)
	}
	return nil
}

// KeysRevision changes whenever one of a pool's keys does, so that its workers
// know to read them again. It is empty for a pool without keys.
func KeysRevision(keys []*WorkerPoolKey) string {
	if len(keys) == 0 {
		return ""
	}
	// XOR of the hashes does not depend on the keys' order.
	var sum [sha256.Size]byte
	for _, k := range keys {
		h := sha256.Sum256(fmt.Appendf(nil, "%s@%d", k.ID(), k.state.UpdatedAt.UnixMicro()))
		for i := range sum {
			sum[i] ^= h[i]
		}
	}
	return hex.EncodeToString(sum[:8])
}

// KeyStore is what a pool needs to know of a Secret Store that holds a key.
type KeyStore struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	DisplayName string `json:"display_name"`
	Kind        string `json:"kind"`
	Address     string `json:"address" doc:"Where the customer runs the store, which a worker's worker.secret_store_addresses must list; empty for a provider's own service"`
	// Unusable says why workers cannot open the store; empty when they can.
	Unusable string `json:"unusable" doc:"Why workers cannot open the store; empty when they can"`
}

// KeyStores reads Secret Stores without authorizing.
// credentials/workergrants provides it.
type KeyStores interface {
	// KeyStores returns the stores that exist among the IDs, archived ones
	// included.
	KeyStores(ctx context.Context, organizationID string, storeIDs []string) (map[string]KeyStore, error)
	// KeyStoreForShare returns ErrStoreNotFound for an unknown store, and holds
	// a known one against being archived until the transaction ends.
	KeyStoreForShare(ctx context.Context, organizationID, storeID string) (KeyStore, error)
}

// PoolKeyDetails is a key with the store that holds it.
type PoolKeyDetails struct {
	WorkerPoolKeySnapshot
	SecretStore KeyStore `json:"secret_store"`
}

// PoolKeyList is all of a pool's keys.
type PoolKeyList struct {
	Revision string           `json:"revision" doc:"Changes whenever one of the keys does; a worker reports the one it read. Empty without keys"`
	Keys     []PoolKeyDetails `json:"keys"`
}

type WorkerPoolKeyRepository interface {
	// CreateWorkerPoolKey returns ErrKeyTaken when the pool has a key with the
	// same purpose and name.
	CreateWorkerPoolKey(ctx context.Context, k *WorkerPoolKey) error
	GetWorkerPoolKey(ctx context.Context, organizationID, poolID, keyID string) (*WorkerPoolKey, error)
	// ListWorkerPoolKeys returns the sandbox provider's key first, and then the
	// model credentials by name.
	ListWorkerPoolKeys(ctx context.Context, organizationID, poolID string) ([]*WorkerPoolKey, error)
	UpdateWorkerPoolKey(ctx context.Context, k *WorkerPoolKey) error
	DeleteWorkerPoolKey(ctx context.Context, k *WorkerPoolKey) error
	// ListPoolsWithSecretStore returns the active pools with a key in a store,
	// by name.
	ListPoolsWithSecretStore(ctx context.Context, organizationID, storeID string) ([]*WorkerPool, error)
}

// WorkerPoolKeyService manages the keys a pool's workers read from Secret
// Stores. Listing needs worker_pool.read on the Organization, and removing
// worker_pool.manage. Setting a key also needs secret_store.manage on the
// Workspace of the store that holds it: the key is given to every worker in
// the pool, and sent where the key says.
type WorkerPoolKeyService interface {
	ListWorkerPoolKeys(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*PoolKeyList, error)
	CreateWorkerPoolKey(ctx context.Context, actor identity.Actor, in SetWorkerPoolKeyInput) (*PoolKeyDetails, error)
	UpdateWorkerPoolKey(ctx context.Context, actor identity.Actor, organizationID, poolID, keyID string, to KeyLocation) (*PoolKeyDetails, error)
	RemoveWorkerPoolKey(ctx context.Context, actor identity.Actor, organizationID, poolID, keyID string) error
}
