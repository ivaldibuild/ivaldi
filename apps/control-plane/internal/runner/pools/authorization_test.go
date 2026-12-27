package pools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

type deny struct{ request authorization.Request }

func (d *deny) Authorize(_ context.Context, req authorization.Request) (authorization.Decision, error) {
	d.request = req
	return authorization.Decision{Outcome: authorization.OutcomeDeny}, nil
}

func TestWorkerPoolPermissions(t *testing.T) {
	ctx := t.Context()
	org, pool := "org_one", "wpl_one"
	actor := identity.Actor{Kind: identity.ActorUser, PrincipalID: "prn_one"}
	authz := &deny{}
	svc := &authorized{authz: authz}
	for _, tc := range []struct {
		action, permission string
		call               func() error
	}{
		{"worker_pool.create", "worker_pool.manage", func() error {
			_, err := svc.CreateWorkerPool(ctx, actor, runner.CreateWorkerPoolInput{OrganizationID: org})
			return err
		}},
		{"worker_pool.list", "worker_pool.read", func() error {
			_, err := svc.ListWorkerPools(ctx, actor, runner.ListWorkerPoolsQuery{OrganizationID: org})
			return err
		}},
		{"worker_pool.read", "worker_pool.read", func() error { _, err := svc.GetWorkerPool(ctx, actor, org, pool); return err }},
		{"worker_pool.list_workers", "worker_pool.read", func() error { _, err := svc.ListWorkers(ctx, actor, org, pool); return err }},
		{"worker_pool.update", "worker_pool.manage", func() error { _, err := svc.UpdateWorkerPool(ctx, actor, org, pool, "West"); return err }},
		{"worker_pool.archive", "worker_pool.manage", func() error { _, err := svc.ArchiveWorkerPool(ctx, actor, org, pool); return err }},
		{"worker_pool.restore", "worker_pool.manage", func() error { _, err := svc.RestoreWorkerPool(ctx, actor, org, pool); return err }},
	} {
		t.Run(tc.action, func(t *testing.T) {
			require.ErrorIs(t, tc.call(), authorization.ErrDenied)
			require.Equal(t, org, authz.request.OrganizationID)
			require.Equal(t, org, authz.request.ResourceID)
			require.Equal(t, actor, authz.request.Actor)
			require.Equal(t, tc.permission, authz.request.Permission)
			require.Equal(t, tc.action, authz.request.Action)
		})
	}
}
