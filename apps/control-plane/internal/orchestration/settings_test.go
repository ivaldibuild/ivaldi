package orchestration

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace/workspacetest"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

type poolLookup map[string]*runner.WorkerPool

func (p poolLookup) GetWorkerPool(_ context.Context, org, poolID string) (*runner.WorkerPool, error) {
	pool := p[poolID]
	if pool == nil || pool.OrganizationID() != org {
		return nil, runner.ErrNotFound
	}
	return pool, nil
}

func TestWorkerPoolSetting(t *testing.T) {
	ctx := t.Context()
	org := "org_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	project := workspace.ProjectScope(org, "wsp_one", "prj_one")
	defs := workspace.NewDefinitions()
	pools := poolLookup{}
	require.NoError(t, RegisterSettings(defs, pools))
	store := workspacetest.NewStore()
	resolver, err := workspace.NewSettingResolver(store, defs, store)
	require.NoError(t, err)

	for _, scope := range []workspace.Scope{workspace.OrganizationScope(org), workspace.WorkspaceScope(org, "wsp_one"), project} {
		def, err := defs.ForScope(scope, SettingWorkerPool)
		require.NoError(t, err)
		require.Equal(t, runner.PermissionWorkerPoolManage, def.Permission)
		pool, err := runner.NewWorkerPool(runner.CreateWorkerPoolInput{OrganizationID: org, DisplayName: string(scope.Level()), SandboxProvider: "boat"})
		require.NoError(t, err)
		pools[pool.ID()] = pool
		value, err := json.Marshal(pool.ID())
		require.NoError(t, err)
		require.NoError(t, def.ValidateValue(ctx, scope, value))
		setting, err := workspace.NewSetting(workspace.NewSettingProps{Scope: scope, Key: SettingWorkerPool, Value: value})
		require.NoError(t, err)
		require.NoError(t, store.InsertSetting(ctx, setting))
		resolved, err := resolver.ResolveSetting(ctx, project, SettingWorkerPool)
		require.NoError(t, err)
		require.JSONEq(t, string(value), string(resolved.Value))
		require.Equal(t, scope.Level(), resolved.Level)
		require.ErrorIs(t, def.ValidateValue(ctx, workspace.OrganizationScope("another"), value), workspace.ErrInvalid)
		pool.Archive()
		require.ErrorIs(t, def.ValidateValue(ctx, scope, value), workspace.ErrInvalid)
	}
	def, _ := defs.Lookup(SettingWorkerPool)
	for _, raw := range []string{"null", "42", `"west"`, `"` + id.New("wpl") + `"`} {
		require.ErrorIs(t, def.ValidateValue(ctx, project, json.RawMessage(raw)), workspace.ErrInvalid)
	}
}
