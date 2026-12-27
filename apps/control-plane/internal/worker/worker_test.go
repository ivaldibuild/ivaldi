package worker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/credential"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// fakeCredentials is enrolled until it is invalidated or told not to be.
type fakeCredentials struct {
	mu       sync.Mutex
	enrolled bool
	lost     chan string
}

func newFakeCredentials(enrolled bool) *fakeCredentials {
	return &fakeCredentials{enrolled: enrolled, lost: make(chan string, 1)}
}

func (f *fakeCredentials) set(enrolled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enrolled = enrolled
}

func (f *fakeCredentials) Enrol(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.enrolled {
		return credential.ErrNotEnrolled
	}
	return nil
}

func (f *fakeCredentials) Client() *http.Client { return nil }

func (f *fakeCredentials) Maintain(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	case <-f.lost:
		f.set(false)
		return credential.ErrCredentialLost
	}
}

func (f *fakeCredentials) Invalidate(reason string) { f.lost <- reason }

// fakeControlPlane holds messages until a poll acknowledges them, and
// answers errors while err is set.
type fakeControlPlane struct {
	controlplane.Client
	mu       sync.Mutex
	err      error
	pollErrs []error
	messages []w.Message
	beats    []w.Heartbeat
	afters   []int64
	revision string // of the pool's keys
}

func (f *fakeControlPlane) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeControlPlane) polls() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.afters...)
}

func (f *fakeControlPlane) heartbeats() []w.Heartbeat {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]w.Heartbeat(nil), f.beats...)
}

func (f *fakeControlPlane) Heartbeat(_ context.Context, h w.Heartbeat) (w.RunnerIntervals, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return w.RunnerIntervals{}, f.err
	}
	f.beats = append(f.beats, h)
	return w.RunnerIntervals{HeartbeatIntervalSeconds: 10, InboxWaitSeconds: 25, PoolKeysRevision: f.revision}, nil
}

func (f *fakeControlPlane) Poll(ctx context.Context, after int64, wait time.Duration) ([]w.Message, error) {
	f.mu.Lock()
	f.afters = append(f.afters, after)
	err := f.err
	if err == nil && len(f.pollErrs) > 0 {
		err, f.pollErrs = f.pollErrs[0], f.pollErrs[1:]
	}
	var out []w.Message
	for _, m := range f.messages {
		if m.Sequence > after {
			out = append(out, m)
		}
	}
	f.mu.Unlock()
	if err != nil || len(out) > 0 {
		return out, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(wait):
		return nil, nil
	}
}

type testHandler struct {
	handled []string
	err     error
}

func (*testHandler) Type() string      { return "test" }
func (*testHandler) Versions() []int32 { return []int32{1} }
func (h *testHandler) Handle(_ context.Context, m w.Message) error {
	h.handled = append(h.handled, m.ID)
	return h.err
}

func ready(k Worker) (int, string) {
	rec := httptest.NewRecorder()
	k.HealthHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ReadyPath, nil))
	return rec.Code, rec.Body.String()
}

// fileKeys are those of a worker with one model credential, in a file.
func fileKeys() *keys.Keys {
	return keys.New(keys.Options{Config: config.Worker{
		ModelCredentials: map[string]config.ModelCredential{"anthropic": {KeyFile: "key"}},
	}})
}

// start runs a worker in the test's bubble until the test ends.
func start(t *testing.T, creds credential.Credentials, cp controlplane.Client, handlers ...Handler) (Worker, *loggingtest.Recorder) {
	logs := loggingtest.NewRecorder()
	k := New(Options{Version: "1.2.3", Credentials: creds, ControlPlane: cp, Handlers: handlers, Logger: logs,
		Outbound: w.OutboundOpen, Keys: fileKeys()})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- k.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	return k, logs
}

func message(sequence int64, id, kind string, version int32) w.Message {
	return w.Message{ID: id, Sequence: sequence, Type: kind, ContractVersion: version}
}

