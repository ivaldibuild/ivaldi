// Package poolkeys serves the keys that a Worker Pool's workers read from
// Secret Stores.
package poolkeys

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

type service struct {
	keys   runner.WorkerPoolKeyRepository
	pools  runner.WorkerPoolRepository
	stores runner.KeyStores
	w      change.Writer
}

func NewService(keys runner.WorkerPoolKeyRepository, pools runner.WorkerPoolRepository, stores runner.KeyStores, authz authorization.Authorizer, w change.Writer) (runner.WorkerPoolKeyService, error) {
	if keys == nil || pools == nil || stores == nil || authz == nil {
		return nil, errors.New("worker pool keys: key and pool repositories, secret stores and authorizer are required")
	}
	if err := w.Check(); err != nil {
		return nil, fmt.Errorf("worker pool keys: %w", err)
	}
	s := &service{keys: keys, pools: pools, stores: stores, w: w}
	return &authorized{next: s, authz: authz, stores: stores}, nil
}

func (s *service) ListWorkerPoolKeys(ctx context.Context, _ identity.Actor, org, poolID string) (*runner.PoolKeyList, error) {
	if _, err := s.pools.GetWorkerPool(ctx, org, poolID); err != nil {
		return nil, err
	}
	keys, err := s.keys.ListWorkerPoolKeys(ctx, org, poolID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, k.Location().SecretStoreID)
	}
	stores, err := s.stores.KeyStores(ctx, org, ids)
	if err != nil {
		return nil, err
	}
	list := &runner.PoolKeyList{Revision: runner.KeysRevision(keys)}
	for _, k := range keys {
		list.Keys = append(list.Keys, runner.PoolKeyDetails{
			WorkerPoolKeySnapshot: k.Snapshot(),
			SecretStore:           stores[k.Location().SecretStoreID],
		})
	}
	return list, nil
}

func (s *service) CreateWorkerPoolKey(ctx context.Context, actor identity.Actor, in runner.SetWorkerPoolKeyInput) (*runner.PoolKeyDetails, error) {
	key, err := runner.NewWorkerPoolKey(in)
	if err != nil {
		return nil, err
	}
	var store runner.KeyStore
	err = s.w.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.lockPool(ctx, in.OrganizationID, in.WorkerPoolID); err != nil {
			return err
		}
		existing, err := s.keys.ListWorkerPoolKeys(ctx, in.OrganizationID, in.WorkerPoolID)
		if err != nil {
			return err
		}
		if err := runner.CheckRoomFor(key, existing); err != nil {
			return err
		}
		if store, err = s.usableStore(ctx, in.OrganizationID, in.SecretStoreID); err != nil {
			return err
		}
		if err := s.keys.CreateWorkerPoolKey(ctx, key); err != nil {
			return err
		}
		return s.record(ctx, actor, runner.EventWorkerPoolKeyCreated, key, nil, key.Snapshot())
	})
	if err != nil {
		return nil, err
	}
	return &runner.PoolKeyDetails{WorkerPoolKeySnapshot: key.Snapshot(), SecretStore: store}, nil
}

func (s *service) UpdateWorkerPoolKey(ctx context.Context, actor identity.Actor, org, poolID, keyID string, to runner.KeyLocation) (*runner.PoolKeyDetails, error) {
	var details runner.PoolKeyDetails
	err := s.w.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.lockPool(ctx, org, poolID); err != nil {
			return err
		}
		key, err := s.keys.GetWorkerPoolKey(ctx, org, poolID, keyID)
		if err != nil {
			return err
		}
		before := key.Snapshot()
		changed, err := key.Move(to)
		if err != nil {
			return err
		}
		store, err := s.usableStore(ctx, org, to.SecretStoreID)
		if err != nil {
			return err
		}
		details = runner.PoolKeyDetails{WorkerPoolKeySnapshot: key.Snapshot(), SecretStore: store}
		if !changed {
			return nil
		}
		if err := s.keys.UpdateWorkerPoolKey(ctx, key); err != nil {
			return err
		}
		return s.record(ctx, actor, runner.EventWorkerPoolKeyUpdated, key, before, key.Snapshot())
	})
	if err != nil {
		return nil, err
	}
	return &details, nil
}

func (s *service) RemoveWorkerPoolKey(ctx context.Context, actor identity.Actor, org, poolID, keyID string) error {
	return s.w.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.pools.GetWorkerPoolForUpdate(ctx, org, poolID); err != nil {
			return err
		}
		key, err := s.keys.GetWorkerPoolKey(ctx, org, poolID, keyID)
		if err != nil {
			return err
		}
		key.Remove()
		if err := s.keys.DeleteWorkerPoolKey(ctx, key); err != nil {
			return err
		}
		return s.record(ctx, actor, runner.EventWorkerPoolKeyRemoved, key, key.Snapshot(), nil)
	})
}

// lockPool makes changes to one pool's keys wait for each other.
func (s *service) lockPool(ctx context.Context, org, poolID string) error {
	pool, err := s.pools.GetWorkerPoolForUpdate(ctx, org, poolID)
	if err != nil {
		return err
	}
	if pool.Archived() {
		return runner.ErrArchived
	}
	return nil
}

// usableStore holds the store until the transaction ends, because archiving it
// looks for the pools that use it.
func (s *service) usableStore(ctx context.Context, org, storeID string) (runner.KeyStore, error) {
	store, err := s.stores.KeyStoreForShare(ctx, org, storeID)
	if err != nil {
		return store, err
	}
	if store.Unusable != "" {
		return store, fmt.Errorf("%w: %s", runner.ErrStoreNotForKeys, store.Unusable)
	}
	return store, nil
}

// record writes the key's events and an audit record on its pool.
func (s *service) record(ctx context.Context, actor identity.Actor, event string, key *runner.WorkerPoolKey, before, after any) error {
	if err := s.w.Events(ctx, runner.AggregateWorkerPoolKey, key.ID(), key); err != nil {
		return err
	}
	return s.w.AuditRecord(ctx, audit.Event{
		Type:           event,
		OrganizationID: key.OrganizationID(),
		ResourceID:     key.WorkerPoolID(),
		Actor:          actor,
		Before:         before,
		After:          after,
	})
}
