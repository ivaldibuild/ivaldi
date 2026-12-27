package workergrants

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials/federation"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
)

const (
	org  = "org_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	pool = "wpl_01ARZ3NDEKTSV4RRFFQ69G5FAV"
)

// world is everything the service depends on.
type world struct {
	// The embedded interfaces' other methods are never called.
	credentials.SecretStoreRepository
	delivery.SecretStores
	worker  *iam.Workload
	keys    []*runner.WorkerPoolKey
	refs    map[string]delivery.SecretStoreRef
	stores  map[string]*credentials.SecretStore
	down    map[string]bool // stores the broker cannot reach
	unsaved bool            // saving grants fails

	minted  []credentials.MintRequest
	revoked []string
	grants  []*credentials.WorkerGrant
	audit   []audit.Event
}

func (w *world) Worker(_ context.Context, caller identity.Caller) (*iam.Workload, error) {
	if caller.Actor.PrincipalID != w.worker.ID() {
		return nil, runner.ErrNotWorker
	}
	return w.worker, nil
}
func (w *world) ListWorkerPoolKeys(_ context.Context, _, poolID string) ([]*runner.WorkerPoolKey, error) {
	if poolID != pool {
		return nil, errors.New("another pool's keys")
	}
	return w.keys, nil
}
func (w *world) LookupSecretStores(context.Context, string, []string) (map[string]delivery.SecretStoreRef, error) {
	return w.refs, nil
}
func (w *world) GetSecretStores(_ context.Context, _ string, ids []string) ([]*credentials.SecretStore, error) {
	return []*credentials.SecretStore{w.stores[ids[0]]}, nil
}
func (w *world) Put(context.Context, *credentials.SecretStore, credentials.MintingCredential) error {
	return nil
}
func (w *world) Get(context.Context, *credentials.SecretStore) (credentials.MintingCredential, error) {
	return credentials.MintingCredential{Token: "minting"}, nil
}
func (w *world) Delete(context.Context, string, string) error { return nil }
func (w *world) Mint(_ context.Context, r credentials.MintRequest) (credentials.Minted, error) {
	if w.down[r.Store.ID()] {
		return credentials.Minted{}, fmt.Errorf("%w: connection refused", credentials.ErrStoreUnavailable)
	}
	w.minted = append(w.minted, r)
	return credentials.Minted{
		Credential: credentials.BrokeredCredential{Token: "minted-token"},
		ProviderID: "slug-1",
		ExpiresAt:  clock.Now().Add(credentials.BrokeredLifetime),
	}, nil
}
func (w *world) Revoke(_ context.Context, r credentials.RevokeRequest) (bool, error) {
	w.revoked = append(w.revoked, r.ProviderID)
	return true, nil
}
func (w *world) URL() string { return "https://ivaldi.example.com/federation" }
func (w *world) Issue(federation.Grant) (federation.Token, error) {
	return federation.Token{}, errors.New("a worker is not a deployment")
}
func (w *world) IssueForWorker(g federation.WorkerGrant) (federation.Token, error) {
	return federation.Token{Value: "jwt-for-" + g.StoreID, ID: "jti", ExpiresAt: clock.Now().Add(federation.Lifetime)}, nil
}
func (w *world) CreateWorkerGrants(_ context.Context, g []*credentials.WorkerGrant) error {
	if w.unsaved {
		return errors.New("database is down")
	}
	w.grants = append(w.grants, g...)
	return nil
}
func (w *world) WithinTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }
func (w *world) Record(_ context.Context, e audit.Event) error {
	w.audit = append(w.audit, e)
	return nil
}

// addKey puts a key for the pool in a new store.
func (w *world) addKey(t *testing.T, name string, mode delivery.StoreAccessMode) string {
	t.Helper()
	store, err := credentials.NewSecretStore(credentials.NewSecretStoreProps{
		OrganizationID: org,
		WorkspaceID:    "wsp_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		Slug:           name,
		DisplayName:    name,
		Kind:           secretstore.KindDoppler,
		Settings:       credentials.Settings{Doppler: &credentials.DopplerSettings{Project: "workers", Config: "prd"}},
		Access:         credentials.Access{Mode: credentials.AccessBrokered},
		EnvironmentIDs: []string{"env_01ARZ3NDEKTSV4RRFFQ69G5FAV"},
	}, nil)
	require.NoError(t, err)
	_, err = store.SetCredential("prn_ada", credentials.MintingCredential{Token: "minting"})
	require.NoError(t, err)
	w.stores[store.ID()] = store
	w.refs[store.ID()] = delivery.SecretStoreRef{
		ID: store.ID(),
		Settings: delivery.StoreSettings{
			ID:     store.ID(),
			Kind:   delivery.StoreDoppler,
			Access: delivery.StoreAccess{Mode: mode},
		},
	}
	key, err := runner.NewWorkerPoolKey(runner.SetWorkerPoolKeyInput{
		OrganizationID: org,
		WorkerPoolID:   pool,
		Purpose:        runner.KeyForModel,
		Name:           name,
		KeyLocation:    runner.KeyLocation{SecretStoreID: store.ID(), Path: "KEY_" + name, BaseURL: "https://api.openai.com"},
	})
	require.NoError(t, err)
	w.keys = append(w.keys, key)
	return store.ID()
}