func TestInboxHandlesMessagesInOrderAndMovesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cp := &fakeControlPlane{messages: []w.Message{
			message(3, "a", "test", 1), message(4, "b", "other", 1), message(5, "c", "test", 2), message(8, "d", "test", 1),
		}}
		handler := &testHandler{err: errors.New("broken")}
		k, _ := start(t, newFakeCredentials(true), cp, handler)
		synctest.Wait()

		assert.Equal(t, []string{"a", "d"}, handler.handled, "an unknown type or version is skipped, and an error does not stop the loop")
		assert.Equal(t, []int64{0, 8}, cp.polls())
		assert.Equal(t, w.Heartbeat{
			WorkerVersion: "1.2.3", Contracts: map[string][]int32{"test": {1}}, ActiveSessionIDs: &[]string{},
			Outbound: "open", ModelCredentials: &[]string{"anthropic"},
			PoolKeys: &w.PoolKeysReport{Keys: []w.PoolKeyStatus{
				{Purpose: w.PoolKeyModel, Name: "anthropic", Source: w.KeyFromFile, Ready: true},
			}},
		}, cp.heartbeats()[0])
		code, _ := ready(k)
		assert.Equal(t, http.StatusNoContent, code)

		time.Sleep(25 * time.Second)
		synctest.Wait()
		assert.Len(t, cp.heartbeats(), 3, "the heartbeat follows the interval in the response")
		assert.Equal(t, []int64{0, 8, 8}, cp.polls())
	})
}

func TestReadinessFollowsAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cp := &fakeControlPlane{err: errors.New("connection refused")}
		k, _ := start(t, newFakeCredentials(true), cp)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		assert.Empty(t, cp.polls(), "nothing is polled before the first heartbeat succeeds")
		code, body := ready(k)
		assert.Equal(t, http.StatusServiceUnavailable, code)
		assert.JSONEq(t, `{"unmet":["heartbeat","inbox"]}`, body)

		cp.fail(nil)
		time.Sleep(30 * time.Second)
		synctest.Wait()
		code, _ = ready(k)
		assert.Equal(t, http.StatusNoContent, code)

		cp.fail(errors.New("connection refused"))
		time.Sleep(time.Minute)
		synctest.Wait()
		_, body = ready(k)
		assert.JSONEq(t, `{"unmet":["heartbeat","inbox"]}`, body)

		cp.fail(nil)
		time.Sleep(retryCap)
		synctest.Wait()
		code, _ = ready(k)
		assert.Equal(t, http.StatusNoContent, code)
	})
}

func TestAnUnknownCursorStartsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cp := &fakeControlPlane{messages: []w.Message{message(9, "a", "test", 1)}}
		handler := &testHandler{}
		start(t, newFakeCredentials(true), cp, handler)
		synctest.Wait()
		cp.mu.Lock()
		cp.messages = []w.Message{message(1, "b", "test", 1)}
		cp.pollErrs = []error{&controlplane.StatusError{Status: http.StatusUnprocessableEntity, FromControlPlane: true}}
		cp.mu.Unlock()
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Equal(t, []string{"a", "b"}, handler.handled)
	})
}

func TestALostCredentialWaitsForANewToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		creds := newFakeCredentials(true)
		cp := &fakeControlPlane{}
		k, logs := start(t, creds, cp)
		synctest.Wait()

		cp.fail(&controlplane.StatusError{Status: http.StatusForbidden, FromControlPlane: true})
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		_, body := ready(k)
		assert.JSONEq(t, `{"unmet":["enrolled","heartbeat","inbox"]}`, body)
		waiting := 0
		for _, e := range logs.Entries() {
			if e.Message == "waiting for an enrolment token" {
				waiting++
			}
		}
		assert.Equal(t, 1, waiting)

		cp.fail(nil)
		creds.set(true)
		time.Sleep(enrolRetry)
		synctest.Wait()
		code, _ := ready(k)
		assert.Equal(t, http.StatusNoContent, code)
	})
}

func TestNewHandlersRefusesTwoForOneType(t *testing.T) {
	assert.Panics(t, func() { NewHandlers(&testHandler{}, &testHandler{}) })
	assert.Equal(t, map[string][]int32{}, NewHandlers().Contracts())
}
