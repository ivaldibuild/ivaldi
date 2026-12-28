package pools

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// authorized asks the authorizer before each operation and passes its
// decision to next in the context. It implements the whole interface, so a
// new operation does not compile until it says how it is authorized.
//
// A Worker Pool belongs to the Organization rather than a Workspace, so every
// check is on the Organization: reading needs worker_pool.read, and creating,
// changing, archiving, and restoring need worker_pool.manage.
type authorized struct {
	next  runner.WorkerPoolService
	authz authorization.Authorizer
}

var _ runner.WorkerPoolService = (*authorized)(nil)

func (a *authorized) allow(ctx context.Context, req authorization.Request) (context.Context, error) {
	d, err := authorization.Require(ctx, a.authz, req)
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

func (a *authorized) read(ctx context.Context, actor identity.Actor, organizationID, action string) error {
	_, err := a.allow(ctx, authorization.Request{
		Actor: actor, Permission: runner.PermissionWorkerPoolRead, OrganizationID: organizationID,
		ResourceID: organizationID, Action: action,
	})
	return err
}

func (a *authorized) manage(ctx context.Context, actor identity.Actor, organizationID, action string, proposal any) (context.Context, error) {
	return a.allow(ctx, authorization.Request{
		Actor: actor, Permission: runner.PermissionWorkerPoolManage, OrganizationID: organizationID,
		ResourceID: organizationID, Action: action, Proposal: proposal,
	})
}

func (a *authorized) CreateWorkerPool(ctx context.Context, actor identity.Actor, in runner.CreateWorkerPoolInput) (*runner.WorkerPool, error) {
	ctx, err := a.manage(ctx, actor, in.OrganizationID, runner.ActionWorkerPoolCreate, in)
	if err != nil {
		return nil, err
	}
	return a.next.CreateWorkerPool(ctx, actor, in)
}

func (a *authorized) GetWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*runner.WorkerPool, error) {
	if err := a.read(ctx, actor, organizationID, runner.ActionWorkerPoolRead); err != nil {
		return nil, err
	}
	return a.next.GetWorkerPool(ctx, actor, organizationID, poolID)
}

func (a *authorized) ListWorkerPools(ctx context.Context, actor identity.Actor, query runner.ListWorkerPoolsQuery) (*pagination.Result[*runner.WorkerPool], error) {
	if err := a.read(ctx, actor, query.OrganizationID, runner.ActionWorkerPoolList); err != nil {
		return nil, err
	}
	return a.next.ListWorkerPools(ctx, actor, query)
}

func (a *authorized) ListWorkers(ctx context.Context, actor identity.Actor, organizationID, poolID string) ([]runner.Worker, error) {
	if err := a.read(ctx, actor, organizationID, runner.ActionWorkerPoolListWorkers); err != nil {
		return nil, err
	}
	return a.next.ListWorkers(ctx, actor, organizationID, poolID)
}

func (a *authorized) ListModels(ctx context.Context, actor identity.Actor, organizationID, poolID string) ([]runner.CredentialModels, error) {
	if err := a.read(ctx, actor, organizationID, runner.ActionWorkerPoolListModels); err != nil {
		return nil, err
	}
	return a.next.ListModels(ctx, actor, organizationID, poolID)
}

func (a *authorized) UpdateWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID, name string) (*runner.WorkerPool, error) {
	ctx, err := a.manage(ctx, actor, organizationID, runner.ActionWorkerPoolUpdate, name)
	if err != nil {
		return nil, err
	}
	return a.next.UpdateWorkerPool(ctx, actor, organizationID, poolID, name)
}

func (a *authorized) ArchiveWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*runner.WorkerPool, error) {
	ctx, err := a.manage(ctx, actor, organizationID, runner.ActionWorkerPoolArchive, nil)
	if err != nil {
		return nil, err
	}
	return a.next.ArchiveWorkerPool(ctx, actor, organizationID, poolID)
}

func (a *authorized) RestoreWorkerPool(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*runner.WorkerPool, error) {
	ctx, err := a.manage(ctx, actor, organizationID, runner.ActionWorkerPoolRestore, nil)
	if err != nil {
		return nil, err
	}
	return a.next.RestoreWorkerPool(ctx, actor, organizationID, poolID)
}
