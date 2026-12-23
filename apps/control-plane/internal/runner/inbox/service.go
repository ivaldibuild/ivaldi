// Package inbox serves the worker side of the runner channel (ADR 0020).
package inbox

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

const maxWait = 25 * time.Second

var errNotWorker = errors.New("an active worker credential is required")

type Workloads interface {
	Get(ctx context.Context, organizationID, principalID string) (*iam.Workload, error)
}

type waitSet map[chan struct{}]struct{}

type Service struct {
	renew     func(context.Context, runner.Recipient, *[]string) error
	store     runner.InboxStore
	workloads Workloads
	interval  time.Duration
	stopped   chan struct{}
	mu        sync.Mutex
	waiters   map[string]waitSet
}

func NewService(store runner.InboxStore, workloads Workloads, interval time.Duration) *Service {
	return &Service{
		store: store, workloads: workloads, interval: interval,
		stopped: make(chan struct{}), waiters: make(map[string]waitSet),
	}
}

// Pool archival suspends all of its workers in the same transaction.
func (s *Service) worker(ctx context.Context, caller identity.Caller) (runner.Recipient, error) {
	if caller.Actor.Kind != identity.ActorWorkload || caller.OrganizationID == "" {
		return runner.Recipient{}, errNotWorker
	}
	w, err := s.workloads.Get(ctx, caller.OrganizationID, caller.Actor.PrincipalID)
	if errors.Is(err, iam.ErrNotFound) {
		return runner.Recipient{}, errNotWorker
	}
	if err != nil {
		return runner.Recipient{}, err
	}
	if !w.Active() || w.Component() != iam.ComponentWorker {
		return runner.Recipient{}, errNotWorker
	}
	return runner.Recipient{OrganizationID: caller.OrganizationID, PrincipalID: w.ID()}, nil
}

func (s *Service) Heartbeat(ctx context.Context, caller identity.Caller, h runner.Heartbeat) error {
	to, err := s.worker(ctx, caller)
	if err != nil {
		return err
	}
	if err := s.store.RecordHeartbeat(ctx, to, h); err != nil {
		return err
	}
	// Release the inbox lock before acquiring Session locks. Steering takes
	// these locks in the opposite order.
	if s.renew != nil {
		return s.renew(ctx, to, h.ActiveSessionIDs)
	}
	return nil
}

// SetLeaseRenewer connects orchestration at startup before serving traffic.
func (s *Service) SetLeaseRenewer(renew func(context.Context, runner.Recipient, *[]string) error) {
	s.renew = renew
}

func (s *Service) Poll(ctx context.Context, caller identity.Caller, after int64, wait time.Duration) ([]runner.Message, error) {
	to, err := s.worker(ctx, caller)
	if err != nil {
		return nil, err
	}
	if wait == 0 {
		return s.store.Read(ctx, to, after)
	}

	// Subscribe before the first read. A commit during a query leaves a
	// buffered wake-up, even if this poll has not started waiting yet.
	wake, remove := s.subscribe(to.PrincipalID)
	defer remove()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		messages, err := s.store.Read(ctx, to, after)
		if err != nil || len(messages) > 0 {
			return messages, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.stopped:
			return messages, nil
		case <-timer.C:
			// Check once more in case a notification was lost.
			return s.store.Read(ctx, to, after)
		case <-wake:
		}
	}
}

func (s *Service) subscribe(principal string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.waiters[principal] == nil {
		s.waiters[principal] = make(waitSet)
	}
	s.waiters[principal][ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.waiters[principal], ch)
		if len(s.waiters[principal]) == 0 {
			delete(s.waiters, principal)
		}
	}
}

func (s *Service) Wake(principal string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	signal(s.waiters[principal])
}

func (s *Service) WakeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, waiting := range s.waiters {
		signal(waiting)
	}
}

// One pending signal suffices because each read checks all available work.
func signal(waiting waitSet) {
	for ch := range waiting {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Run removes expired work even for offline workers and releases long polls
// when serve shuts down.
func (s *Service) Run(ctx context.Context, logger logging.Logger) error {
	defer close(s.stopped)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.store.DeleteExpired(ctx); err != nil && ctx.Err() == nil {
				logger.Warn("delete expired runner messages", logging.F("error", err))
			}
		}
	}
}
