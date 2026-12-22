package postgres

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
)

func TestPoolLockAllowsOtherRenewalsAndBlocksArchive(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	repo := NewWorkerPoolRepository(db)
	pool, err := runner.NewWorkerPool(runner.CreateWorkerPoolInput{
		OrganizationID: "org_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: "West", SandboxProvider: "boat",
	})
	require.NoError(t, err)
	require.NoError(t, repo.CreateWorkerPool(t.Context(), pool))

	err = database.NewTransactor(db).WithinTx(t.Context(), func(ctx context.Context) error {
		_, err := repo.GetWorkerPoolForShare(ctx, pool.OrganizationID(), pool.ID())
		require.NoError(t, err)
		require.NoError(t, db.Exec("SELECT 1 FROM runner.worker_pools WHERE id = ? FOR SHARE NOWAIT", pool.ID()).Error)
		require.ErrorContains(t, db.Exec("SELECT 1 FROM runner.worker_pools WHERE id = ? FOR UPDATE NOWAIT", pool.ID()).Error, "55P03")
		return nil
	})
	require.NoError(t, err)
}
