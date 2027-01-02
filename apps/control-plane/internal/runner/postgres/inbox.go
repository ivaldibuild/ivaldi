package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

type inboxStore struct {
	db *gorm.DB
	tx *database.Transactor
}

func NewInboxStore(db *gorm.DB) runner.InboxStore {
	return &inboxStore{db: db, tx: database.NewTransactor(db)}
}

// Append keeps the row lock until the caller commits. A second writer cannot
// expose a higher sequence first, and a heartbeat cannot change the contract
// between accepting the work and storing it.
func (s *inboxStore) Append(ctx context.Context, to runner.Recipient, in runner.MessageInput) (runner.Message, error) {
	if !database.InTx(ctx) {
		return runner.Message{}, fmt.Errorf("append runner message: %w", database.ErrNoTransaction)
	}
	m, err := runner.NewMessage(in)
	if err != nil {
		return runner.Message{}, err
	}
	db := database.Conn(ctx, s.db)
	const allocate = `
		UPDATE runner.inboxes SET last_sequence = last_sequence + 1
		WHERE organization_id = ? AND principal_id = ?
		  AND contracts @> jsonb_build_object(?::text, jsonb_build_array(?::integer))
		RETURNING last_sequence`
	err = db.Raw(allocate, to.OrganizationID, to.PrincipalID, m.Type, m.ContractVersion).Row().Scan(&m.Sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return runner.Message{}, fmt.Errorf("%w: %s v%d", runner.ErrUnsupportedContract, m.Type, m.ContractVersion)
	}
	if err != nil {
		return runner.Message{}, fmt.Errorf("allocate runner sequence: %w", err)
	}
	const insert = `
		INSERT INTO runner.runner_messages
		    (id, organization_id, principal_id, sequence, type, contract_version, body, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?::jsonb, ?)`
	err = db.Exec(insert, m.ID, to.OrganizationID, to.PrincipalID, m.Sequence,
		m.Type, m.ContractVersion, string(m.Body), m.ExpiresAt).Error
	if err != nil {
		return runner.Message{}, fmt.Errorf("insert runner message: %w", err)
	}
	if err = notify(db, to); err != nil {
		return runner.Message{}, err
	}
	return m, nil
}

func notify(db *gorm.DB, to runner.Recipient) error {
	return db.Exec("SELECT pg_notify('runner_inbox', ?)", to.PrincipalID).Error
}

// supported is shared by reads and acknowledgements. A later acknowledgement
// must leave work that the runner can no longer handle in the inbox.
const supported = `?::jsonb @> jsonb_build_object(type, jsonb_build_array(contract_version))`

// AvailableWorkers returns recipients in a stable order so concurrent pool
// broadcasts acquire counter locks in the same order when calling Append.
func (s *inboxStore) AvailableWorkers(ctx context.Context, org string, workers []string, since time.Time) ([]string, error) {
	var ids []string
	err := database.Conn(ctx, s.db).Table("runner.inboxes").
		Where("organization_id = ? AND principal_id IN ? AND heartbeat_at >= ?", org, workers, since).
		Where("free_slots IS NULL OR free_slots > 0").Order("principal_id").Pluck("principal_id", &ids).Error
	return ids, err
}

