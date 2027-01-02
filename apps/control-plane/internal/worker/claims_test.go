package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// sessionQueue answers the requests about Sessions beside a fakeControlPlane.
type sessionQueue struct {
	fakeControlPlane
	queued     []string
	claimed    []string
	finished   map[string]string // the reason, by Session
	down       bool
	afterClaim func() // runs once the claim is committed, before it is answered
}

func (q *sessionQueue) RoundTrip(r *http.Request) (*http.Response, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	answer := func(status int, data any) (*http.Response, error) {
		body, err := json.Marshal(map[string]any{"data": data})
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, err
	}
	if q.down {
		return answer(http.StatusServiceUnavailable, nil)
	}
	switch path.Base(r.URL.Path) {
	case "claim":
		if len(q.queued) == 0 {
			return answer(http.StatusOK, w.ClaimResult{})
		}
		id := q.queued[0]
		q.queued = q.queued[1:]
		q.claimed = append(q.claimed, id)
		if q.afterClaim != nil {
			q.afterClaim()
			q.mu.Unlock()
			time.Sleep(time.Second)
			q.mu.Lock()
		}
		return answer(http.StatusOK, w.ClaimResult{Session: &w.ClaimedSession{ID: id, Harness: "scripted"}})
	case "credentials":
		return answer(http.StatusOK, w.SessionCredentials{Token: "session-secret", ExpiresAt: time.Now().Add(time.Hour)})
	case "finish":
		var finish w.FinishSession
		if err := json.NewDecoder(r.Body).Decode(&finish); err != nil {
			return nil, err
		}
		q.finished[path.Base(path.Dir(r.URL.Path))] = finish.Reason
	}
	return answer(http.StatusOK, w.WorkerStatus{})
}

func (q *sessionQueue) send(sequence int64, id, kind, session string) {
	q.messages = append(q.messages, w.Message{ID: id, Sequence: sequence, Type: kind, ContractVersion: 1,
		Body: json.RawMessage(`{"session_id":"` + session + `"}`)})
}

func (q *sessionQueue) do(change func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	change()
}

// slowProvider never has a machine ready. Its Sessions wait for one.
type slowProvider struct{ sandbox.Provider }

func (slowProvider) Create(ctx context.Context, _ sandbox.Spec, _ ssh.PublicKey) (sandbox.Endpoint, error) {
	<-ctx.Done()
	return sandbox.Endpoint{}, ctx.Err()
}

// startSessions runs a worker with one slot until the returned function, which
// waits for its Sessions, is called.
func startSessions(t *testing.T, q *sessionQueue, workerKeys *keys.Keys) (stop func()) {
	q.finished = make(map[string]string)
	k := New(Options{
		Credentials:  newFakeCredentials(true),
		ControlPlane: q,
		Logger:       logging.Nop(),
		Keys:         workerKeys,
		Sessions: NewSessions(SessionOptions{
			Client:    Client{BaseURL: "https://ivaldi.example.com", HTTP: &http.Client{Transport: q}},
			Logger:    logging.Nop(),
			Harnesses: map[string]Harness{"scripted": scriptedHarness{}},
			Machines:  sandbox.Config{Provider: slowProvider{}},
			Proxy:     func(Input) (http.Handler, error) { return http.NotFoundHandler(), nil },
			Max:       1,
		}),
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- k.Run(ctx) }()
	stop = sync.OnceFunc(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	t.Cleanup(stop)
	return stop
}

func TestAWorkerClaimsWhatItHasRoomFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &sessionQueue{}
		stop := startSessions(t, q, fileKeys())
		synctest.Wait()
		first := q.heartbeats()[0]
		assert.Equal(t, map[string][]int32{"work_available": {1, 2}, "steer": {1}, "answer": {1, 2}, "stop": {1}}, first.Contracts)
		assert.Equal(t, int32(1), *first.FreeSlots)
		assert.Empty(t, *first.ActiveSessionIDs)

		q.do(func() {
			q.queued = []string{"ses_1", "ses_2"}
			q.send(1, "a", "work_available", "ses_1")
			q.send(2, "b", "work_available", "ses_2")
		})
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		beats := q.heartbeats()
		assert.Equal(t, []string{"ses_1"}, *beats[len(beats)-1].ActiveSessionIDs, "the heartbeat keeps the lease")
		assert.Zero(t, *beats[len(beats)-1].FreeSlots)
		assert.Equal(t, []string{"ses_1"}, q.claimed, "the only slot is taken")

		q.do(func() { q.send(3, "c", "stop", "ses_1") })
		time.Sleep(30 * time.Second)
		synctest.Wait()
		assert.Equal(t, []string{"ses_1", "ses_2"}, q.claimed, "a slot that frees up is used without another message")
		assert.Empty(t, q.finished, "the control plane already ended a stopped Session")

		stop()
		assert.Equal(t, map[string]string{"ses_2": "worker_stopped"}, q.finished)
	})
}

