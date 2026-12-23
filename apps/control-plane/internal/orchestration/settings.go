package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

const SettingDefaultSandboxProfile = "orchestration.default_sandbox_profile"

type SettingProfiles interface {
	Profile(ctx context.Context, org, id string, lock bool) (*SandboxProfile, error)
}

func RegisterProfileSetting(defs *workspace.Definitions, profiles SettingProfiles) error {
	return defs.Register(workspace.Definition{
		Key: SettingDefaultSandboxProfile, Description: "Default Sandbox Profile for new Sessions", Levels: []workspace.Level{workspace.LevelProject}, Permission: PermissionSandboxProfileManage,
		Validate: func(ctx context.Context, scope workspace.Scope, value json.RawMessage) error {
			var profileID string
			if json.Unmarshal(value, &profileID) != nil || !id.Valid(SandboxProfile{}.Prefix(), profileID) {
				return fmt.Errorf("%w: expected a Sandbox Profile ID", workspace.ErrInvalid)
			}
			p, err := profiles.Profile(ctx, scope.OrganizationID, profileID, false)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			if p == nil || p.ProjectID != scope.ProjectID || p.ArchivedAt != nil {
				return fmt.Errorf("%w: expected an active Sandbox Profile in this Project", workspace.ErrInvalid)
			}
			return nil
		},
	})
}

const SettingWorkerPool = "orchestration.worker_pool"

type SettingWorkerPools interface {
	GetWorkerPool(ctx context.Context, organizationID, poolID string) (*runner.WorkerPool, error)
}

// RegisterSettings lets a Project select an active Worker Pool or inherit
// its Workspace's or Organization's choice.
func RegisterSettings(defs *workspace.Definitions, pools SettingWorkerPools) error {
	if defs == nil || pools == nil {
		return errors.New("orchestration settings: definitions and worker pools are required")
	}
	return defs.Register(workspace.Definition{
		Key:         SettingWorkerPool,
		Description: "The Worker Pool that runs the Project's Sessions",
		Levels:      []workspace.Level{workspace.LevelOrganization, workspace.LevelWorkspace, workspace.LevelProject},
		Permission:  runner.PermissionWorkerPoolManage,
		Validate: func(ctx context.Context, scope workspace.Scope, value json.RawMessage) error {
			var poolID string
			if err := json.Unmarshal(value, &poolID); err != nil || !id.Valid(runner.WorkerPool{}.Prefix(), poolID) {
				return fmt.Errorf("%w: expected a Worker Pool ID", workspace.ErrInvalid)
			}
			pool, err := pools.GetWorkerPool(ctx, scope.OrganizationID, poolID)
			if errors.Is(err, runner.ErrNotFound) {
				return fmt.Errorf("%w: Worker Pool does not exist", workspace.ErrInvalid)
			}
			if err != nil {
				return fmt.Errorf("look up worker pool: %w", err)
			}
			if pool.Archived() {
				return fmt.Errorf("%w: Worker Pool is archived", workspace.ErrInvalid)
			}
			return nil
		},
	})
}
