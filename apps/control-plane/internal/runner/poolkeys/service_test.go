package poolkeys

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

const (
	org       = "org_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	workspace = "wsp_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	vault     = "sst_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	cluster   = "sst_01ARZ3NDEKTSV4RRFFQ69G5FAW"
)

var ada = identity.Actor{Kind: identity.ActorUser, PrincipalID: "prn_ada"}

// world is the service's dependencies other than its database.
type world struct {
	denied string // a permission the authorizer denies
	audit  []audit.Event
}

func (w *world) Authorize(_ context.Context, req authorization.Request) (authorization.Decision, error) {
	resource := map[string]string{
		runner.PermissionWorkerPoolRead:    org,
		runner.PermissionWorkerPoolManage:  org,
		runner.PermissionSecretStoreManage: workspace,
	}[req.Permission]
	if req.Permission == w.denied || req.ResourceID != resource {
		return authorization.Decision{Outcome: authorization.OutcomeDeny}, nil
	}
	return authorization.Decision{ID: "dcn_1", Outcome: authorization.OutcomeAllow}, nil
}

func (w *world) KeyStores(_ context.Context, _ string, ids []string) (map[string]runner.KeyStore, error) {
	all := map[string]runner.KeyStore{
		vault:   {ID: vault, WorkspaceID: workspace, DisplayName: "Vault"},
		cluster: {ID: cluster, WorkspaceID: workspace, DisplayName: "In-cluster", Unusable: "only runtime agents can open it"},
	}
	out := map[string]runner.KeyStore{}
	for _, id := range ids {
		if store, ok := all[id]; ok {
			out[id] = store
		}
	}
	return out, nil
}

func (w *world) KeyStoreForShare(ctx context.Context, org, id string) (runner.KeyStore, error) {
	stores, err := w.KeyStores(ctx, org, []string{id})
	return stores[id], err
}

func (w *world) Record(_ context.Context, e audit.Event) error {
	w.audit = append(w.audit, e)
	return nil
}

type outboxLog struct{}

func (outboxLog) Record(context.Context, ...events.Envelope) error { return nil }

func TestWorkerPoolKeys(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	ctx := t.Context()
	pools, keys := runnerpg.NewWorkerPoolRepository(db), runnerpg.NewWorkerPoolKeyRepository(db)
	pool, err := runner.NewWorkerPool(runner.CreateWorkerPoolInput{OrganizationID: org, DisplayName: "West", SandboxProvider: "exedev"})
	require.NoError(t, err)
	require.NoError(t, pools.CreateWorkerPool(ctx, pool))
	w := &world{}
	svc, err := NewService(keys, pools, w, w, change.Writer{Tx: database.NewTransactor(db), Outbox: outboxLog{}, Audit: w})
	require.NoError(t, err)

	in := runner.SetWorkerPoolKeyInput{
		OrganizationID: org,
		WorkerPoolID:   pool.ID(),
		Purpose:        runner.KeyForModel,
		Name:           "openai",
		KeyLocation: runner.KeyLocation{
			SecretStoreID: vault,
			Path:          "workers/openai",
			BaseURL:       "https://api.openai.com",
		},
	}

	// Managing pools alone must not choose a secret, nor redirect a key.
	w.denied = runner.PermissionSecretStoreManage
	_, err = svc.CreateWorkerPoolKey(ctx, ada, in)
	require.ErrorIs(t, err, authorization.ErrDenied)
	w.denied = runner.PermissionWorkerPoolManage
	_, err = svc.CreateWorkerPoolKey(ctx, ada, in)
	require.ErrorIs(t, err, authorization.ErrDenied)
	w.denied = ""

	unreadable := in
	unreadable.SecretStoreID = cluster
	_, err = svc.CreateWorkerPoolKey(ctx, ada, unreadable)
	require.ErrorIs(t, err, runner.ErrStoreNotForKeys)

	created, err := svc.CreateWorkerPoolKey(ctx, ada, in)
	require.NoError(t, err)
	assert.Equal(t, "Vault", created.SecretStore.DisplayName)
	_, err = svc.CreateWorkerPoolKey(ctx, ada, in)
	require.ErrorIs(t, err, runner.ErrKeyTaken)
	sandbox := in
	sandbox.Purpose, sandbox.Name, sandbox.BaseURL = runner.KeyForSandboxProvider, "", ""
	_, err = svc.CreateWorkerPoolKey(ctx, ada, sandbox)
	require.NoError(t, err)
	_, err = svc.CreateWorkerPoolKey(ctx, ada, sandbox)
	require.ErrorIs(t, err, runner.ErrKeyTaken, "a pool has one sandbox provider key")

	w.denied = runner.PermissionSecretStoreManage
	elsewhere := in.KeyLocation
	elsewhere.BaseURL = "https://attacker.example.com"
	_, err = svc.UpdateWorkerPoolKey(ctx, ada, org, pool.ID(), created.ID, elsewhere)
	require.ErrorIs(t, err, authorization.ErrDenied)
	w.denied = ""

	moved := in.KeyLocation
	moved.Path = "workers/openai-2"
	_, err = svc.UpdateWorkerPoolKey(ctx, ada, org, pool.ID(), created.ID, moved)
	require.NoError(t, err)
	list, err := svc.ListWorkerPoolKeys(ctx, ada, org, pool.ID())
	require.NoError(t, err)
	assert.NotEmpty(t, list.Revision)
	listed := list.Keys
	require.Len(t, listed, 2)
	assert.Equal(t, runner.KeyForSandboxProvider, listed[0].Purpose)
	assert.Equal(t, moved, listed[1].KeyLocation)

	using, err := keys.ListPoolsWithSecretStore(ctx, org, vault)
	require.NoError(t, err)
	require.Len(t, using, 1)
	assert.Equal(t, pool.ID(), using[0].ID())

	// Removing gives no one access to anything, so managing pools is enough.
	w.denied = runner.PermissionSecretStoreManage
	for _, k := range listed {
		require.NoError(t, svc.RemoveWorkerPoolKey(ctx, ada, org, pool.ID(), k.ID))
	}
	require.ErrorIs(t, svc.RemoveWorkerPoolKey(ctx, ada, org, pool.ID(), created.ID), runner.ErrKeyNotFound)
	using, err = keys.ListPoolsWithSecretStore(ctx, org, vault)
	require.NoError(t, err)
	assert.Empty(t, using)

	var recorded []string
	for _, e := range w.audit {
		assert.Equal(t, pool.ID(), e.ResourceID)
		recorded = append(recorded, e.Type)
	}
	assert.Equal(t, []string{
		runner.EventWorkerPoolKeyCreated, runner.EventWorkerPoolKeyCreated, runner.EventWorkerPoolKeyUpdated,
		runner.EventWorkerPoolKeyRemoved, runner.EventWorkerPoolKeyRemoved,
	}, recorded)
}
