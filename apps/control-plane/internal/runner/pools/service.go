// Package pools serves Organization-level Worker Pool operations.
package pools

import (
	"context"
	"errors"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type service struct {
	pools   runner.WorkerPoolRepository
	workers runner.WorkerReader
	revoker runner.WorkerRevoker
	w       change.Writer
}

func NewService(repo runner.WorkerPoolRepository, workers runner.WorkerReader, revoker runner.WorkerRevoker, authz authorization.Authorizer, w change.Writer) (runner.WorkerPoolService, error) {
	if repo == nil || workers == nil || revoker == nil || authz == nil {
		return nil, errors.New("worker pools: repository, worker reader, worker revoker and authorizer are required")
	}
	if err := w.Check(); err != nil {
		return nil, err
	}
	return &authorized{next: &service{repo, workers, revoker, w}, authz: authz}, nil
}

func (s *service) CreateWorkerPool(ctx context.Context, actor identity.Actor, in runner.CreateWorkerPoolInput) (*runner.WorkerPool, error) {
	p, err := runner.NewWorkerPool(in)
	if err != nil {
		return nil, err
	}
	err = s.w.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.pools.CreateWorkerPool(ctx, p); err != nil {
			return err
		}
		if err := s.w.Events(ctx, runner.AggregateWorkerPool, p.ID(), p); err != nil {
			return err
		}
		return s.w.AuditRecord(ctx, audit.Event{
			Type: runner.EventWorkerPoolCreated, OrganizationID: p.OrganizationID(),
			ResourceID: p.ID(), Actor: actor, After: p.Snapshot(),
		})
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *service) GetWorkerPool(ctx context.Context, _ identity.Actor, org, poolID string) (*runner.WorkerPool, error) {
	return s.pools.GetWorkerPool(ctx, org, poolID)
}

func (s *service) ListWorkers(ctx context.Context, _ identity.Actor, org, poolID string) ([]runner.Worker, error) {
	if _, err := s.pools.GetWorkerPool(ctx, org, poolID); err != nil {
		return nil, err
	}
	return s.workers.PoolWorkers(ctx, org, poolID)
}

func (s *service) ListModels(ctx context.Context, _ identity.Actor, org, poolID string) ([]runner.CredentialModels, error) {
	if _, err := s.pools.GetWorkerPool(ctx, org, poolID); err != nil {
		return nil, err
	}
	return s.workers.PoolModels(ctx, org, poolID)
}

func (s *service) ListWorkerPools(ctx context.Context, _ identity.Actor, q runner.ListWorkerPoolsQuery) (*pagination.Result[*runner.WorkerPool], error) {
	return s.pools.ListWorkerPools(ctx, q)
}

func (s *service) UpdateWorkerPool(ctx context.Context, actor identity.Actor, org, poolID, name string) (*runner.WorkerPool, error) {
	return s.modify(ctx, actor, org, poolID, runner.EventWorkerPoolUpdated, func(_ context.Context, p *runner.WorkerPool) error {
		if !p.Archived() && p.DisplayName() == name {
			return change.ErrUnchanged
		}
		return p.Rename(name)
	})
}

func (s *service) ArchiveWorkerPool(ctx context.Context, actor identity.Actor, org, poolID string) (*runner.WorkerPool, error) {
	return s.modify(ctx, actor, org, poolID, runner.EventWorkerPoolArchived, func(ctx context.Context, p *runner.WorkerPool) error {
		if p.Archived() {
			return change.ErrUnchanged
		}
		p.Archive()
		return s.revoker.RevokeWorkers(ctx, org, poolID)
	})
}

func (s *service) RestoreWorkerPool(ctx context.Context, actor identity.Actor, org, poolID string) (*runner.WorkerPool, error) {
	return s.modify(ctx, actor, org, poolID, runner.EventWorkerPoolRestored, func(_ context.Context, p *runner.WorkerPool) error {
		if !p.Archived() {
			return change.ErrUnchanged
		}
		p.Restore()
		return nil
	})
}

func (s *service) modify(ctx context.Context, actor identity.Actor, org, poolID, event string, apply func(context.Context, *runner.WorkerPool) error) (*runner.WorkerPool, error) {
	return change.Run(ctx, s.w, actor, change.Spec[*runner.WorkerPool]{
		AggregateType: runner.AggregateWorkerPool,
		AggregateID:   func(p *runner.WorkerPool) string { return p.ID() },
		Load: func(ctx context.Context) (*runner.WorkerPool, error) {
			return s.pools.GetWorkerPoolForUpdate(ctx, org, poolID)
		},
		Apply:    apply,
		Save:     s.pools.UpdateWorkerPool,
		Snapshot: func(p *runner.WorkerPool) any { return p.Snapshot() },
		Event: func(p *runner.WorkerPool) audit.Event {
			return audit.Event{Type: event, OrganizationID: org, ResourceID: p.ID()}
		},
	})
}
