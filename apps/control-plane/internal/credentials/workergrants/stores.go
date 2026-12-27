// Package workergrants lets a Worker Pool's workers read the pool's keys from
// Secret Stores (docs/design/worker-keys.md). A worker names nothing: the
// control plane takes its pool from its credential, and grants it each store
// that holds one of the pool's keys. Every grant is recorded and audited; what
// is granted never is.
package workergrants

import (
	"context"
	"errors"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
)

// NewKeyStores returns the runner capability's view of Secret Stores.
func NewKeyStores(stores delivery.SecretStores) (runner.KeyStores, error) {
	if stores == nil {
		return nil, errors.New("worker pool key stores: a secret store lookup is required")
	}
	return keyStores{stores}, nil
}

type keyStores struct{ stores delivery.SecretStores }

func (k keyStores) KeyStores(ctx context.Context, organizationID string, storeIDs []string) (map[string]runner.KeyStore, error) {
	refs, err := k.stores.LookupSecretStores(ctx, organizationID, storeIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]runner.KeyStore, len(refs))
	for id, ref := range refs {
		out[id] = keyStore(ref)
	}
	return out, nil
}

func (k keyStores) KeyStoreForShare(ctx context.Context, organizationID, storeID string) (runner.KeyStore, error) {
	refs, err := k.stores.LookupSecretStoresForShare(ctx, organizationID, []string{storeID})
	if err != nil {
		return runner.KeyStore{}, err
	}
	ref, ok := refs[storeID]
	if !ok {
		return runner.KeyStore{}, runner.ErrStoreNotFound
	}
	return keyStore(ref), nil
}

func keyStore(ref delivery.SecretStoreRef) runner.KeyStore {
	return runner.KeyStore{
		ID:          ref.ID,
		WorkspaceID: ref.WorkspaceID,
		DisplayName: ref.DisplayName,
		Kind:        string(ref.Settings.Kind),
		Address:     ref.Settings.OwnAddress(),
		Unusable:    unusable(ref),
	}
}

// unusable says why workers cannot open a store, or nothing when they can. The
// store's Environments do not matter: they say which Deployments may read it.
func unusable(ref delivery.SecretStoreRef) string {
	switch {
	case ref.Archived:
		return "the secret store is archived"
	case ref.Settings.Kind == delivery.StoreKubernetes:
		return "only a cluster's runtime agent can read its Kubernetes secrets"
	case ref.Settings.Access.Mode != delivery.StoreAccessFederated && ref.Settings.Access.Mode != delivery.StoreAccessBrokered:
		return "only runtime agents can open the secret store; workers need one in federated or brokered mode"
	}
	return ref.Unusable
}