func (s *inboxStore) WorkerReports(ctx context.Context, org string, workers []string) ([]runner.WorkerReport, error) {
	var rows []struct {
		PrincipalID   string
		WorkerVersion string
		HeartbeatAt   time.Time
		RunsSessions  bool
		TakesAnswers  bool
		TakesPlans    bool

		ContinuesPullRequests bool
		FreeSlots             *int32
		Outbound              string
		ModelRoutes           *string
		ModelCredentials      *string
		PoolKeys              *string
	}
	const query = `
		SELECT principal_id, worker_version, heartbeat_at, free_slots, model_routes, model_credentials, pool_keys,
		       contracts @> jsonb_build_object(?::text, jsonb_build_array(1)) AS runs_sessions,
		       contracts @> jsonb_build_object(?::text, jsonb_build_array(1)) AS takes_answers,
		       contracts @> jsonb_build_object(?::text, jsonb_build_array(2)) AS takes_plans,
		       contracts @> jsonb_build_object(?::text, jsonb_build_array(2)) AS continues_pull_requests,
		       COALESCE(outbound, 'unknown') AS outbound
		FROM runner.inboxes WHERE organization_id = ? AND principal_id IN ?`
	err := database.Conn(ctx, s.db).Raw(query, runner.WorkAvailable, runner.Answer, runner.Answer, runner.WorkAvailable, org, workers).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("read worker reports: %w", err)
	}
	reports := make([]runner.WorkerReport, 0, len(rows))
	for _, row := range rows {
		report := runner.WorkerReport{
			PrincipalID:  row.PrincipalID,
			Version:      row.WorkerVersion,
			HeartbeatAt:  row.HeartbeatAt.UTC(),
			RunsSessions: row.RunsSessions,
			TakesAnswers: row.TakesAnswers,
			TakesPlans:   row.TakesPlans,

			ContinuesPullRequests: row.ContinuesPullRequests,
			FreeSlots:             row.FreeSlots,
			Outbound:              runner.Outbound(row.Outbound),
		}
		if row.ModelRoutes != nil {
			if err := json.Unmarshal([]byte(*row.ModelRoutes), &report.ModelRoutes); err != nil {
				return nil, fmt.Errorf("read worker model routes: %w", err)
			}
		}
		if row.ModelCredentials != nil {
			if err := json.Unmarshal([]byte(*row.ModelCredentials), &report.ModelCredentials); err != nil {
				return nil, fmt.Errorf("read a worker's model credentials: %w", err)
			}
		}
		if row.PoolKeys != nil {
			if err := json.Unmarshal([]byte(*row.PoolKeys), &report.PoolKeys); err != nil {
				return nil, fmt.Errorf("read what a worker reported of its keys: %w", err)
			}
		}
		reports = append(reports, report)
	}
	return reports, nil
}

func (s *inboxStore) RecordHeartbeat(ctx context.Context, to runner.Recipient, h runner.Heartbeat) error {
	encoded, err := json.Marshal(h.Contracts)
	if err != nil {
		return err
	}
	contracts := string(encoded)
	// NULL when an older worker does not report them.
	routes, err := jsonOrNull(h.ModelRoutes)
	if err != nil {
		return err
	}
	modelCredentials, err := jsonOrNull(h.ModelCredentials)
	if err != nil {
		return err
	}
	poolKeys, err := jsonOrNull(h.PoolKeys)
	if err != nil {
		return err
	}
	return s.tx.WithinTx(ctx, func(ctx context.Context) error {
		db := database.Conn(ctx, s.db)
		// The upsert locks the counter and returns the previous contract set.
		var last int64
		var previous string
		var unchanged bool
		const heartbeat = `
			INSERT INTO runner.inboxes (organization_id, principal_id, worker_version, heartbeat_at, free_slots, outbound, model_credentials, pool_keys, model_routes)
			VALUES (?, ?, ?, now(), ?, ?, ?::jsonb, ?::jsonb, ?::jsonb)
			ON CONFLICT (organization_id, principal_id) DO UPDATE
			  SET worker_version = excluded.worker_version, heartbeat_at = excluded.heartbeat_at, free_slots = excluded.free_slots,
			      outbound = excluded.outbound, model_credentials = excluded.model_credentials, pool_keys = excluded.pool_keys, model_routes = excluded.model_routes
			RETURNING last_sequence, contracts, contracts = ?::jsonb`
		err := db.Raw(heartbeat, to.OrganizationID, to.PrincipalID, h.WorkerVersion, h.FreeSlots, optional.Of(h.Outbound), modelCredentials, poolKeys, routes, contracts).
			Row().Scan(&last, &previous, &unchanged)
		if err != nil || unchanged {
			return err
		}

		movedTo, err := restoreHeld(db, to, last, previous, contracts)
		if err != nil {
			return err
		}
		const update = `
			UPDATE runner.inboxes SET contracts = ?::jsonb, last_sequence = ?
			WHERE organization_id = ? AND principal_id = ?`
		if err := db.Exec(update, contracts, max(last, movedTo), to.OrganizationID, to.PrincipalID).Error; err != nil {
			return err
		}
		if movedTo > 0 {
			return notify(db, to)
		}
		return nil
	})
}