func TestAMessageMayOvertakeTheAnswerToItsClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &sessionQueue{queued: []string{"ses_1"}}
		q.afterClaim = func() { q.send(1, "a", "stop", "ses_1") }
		startSessions(t, q, fileKeys())
		time.Sleep(time.Minute)
		synctest.Wait()
		beats := q.heartbeats()
		assert.Equal(t, []string{"ses_1"}, q.claimed)
		assert.Empty(t, *beats[len(beats)-1].ActiveSessionIDs, "the stop reached the Session")
	})
}

func TestSessionsOutliveAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &sessionQueue{queued: []string{"ses_1"}}
		stop := startSessions(t, q, fileKeys())
		synctest.Wait()
		q.do(func() { q.down = true })
		go func() {
			time.Sleep(time.Minute)
			q.do(func() { q.down = false })
		}()
		stop()
		assert.Equal(t, map[string]string{"ses_1": "worker_stopped"}, q.finished, "the result is sent once the control plane is back")
	})
}

func TestAWorkerClaimsOnceItHasItsSandboxKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &sessionQueue{queued: []string{"ses_1"}}
		q.revision = "r1"
		q.afterClaim = func() {
			assert.True(t, q.beats[len(q.beats)-1].PoolKeys.Keys[0].Ready, "claim sees the new heartbeat")
		}
		var read bool
		workerKeys := keys.New(keys.Options{
			Config: config.Worker{Sandbox: config.Sandbox{Provider: config.ProviderExedev}},
			Logger: logging.Nop(),
			Fetch: func(context.Context) (w.PoolKeys, error) {
				if !read {
					read = true
					return w.PoolKeys{}, errors.New("connection refused")
				}
				return w.PoolKeys{
					Revision: "r1",
					Keys:     []w.PoolKey{{Purpose: w.PoolKeySandboxProvider, StoreID: "sst_1", Path: "exedev"}},
					Stores:   []w.PoolKeyStore{{Settings: secretstore.StoreSettings{ID: "sst_1"}}},
				}, nil
			},
			Open: func(context.Context, secretstore.StoreSettings, secretstore.Grant, func(string)) (secretstore.Store, error) {
				return oneKeyStore{}, nil
			},
		})
		stop := startSessions(t, q, workerKeys)
		synctest.Wait()
		assert.Equal(t, int32(0), *q.heartbeats()[0].FreeSlots)
		q.do(func() { assert.Empty(t, q.claimed) })

		time.Sleep(15 * time.Second)
		synctest.Wait()
		q.do(func() { assert.Equal(t, []string{"ses_1"}, q.claimed, "as soon as it has the key") })
		beats := q.heartbeats()
		assert.True(t, beats[len(beats)-1].PoolKeys.Keys[0].Ready, "and it reports the key at once")
		stop()
	})
}

type oneKeyStore struct{ secretstore.Store }

func (oneKeyStore) Get(context.Context, secretstore.Ref) (secretstore.Value, error) {
	return secretstore.Value{Value: "sandbox-key"}, nil
}
