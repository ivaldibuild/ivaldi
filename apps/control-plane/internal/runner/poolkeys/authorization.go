package poolkeys

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// authorized asks the authorizer before each operation and passes its decision
// to next in the context.
//
// Setting a key asks twice: worker_pool.manage on the Organization, and
// secret_store.manage on the Workspace of the store the key is in. That
// includes changing only where a model credential's key is sent; otherwise
// someone who manages only pools could have it sent to a server of their own.
type authorized struct {
	next   runner.WorkerPoolKeyService
	authz  authorization.Authorizer
	stores runner.KeyStores
}

var _ runner.WorkerPoolKeyService = (*authorized)(nil)

func (a *authorized) allow(ctx context.Context, actor identity.Actor, permission, org, resourceID, action string, proposal any) (context.Context, error) {
	d, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor:          actor,
		Permission:     permission,
		OrganizationID: org,
		ResourceID:     resourceID,
		Action:         action,
		Proposal:       proposal,
	})
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

// set authorizes setting a key at a location. The pool's permission comes
// first, so that a caller without it learns nothing about stores.
func (a *authorized) set(ctx context.Context, actor identity.Actor, org string, to runner.KeyLocation) (context.Context, error) {
	allowed, err := a.allow(ctx, actor, runner.PermissionWorkerPoolManage, org, org, runner.ActionWorkerPoolSetKey, to)
	if err != nil {
		return nil, err
	}
	stores, err := a.stores.KeyStores(ctx, org, []string{to.SecretStoreID})
	if err != nil {
		return nil, err
	}
	store, ok := stores[to.SecretStoreID]
	if !ok {
		return nil, runner.ErrStoreNotFound
	}
	if _, err := a.allow(ctx, actor, runner.PermissionSecretStoreManage, org, store.WorkspaceID, runner.ActionWorkerPoolSetKey, to); err != nil {
		return nil, err
	}
	return allowed, nil
}

func (a *authorized) ListWorkerPoolKeys(ctx context.Context, actor identity.Actor, org, poolID string) ([]runner.PoolKeyDetails, error) {
	if _, err := a.allow(ctx, actor, runner.PermissionWorkerPoolRead, org, org, runner.ActionWorkerPoolListKeys, nil); err != nil {
		return nil, err
	}
	return a.next.ListWorkerPoolKeys(ctx, actor, org, poolID)
}

func (a *authorized) CreateWorkerPoolKey(ctx context.Context, actor identity.Actor, in runner.SetWorkerPoolKeyInput) (*runner.PoolKeyDetails, error) {
	ctx, err := a.set(ctx, actor, in.OrganizationID, in.KeyLocation)
	if err != nil {
		return nil, err
	}
	return a.next.CreateWorkerPoolKey(ctx, actor, in)
}

func (a *authorized) UpdateWorkerPoolKey(ctx context.Context, actor identity.Actor, org, poolID, keyID string, to runner.KeyLocation) (*runner.PoolKeyDetails, error) {
	ctx, err := a.set(ctx, actor, org, to)
	if err != nil {
		return nil, err
	}
	return a.next.UpdateWorkerPoolKey(ctx, actor, org, poolID, keyID, to)
}

func (a *authorized) RemoveWorkerPoolKey(ctx context.Context, actor identity.Actor, org, poolID, keyID string) error {
	ctx, err := a.allow(ctx, actor, runner.PermissionWorkerPoolManage, org, org, runner.ActionWorkerPoolRemoveKey, keyID)
	if err != nil {
		return err
	}
	return a.next.RemoveWorkerPoolKey(ctx, actor, org, poolID, keyID)
}
