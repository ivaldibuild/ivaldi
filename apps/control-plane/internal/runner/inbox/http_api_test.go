package inbox

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type testStore struct {
	runner.InboxStore
	to        runner.Recipient
	heartbeat runner.Heartbeat
	models    []runner.CredentialModels
	reads     int
}

func (s *testStore) RecordHeartbeat(_ context.Context, to runner.Recipient, h runner.Heartbeat) error {
	s.to = to
	s.heartbeat = h
	return nil
}

func (s *testStore) RecordModels(_ context.Context, _ runner.Recipient, models []runner.CredentialModels) error {
	s.models = models
	return nil
}

func (s *testStore) Read(_ context.Context, to runner.Recipient, after int64) ([]runner.Message, error) {
	s.to = to
	s.reads++
	if after > 0 {
		return nil, runner.ErrInvalidCursor
	}
	return []runner.Message{}, nil
}

type noKeys struct{}

func (noKeys) ListWorkerPoolKeys(context.Context, string, string) ([]*runner.WorkerPoolKey, error) {
	return nil, nil
}

func TestRunnerAPI(t *testing.T) {
	workers, caller := enrolled(t, iam.ComponentWorker)
	ctx := identity.WithCaller(t.Context(), caller)
	store := &testStore{}
	_, h := humatest.New(t)
	NewController(NewService(store, workers, noKeys{}, 17*time.Second)).RegisterRoutes(h)
	beat := runner.Heartbeat{WorkerVersion: "1.2.3", Contracts: map[string][]int32{"test": {1, 2}}}
	resp := h.PostCtx(ctx, "/runner/heartbeat", beat)
	require.Equal(t, 200, resp.Code)
	require.JSONEq(t, `{"status":"success","data":{"heartbeat_interval_seconds":17,"inbox_wait_seconds":25,"pool_keys_revision":""}}`, resp.Body.String())
	require.Equal(t, beat, store.heartbeat)
	require.Equal(t, caller.Actor.PrincipalID, store.to.PrincipalID)
	require.Equal(t, caller.OrganizationID, store.to.OrganizationID)
	beat.Contracts["test"] = []int32{0}
	require.Equal(t, 422, h.PostCtx(ctx, "/runner/heartbeat", beat).Code)
	require.Equal(t, 401, h.Get("/runner/inbox?wait=0s").Code)
	for _, q := range []string{"after=-1", "after=500", "wait=-1s", "wait=no"} {
		require.Equal(t, 422, h.GetCtx(ctx, "/runner/inbox?"+q).Code, q)
	}
	resp = h.GetCtx(ctx, "/runner/inbox?wait=0s")
	require.Equal(t, 200, resp.Code)
	require.Equal(t, "no-store", resp.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"status":"success","data":[]}`, resp.Body.String())
	report := workerapi.ModelsReport{Credentials: []runner.CredentialModels{{Credential: "openai", Models: []string{"openai/gpt-6.1-sol"}}}}
	require.Equal(t, 204, h.PostCtx(ctx, "/runner/models", report).Code)
	require.Equal(t, report.Credentials, store.models)
	require.NoError(t, workers.worker.Suspend())
	require.Equal(t, 403, h.GetCtx(ctx, "/runner/inbox?wait=0s").Code)
	require.Equal(t, 403, h.PostCtx(ctx, "/runner/models", report).Code)
}

func TestOnlyWorkersCanReadAndHeartbeat(t *testing.T) {
	workers, caller := enrolled(t, iam.ComponentRuntimeAgent)
	s := NewService(&testStore{}, workers, noKeys{}, time.Minute)
	for _, kind := range []identity.ActorKind{identity.ActorWorkload, identity.ActorUser} {
		caller.Actor.Kind = kind
		_, err := s.Heartbeat(t.Context(), caller, runner.Heartbeat{})
		require.ErrorIs(t, err, runner.ErrNotWorker)
		_, err = s.Poll(t.Context(), caller, 0, 0)
		require.ErrorIs(t, err, runner.ErrNotWorker)
	}
}

func TestPollDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		workers, caller := enrolled(t, iam.ComponentWorker)
		ctx := identity.WithCaller(t.Context(), caller)
		_, h := humatest.New(t)
		store := &testStore{}
		s := NewService(store, workers, noKeys{}, time.Minute)
		NewController(s).RegisterRoutes(h)
		for _, q := range []string{"", "?wait=50s", "?wait=25s"} {
			store.reads = 0
			start := time.Now()
			require.Equal(t, 200, h.GetCtx(ctx, "/runner/inbox"+q).Code)
			require.Equal(t, 25*time.Second, time.Since(start))
			require.Equal(t, 2, store.reads, "timeout checks for a missed notification")
			require.Empty(t, s.waiters)
		}
		for _, shutdown := range []bool{false, true} {
			stopCtx, stop := context.WithCancel(ctx)
			if shutdown {
				go s.Run(stopCtx, logging.Nop())
			}
			pollCtx, cancel := context.WithCancel(ctx)
			result := make(chan error, 1)
			go func() { _, err := s.Poll(pollCtx, caller, 0, maxWait); result <- err }()
			synctest.Wait()
			require.Len(t, s.waiters, 1)
			if shutdown {
				stop()
				require.NoError(t, <-result)
			} else {
				cancel()
				require.ErrorIs(t, <-result, context.Canceled)
			}
			cancel()
			stop()
			require.Empty(t, s.waiters)
		}
	})
}
