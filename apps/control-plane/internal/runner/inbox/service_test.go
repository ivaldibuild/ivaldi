package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type workloads struct{ worker *iam.Workload }

func (w workloads) Get(_ context.Context, org, principal string) (*iam.Workload, error) {
	if w.worker.OrganizationID() != org || w.worker.ID() != principal {
		return nil, iam.ErrNotFound
	}
	return w.worker, nil
}

func enrolled(t *testing.T, component iam.WorkloadComponent) (workloads, identity.Caller) {
	t.Helper()
	w, err := iam.NewWorkload(iam.NewWorkloadProps{
		PrincipalProps: iam.PrincipalProps{OrganizationID: "org_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: "test"},
		Component:      component, Pool: "wpl_01ARZ3NDEKTSV4RRFFQ69G5FAV",
	}, nil)
	require.NoError(t, err)
	return workloads{w}, identity.Caller{OrganizationID: w.OrganizationID(), Actor: identity.Actor{PrincipalID: w.ID(), Kind: identity.ActorWorkload}}
}

// Track completed empty reads so the writer never races ahead of a poll.
type observedStore struct {
	runner.InboxStore
	waiting chan struct{}
}

func (s observedStore) Read(ctx context.Context, to runner.Recipient, after int64) ([]runner.Message, error) {
	batch, err := s.InboxStore.Read(ctx, to, after)
	if err == nil && len(batch) == 0 {
		s.waiting <- struct{}{}
	}
	return batch, err
}

type observedListener struct {
	*Service
	ready    chan struct{}
	notified chan string
}

func (l observedListener) WakeAll() {
	l.Service.WakeAll()
	l.ready <- struct{}{}
}

func (l observedListener) Wake(id string) {
	l.notified <- id
	l.Service.Wake(id)
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the runner inbox")
	}
	var zero T
	return zero
}

func TestPollAcrossReplicas(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	var name string
	require.NoError(t, db.Raw("SELECT current_database()").Row().Scan(&name))
	u, err := url.Parse(os.Getenv(databasetest.URLEnv))
	require.NoError(t, err)
	u.Path = "/" + name
	// Two independent database pools, plus the polling replica's one listener.
	writerDB, err := database.Open(u.String())
	require.NoError(t, err)
	pool, err := writerDB.DB()
	require.NoError(t, err)
	defer pool.Close()
	writer := postgres.NewInboxStore(writerDB)
	tx := database.NewTransactor(writerDB)
	reader := observedStore{postgres.NewInboxStore(db), make(chan struct{}, 8)}
	workers, caller := enrolled(t, iam.ComponentWorker)
	s := NewService(reader, workers, noKeys{}, 30*time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = s.Heartbeat(ctx, caller, runner.Heartbeat{WorkerVersion: "1", Contracts: map[string][]int32{"test": {1}}})
	require.NoError(t, err)
	listener := observedListener{s, make(chan struct{}, 4), make(chan string, 8)}
	done := make(chan error, 1)
	go func() { done <- postgres.Listen(ctx, u.String(), listener, logging.Nop()) }()
	receive(t, listener.ready)

	type result struct {
		messages []runner.Message
		err      error
	}
	results := make(chan result, 3)
	poll := func(after int64) {
		batch, err := s.Poll(ctx, caller, after, 25*time.Second)
		results <- result{batch, err}
	}
	go poll(0)
	go poll(0)
	receive(t, reader.waiting)
	receive(t, reader.waiting)
	to := runner.Recipient{OrganizationID: caller.OrganizationID, PrincipalID: caller.Actor.PrincipalID}
	appendWork := func(ctx context.Context) error {
		_, err := writer.Append(ctx, to, runner.MessageInput{Type: "test", ContractVersion: 1, Body: json.RawMessage(`{}`), ExpiresAt: time.Now().Add(time.Hour)})
		return err
	}
	rollback := errors.New("rollback")
	require.ErrorIs(t, tx.WithinTx(ctx, func(ctx context.Context) error {
		require.NoError(t, appendWork(ctx))
		return rollback
	}), rollback)
	require.NoError(t, tx.WithinTx(ctx, appendWork))
	require.Equal(t, to.PrincipalID, receive(t, listener.notified))
	for range 2 {
		got := receive(t, results)
		require.NoError(t, got.err)
		require.Len(t, got.messages, 1)
		require.Equal(t, int64(1), got.messages[0].Sequence)
	}

	// Only the dedicated listener in this throwaway database is interrupted.
	go poll(1)
	receive(t, reader.waiting)
	var terminated bool
	require.NoError(t, db.Raw(`SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity
 WHERE datname = current_database() AND query = 'LISTEN runner_inbox'`).Row().Scan(&terminated))
	require.True(t, terminated)
	require.NoError(t, tx.WithinTx(ctx, appendWork))
	receive(t, listener.ready)
	got := receive(t, results)
	require.NoError(t, got.err)
	require.Len(t, got.messages, 1)
	require.Equal(t, int64(2), got.messages[0].Sequence)
	cancel()
	require.NoError(t, receive(t, done))
	require.Empty(t, listener.notified, "neither rollback nor an offline write delivered a notification")
	require.Empty(t, s.waiters)
}