func (s *inboxStore) RecordModels(ctx context.Context, to runner.Recipient, credentials []runner.CredentialModels) error {
	encoded, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	const update = `
		UPDATE runner.inboxes SET models = ?::jsonb
		WHERE organization_id = ? AND principal_id = ?`
	err = database.Conn(ctx, s.db).Exec(update, string(encoded), to.OrganizationID, to.PrincipalID).Error
	if err != nil {
		return fmt.Errorf("record a worker's models: %w", err)
	}
	return nil
}

func (s *inboxStore) WorkerModels(ctx context.Context, org string, workers []string) ([][]runner.CredentialModels, error) {
	var rows []string
	err := database.Conn(ctx, s.db).Table("runner.inboxes").
		Where("organization_id = ? AND principal_id IN ? AND models IS NOT NULL", org, workers).
		Order("principal_id").Pluck("models", &rows).Error
	if err != nil {
		return nil, fmt.Errorf("read the workers' models: %w", err)
	}
	reports := make([][]runner.CredentialModels, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row), &reports[i]); err != nil {
			return nil, fmt.Errorf("read a worker's models: %w", err)
		}
	}
	return reports, nil
}

// jsonOrNull encodes what p points to, or returns nil for a nil p.
func jsonOrNull[T any](p *T) (*string, error) {
	if p == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(p)
	return new(string(encoded)), err
}

// A cursor may already have passed held messages. Move only those that
// became readable to the tail, retaining their IDs for deduplication.
// The caller holds the inbox lock until it updates the counter and commits.
func restoreHeld(db *gorm.DB, to runner.Recipient, last int64, previous, contracts string) (int64, error) {
	const restore = `
		WITH restored AS (
			SELECT id, ?::bigint + row_number() OVER (ORDER BY sequence) AS next_sequence
			FROM runner.runner_messages
			WHERE organization_id = ? AND principal_id = ? AND expires_at > statement_timestamp()
			  AND ` + supported + ` AND NOT (` + supported + `)
		), moved AS (
			UPDATE runner.runner_messages AS m SET sequence = restored.next_sequence
			FROM restored WHERE m.id = restored.id RETURNING m.sequence
		)
		SELECT COALESCE(max(sequence), 0) FROM moved`
	var movedTo int64
	err := db.Raw(restore, last, to.OrganizationID, to.PrincipalID, contracts, previous).Row().Scan(&movedTo)
	return movedTo, err
}

func (s *inboxStore) Read(ctx context.Context, to runner.Recipient, after int64) ([]runner.Message, error) {
	messages := []runner.Message{}
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		db := database.Conn(ctx, s.db)
		var last int64
		var contracts string
		const lock = `
			SELECT last_sequence, contracts FROM runner.inboxes
			WHERE organization_id = ? AND principal_id = ? FOR UPDATE`
		err := db.Raw(lock, to.OrganizationID, to.PrincipalID).Row().Scan(&last, &contracts)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if after < 0 || after > last {
			return runner.ErrInvalidCursor
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		const acknowledge = `
			DELETE FROM runner.runner_messages
			WHERE organization_id = ? AND principal_id = ?
			  AND (expires_at <= statement_timestamp() OR (sequence <= ? AND ` + supported + `))`
		if err := db.Exec(acknowledge, to.OrganizationID, to.PrincipalID, after, contracts).Error; err != nil {
			return err
		}
		const read = `
			SELECT id, sequence, type, contract_version, body, expires_at
			FROM runner.runner_messages
			WHERE organization_id = ? AND principal_id = ? AND sequence > ?
			  AND expires_at > statement_timestamp() AND ` + supported + `
			ORDER BY sequence LIMIT 100`
		return db.Raw(read, to.OrganizationID, to.PrincipalID, after, contracts).Scan(&messages).Error
	})
	return messages, err
}

func (s *inboxStore) DeleteExpired(ctx context.Context) error {
	return database.Conn(ctx, s.db).Exec("DELETE FROM runner.runner_messages WHERE expires_at <= now()").Error
}
