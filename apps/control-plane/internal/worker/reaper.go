package worker

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	reapInterval = 5 * time.Minute
	// maxStatusIDs is how many Sessions the control plane accepts in one query.
	maxStatusIDs = 100
)

// SessionStatuses reports the status of those of the given Sessions that
// belong to this worker's pool. Client implements it.
type SessionStatuses interface {
	Statuses(ctx context.Context, ids []string) ([]w.WorkerStatus, error)
}

// reaper deletes the sandboxes that a worker of this pool left behind, such as
// one that died. The control plane ends the Sessions of a lost worker, so a
// sandbox is left behind once its Session has ended.
type reaper struct {
	sandboxes        sandbox.Provider
	ready            func() bool // whether the provider can be called
	clean            func()      // called when no Session of this pool has a sandbox left
	statuses         SessionStatuses
	activeSessionIDs func() []string
	logger           logging.Logger
}

// run reaps now and then at every interval, until ctx ends.
func (r *reaper) run(ctx context.Context) {
	for {
		if !r.ready() {
			if !sleep(ctx, retryCap) {
				return
			}
			continue
		}
		// A provider that never answers must not stop later attempts.
		attempt, cancel := context.WithTimeout(ctx, reapInterval)
		left, err := r.reap(attempt)
		cancel()
		if err == nil && left == 0 {
			r.clean()
		}
		if err != nil && ctx.Err() == nil {
			r.logger.Warn("could not look for sandboxes left behind", logging.F("error", err), logging.F("retry_in", reapInterval))
		}
		if !sleep(ctx, reapInterval) {
			return
		}
	}
}

// reap returns how many sandboxes of this pool's Sessions are left, running
// ones included.
func (r *reaper) reap(ctx context.Context) (left int, err error) {
	instances, err := r.sandboxes.List(ctx)
	if err != nil {
		return 0, err
	}
	bySession := make(map[string][]sandbox.Instance)
	for _, instance := range instances {
		bySession[instance.SessionID] = append(bySession[instance.SessionID], instance)
	}
	// A Session that runs here deletes its own sandbox, after saving its work.
	for _, id := range r.activeSessionIDs() {
		left++
		delete(bySession, id)
	}
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(bySession)), maxStatusIDs) {
		statuses, err := r.statuses.Statuses(ctx, ids)
		if err != nil {
			return left, fmt.Errorf("read the Sessions' statuses: %w", err)
		}
		// The control plane leaves out Sessions it does not know in this pool.
		// Their sandboxes stay: they may be another pool's or another Ivaldi's.
		for _, session := range statuses {
			for _, instance := range bySession[session.ID] {
				if !session.Ended() || !r.delete(ctx, instance) {
					left++
				}
			}
		}
	}
	return left, nil
}

// delete reports whether the sandbox was deleted.
func (r *reaper) delete(ctx context.Context, instance sandbox.Instance) bool {
	fields := []logging.Field{logging.F("sandbox_id", instance.ID), logging.F("session_id", instance.SessionID)}
	if err := r.sandboxes.Delete(ctx, instance.ID); err != nil {
		r.logger.Warn("could not delete the sandbox of an ended Session", append(fields, logging.F("error", err))...)
		return false
	}
	r.logger.Info("deleted the sandbox of an ended Session", fields...)
	return true
}