func newWorld(t *testing.T) (*world, Service, identity.Caller) {
	t.Helper()
	clock.Fix(t, time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	worker, err := iam.NewWorkload(iam.NewWorkloadProps{
		PrincipalProps: iam.PrincipalProps{OrganizationID: org, DisplayName: "worker"},
		Component:      iam.ComponentWorker,
		Pool:           pool,
	}, nil)
	require.NoError(t, err)
	w := &world{
		worker: worker,
		refs:   map[string]delivery.SecretStoreRef{},
		stores: map[string]*credentials.SecretStore{},
		down:   map[string]bool{},
	}
	svc, err := NewService(Deps{
		Workers: w, Keys: w, Stores: w, Brokered: w, Grants: w,
		Issuer: w, Broker: w, Keeper: w, Tx: w, Audit: w,
	})
	require.NoError(t, err)
	return w, svc, identity.Caller{
		OrganizationID: org,
		Actor:          identity.Actor{PrincipalID: worker.ID(), Kind: identity.ActorWorkload},
	}
}

func TestGrantAnswersForEachStore(t *testing.T) {
	w, svc, caller := newWorld(t)
	federated := w.addKey(t, "federated", delivery.StoreAccessFederated)
	brokered := w.addKey(t, "brokered", delivery.StoreAccessBrokered)
	down := w.addKey(t, "down", delivery.StoreAccessBrokered)
	w.down[down] = true
	archived := w.addKey(t, "archived", delivery.StoreAccessBrokered)
	ref := w.refs[archived]
	ref.Archived = true
	w.refs[archived] = ref

	got, err := svc.Grant(t.Context(), caller)
	require.NoError(t, err)
	assert.Equal(t, runner.KeysRevision(w.keys), got.Revision)
	assert.Len(t, got.Keys, 4)
	require.Len(t, got.Stores, 4)
	assert.Equal(t, "jwt-for-"+federated, got.Stores[0].JWT)
	assert.Equal(t, "minted-token", got.Stores[1].Credential.Token)
	assert.Contains(t, got.Stores[2].Refused, "connection refused")
	assert.True(t, got.Stores[2].Transient)
	assert.Contains(t, got.Stores[3].Refused, "archived")

	require.Len(t, w.minted, 1)
	assert.Equal(t, credentials.Reader{Kind: credentials.ReaderWorker, ID: w.worker.ID()}, w.minted[0].Reader)
	assert.Equal(t, []string{"KEY_brokered"}, w.minted[0].Paths, "only this pool's paths")
	assert.Empty(t, w.revoked)

	require.Len(t, w.grants, 2)
	assert.Equal(t, brokered, w.grants[1].Snapshot().StoreID)
	require.Len(t, w.audit, 2)
	for _, e := range w.audit {
		assert.Equal(t, pool, e.ResourceID)
		recorded, err := json.Marshal(e.After)
		require.NoError(t, err)
		assert.NotContains(t, string(recorded), "jwt-for-")
		assert.NotContains(t, string(recorded), "minted-token")
	}
}

func TestGrantRevokesWhatItCannotRecord(t *testing.T) {
	w, svc, caller := newWorld(t)
	w.addKey(t, "brokered", delivery.StoreAccessBrokered)
	w.unsaved = true
	_, err := svc.Grant(t.Context(), caller)
	require.Error(t, err)
	assert.Equal(t, []string{"slug-1"}, w.revoked)
}

func TestGrantRefusesOtherCallers(t *testing.T) {
	_, svc, caller := newWorld(t)
	caller.Actor.PrincipalID = "prn_other"
	_, err := svc.Grant(t.Context(), caller)
	require.ErrorIs(t, err, runner.ErrNotWorker)
}
