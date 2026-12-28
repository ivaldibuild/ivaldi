package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/migrations"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
)

func TestInbox(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	ctx := t.Context()
	store := NewInboxStore(db)
	tx := database.NewTransactor(db)
	worker := runner.Recipient{OrganizationID: "org1", PrincipalID: "worker1"}
	other := runner.Recipient{OrganizationID: "org1", PrincipalID: "worker2"}
	input := runner.MessageInput{Type: "test", ContractVersion: 2, Body: json.RawMessage(`{"value":42}`), ExpiresAt: time.Now().Add(time.Hour)}
	heartbeat := runner.Heartbeat{WorkerVersion: "1.0", Contracts: map[string][]int32{"test": {1, 2}}}
	appendMessage := func(to runner.Recipient, in runner.MessageInput) error {
		return tx.WithinTx(ctx, func(ctx context.Context) error {
			_, err := store.Append(ctx, to, in)
			return err
		})
	}
	read := func(after int64) []runner.Message {
		messages, err := store.Read(ctx, worker, after)
		require.NoError(t, err)
		return messages
	}

	require.ErrorIs(t, appendMessage(worker, input), runner.ErrUnsupportedContract)
	require.NoError(t, store.RecordHeartbeat(ctx, worker, heartbeat))
	reported := func() (row struct{ Outbound, ModelCredentials *string }) {
		require.NoError(t, db.Raw("SELECT outbound, model_credentials FROM runner.inboxes WHERE principal_id = 'worker1'").Scan(&row).Error)
		return row
	}
	require.Zero(t, reported(), "a worker that does not say is unknown")
	heartbeat.Outbound, heartbeat.ModelCredentials = "blocked", &[]string{"anthropic"}
	require.NoError(t, store.RecordHeartbeat(ctx, worker, heartbeat))
	require.Equal(t, "blocked", *reported().Outbound)
	require.JSONEq(t, `["anthropic"]`, *reported().ModelCredentials)
	models := []runner.CredentialModels{{Credential: "anthropic", Models: []string{"anthropic/claude-b", "anthropic/claude-a"}}}
	require.NoError(t, store.RecordModels(ctx, worker, models))
	require.NoError(t, store.RecordHeartbeat(ctx, worker, heartbeat), "a heartbeat keeps the models")
	require.NoError(t, store.RecordHeartbeat(ctx, other, heartbeat))
	reports, err := store.WorkerModels(ctx, "org1", []string{"worker1", "worker2"})
	require.NoError(t, err)
	require.Equal(t, [][]runner.CredentialModels{models}, reports)
	reports, err = store.WorkerModels(ctx, "org2", []string{"worker1"})
	require.NoError(t, err)
	require.Empty(t, reports)
	_, err = store.Append(ctx, worker, input)
	require.ErrorIs(t, err, database.ErrNoTransaction)
	rollback := errors.New("rollback")
	err = tx.WithinTx(ctx, func(ctx context.Context) error {
		_, err := store.Append(ctx, worker, input)
		require.NoError(t, err)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	require.Empty(t, read(0))

	require.NoError(t, appendMessage(worker, input))
	require.NoError(t, appendMessage(other, input))
	first := read(0)
	require.Len(t, first, 1)
	require.Equal(t, int64(1), first[0].Sequence)
	require.JSONEq(t, string(input.Body), string(first[0].Body))
	_, err = store.Read(ctx, worker, 500)
	require.ErrorIs(t, err, runner.ErrInvalidCursor)
	require.Equal(t, first, read(0), "a lost response must be delivered again")
	require.Empty(t, read(1))
	require.Empty(t, read(0))
	got, err := store.Read(ctx, other, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, int64(1), got[0].Sequence)

	// Two held messages must survive the acknowledgement of a later command.
	require.NoError(t, appendMessage(worker, input))
	require.NoError(t, appendMessage(worker, input))
	held := read(1)
	require.Len(t, held, 2)
	older := runner.Heartbeat{WorkerVersion: "0.9", Contracts: map[string][]int32{"test": {1}}}
	require.NoError(t, store.RecordHeartbeat(ctx, worker, older))
	require.ErrorIs(t, appendMessage(worker, input), runner.ErrUnsupportedContract)
	command := input
	command.ContractVersion = 1
	require.NoError(t, appendMessage(worker, command))
	got = read(1)
	require.Len(t, got, 1)
	require.Equal(t, int64(4), got[0].Sequence)
	require.Empty(t, read(4))
	require.NoError(t, store.RecordHeartbeat(ctx, worker, heartbeat))
	require.NoError(t, store.RecordHeartbeat(ctx, worker, heartbeat))
	held[0].Sequence, held[1].Sequence = 5, 6
	require.Equal(t, held, read(4))
	require.Empty(t, read(6))

	// Expiry on read and a sweep for a worker that never comes back.
	require.NoError(t, appendMessage(worker, input))
	require.NoError(t, db.Exec("UPDATE runner.runner_messages SET expires_at = now()").Error)
	require.Empty(t, read(6))
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM runner.runner_messages").Row().Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, store.DeleteExpired(ctx))
	require.NoError(t, db.Raw("SELECT count(*) FROM runner.runner_messages").Row().Scan(&count))
	require.Zero(t, count)
}

func TestConcurrentAppendsAndBatchLimit(t *testing.T) {
	db := databasetest.New(t, migrations.FS)
	store := NewInboxStore(db)
	tx := database.NewTransactor(db)
	ctx := t.Context()
	to := runner.Recipient{OrganizationID: "org", PrincipalID: "worker"}
	require.NoError(t, store.RecordHeartbeat(ctx, to, runner.Heartbeat{WorkerVersion: "1", Contracts: map[string][]int32{"test": {1}}}))
	input := runner.MessageInput{Type: "test", ContractVersion: 1, Body: json.RawMessage(`{}`), ExpiresAt: time.Now().Add(time.Hour)}
	var writers errgroup.Group
	writers.SetLimit(4)
	for range 101 {
		writers.Go(func() error {
			return tx.WithinTx(ctx, func(ctx context.Context) error {
				_, err := store.Append(ctx, to, input)
				return err
			})
		})
	}
	require.NoError(t, writers.Wait())
	batch, err := store.Read(ctx, to, 0)
	require.NoError(t, err)
	require.Len(t, batch, 100)
	for i, m := range batch {
		require.Equal(t, int64(i+1), m.Sequence)
	}
	batch, err = store.Read(ctx, to, 100)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	require.Equal(t, int64(101), batch[0].Sequence)
}
