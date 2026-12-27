package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// fakeSandboxes holds one sandbox per Session, whose ID is "vm-" and the
// Session's. It refuses once to delete each of those in stuck.
type fakeSandboxes struct {
	sandbox.Provider
	mu       sync.Mutex
	sessions []string
	stuck    []string
}

func (f *fakeSandboxes) left() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sessions)
}

func (f *fakeSandboxes) List(context.Context) ([]sandbox.Instance, error) {
	var instances []sandbox.Instance
	for _, session := range f.left() {
		instances = append(instances, sandbox.Instance{ID: "vm-" + session, SessionID: session})
	}
	return instances, nil
}

func (f *fakeSandboxes) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := slices.Index(f.stuck, id); i >= 0 {
		f.stuck = slices.Delete(f.stuck, i, i+1)
		return errors.New("try again")
	}
	f.sessions = slices.DeleteFunc(f.sessions, func(session string) bool { return "vm-"+session == id })
	return nil
}

// fakeStatuses answers like the control plane, after failing once with err.
type fakeStatuses struct {
	status map[string]string
	err    error
}

func (f *fakeStatuses) Statuses(_ context.Context, ids []string) ([]w.WorkerStatus, error) {
	if err := f.err; err != nil {
		f.err = nil
		return nil, err
	}
	if len(ids) == 0 || len(ids) > 100 {
		return nil, fmt.Errorf("the control plane refuses %d Sessions", len(ids))
	}
	var statuses []w.WorkerStatus
	for _, id := range ids {
		if status, known := f.status[id]; known {
			statuses = append(statuses, w.WorkerStatus{ID: id, Status: status})
		}
	}
	return statuses, nil
}

// startReaping runs a worker that holds the Session "held".
func startReaping(t *testing.T, sandboxes sandbox.Provider, statuses SessionStatuses) {
	logger := loggingtest.NewRecorder()
	sessions := NewSessions(SessionOptions{Logger: logger, Max: 1}) // "held" takes the only slot
	sessions.active["held"] = &Run{}
	k := New(Options{
		Credentials:     newFakeCredentials(true),
		ControlPlane:    &fakeControlPlane{},
		Logger:          logger,
		Keys:            fileKeys(),
		Sessions:        sessions,
		Sandboxes:       sandboxes,
		SessionStatuses: statuses,
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- k.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
}

func TestTheWorkerDeletesOnlySandboxesOfEndedSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sandboxes := &fakeSandboxes{
			sessions: []string{"succeeded", "failed", "cancelled", "provisioning", "running", "waiting", "unknown", "held"},
			stuck:    []string{"vm-cancelled"},
		}
		statuses := &fakeStatuses{status: map[string]string{
			"succeeded": "succeeded", "failed": "failed", "cancelled": "cancelled",
			"provisioning": "provisioning", "running": "running", "waiting": "waiting",
			"held": "failed",
		}}
		startReaping(t, sandboxes, statuses)
		synctest.Wait()
		kept := []string{"provisioning", "running", "waiting", "unknown", "held"}
		assert.ElementsMatch(t, append([]string{"cancelled"}, kept...), sandboxes.left(), "one that cannot be deleted does not keep the others")

		time.Sleep(reapInterval)
		synctest.Wait()
		assert.ElementsMatch(t, kept, sandboxes.left())
	})
}

func TestReapingGoesOnAfterAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sandboxes := &fakeSandboxes{}
		statuses := &fakeStatuses{status: map[string]string{}, err: errors.New("connection refused")}
		for i := range 250 { // more than one query can ask about
			id := fmt.Sprintf("ses_%d", i)
			sandboxes.sessions = append(sandboxes.sessions, id)
			statuses.status[id] = "failed"
		}
		startReaping(t, sandboxes, statuses)
		synctest.Wait()
		assert.Len(t, sandboxes.left(), 250)

		time.Sleep(reapInterval)
		synctest.Wait()
		assert.Empty(t, sandboxes.left())
	})
}

// A removed sandbox key is forgotten once the reaper says that nothing is left.
func TestTheReaperSaysWhenNoSandboxIsLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var clean atomic.Int32
		r := &reaper{
			sandboxes: &fakeSandboxes{
				sessions: []string{"failed", "unknown"},
				stuck:    []string{"vm-failed"},
			},
			ready:            func() bool { return true },
			clean:            func() { clean.Add(1) },
			statuses:         &fakeStatuses{status: map[string]string{"failed": "failed"}},
			activeSessionIDs: func() []string { return nil },
			logger:           loggingtest.NewRecorder(),
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go r.run(ctx)
		synctest.Wait()
		assert.Zero(t, clean.Load())
		time.Sleep(reapInterval)
		synctest.Wait()
		assert.EqualValues(t, 1, clean.Load(), "the unknown Session's sandbox is not this pool's")
	})
}
