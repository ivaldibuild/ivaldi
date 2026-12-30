package postgres

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type SessionStore struct{ db *gorm.DB }

func NewSessionStore(db *gorm.DB) *SessionStore { return &SessionStore{db} }

type sessionRow o.Session

func (sessionRow) TableName() string { return "orchestration.sessions" }

type profileRow o.SandboxProfile

func (profileRow) TableName() string { return "orchestration.sandbox_profiles" }

func (r *SessionStore) InsertSession(ctx context.Context, s *o.Session) error {
	return translate(database.Conn(ctx, r.db).Create((*sessionRow)(s)).Error)
}

func (r *SessionStore) Session(ctx context.Context, org, id string, lock bool) (*o.Session, error) {
	db := database.Conn(ctx, r.db)
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row sessionRow
	if err := db.Where("organization_id = ? AND id = ?", org, id).Take(&row).Error; err != nil {
		return nil, translate(err)
	}
	return row.session(), nil
}

func (row *sessionRow) session() *o.Session {
	row.ClaudeSubscription = row.AgentConfig.ClaudeSubscription
	row.Harness = row.AgentConfig.Harness
	row.Model = row.AgentConfig.Model
	row.Tools = row.AgentConfig.Tools
	return (*o.Session)(row)
}

func (r *SessionStore) UpdateStatus(ctx context.Context, s *o.Session) error {
	var question *string
	if s.Question != nil {
		encoded, err := json.Marshal(s.Question)
		if err != nil {
			return err
		}
		question = new(string(encoded))
	}
	return translate(database.Conn(ctx, r.db).Model(&sessionRow{}).Where("organization_id = ? AND id = ?", s.OrganizationID, s.ID).
		UpdateColumns(map[string]any{"status": s.Status, "status_reason": s.StatusReason, "started_at": s.StartedAt, "ended_at": s.EndedAt,
			"summary": s.Summary, "worker_principal_id": s.WorkerPrincipalID, "lease_expires_at": s.LeaseExpiresAt, "last_worker_sequence": s.LastWorkerSequence,
			"question": question, "waited_seconds": s.WaitedSeconds, "plan_approved_at": s.PlanApprovedAt}).Error)
}

func (r *SessionStore) Sessions(ctx context.Context, org, project, item string, q pagination.Query) (*pagination.Result[o.Session], error) {
	base := func() *gorm.DB {
		db := database.Conn(ctx, r.db).Model(&sessionRow{}).Where("organization_id = ? AND project_id = ?", org, project)
		if item != "" {
			db = db.Where("work_item_id = ?", item)
		}
		return db
	}
	page, err := database.Paginate(base, q, database.Keyset[sessionRow]{
		Keys:    map[string]database.SortKey[sessionRow]{"created_at": database.TimeKey("created_at", func(s *sessionRow) time.Time { return s.CreatedAt })},
		Default: "created_at", ID: func(s *sessionRow) string { return s.ID },
	})
	if err != nil {
		return nil, err
	}
	return database.ToResult(page, func(row *sessionRow) (o.Session, error) { return *row.session(), nil })
}

// AppendEvent requires an inserted or locked Session row in the caller's
// transaction. That row serializes allocation and commit of log positions.
func (r *SessionStore) AppendEvent(ctx context.Context, s *o.Session, kind string, body json.RawMessage, at time.Time) error {
	if !database.InTx(ctx) {
		return database.ErrNoTransaction
	}
	if len(body) > 64*1024 || !json.Valid(body) {
		return o.ErrInvalid
	}
	return translate(database.Conn(ctx, r.db).Exec(`INSERT INTO orchestration.session_events
 (organization_id,session_id,sequence,kind,body,occurred_at)
 SELECT ?,?,COALESCE(MAX(sequence),0)+1,?,?::jsonb,? FROM orchestration.session_events
 WHERE organization_id=? AND session_id=?`, s.OrganizationID, s.ID, kind, string(body), at, s.OrganizationID, s.ID).Error)
}

func (r *SessionStore) Events(ctx context.Context, org, id string, after int64, limit int) ([]o.SessionEvent, error) {
	rows := []o.SessionEvent{}
	err := database.Conn(ctx, r.db).Table("orchestration.session_events").Where("organization_id=? AND session_id=? AND sequence>?", org, id, after).
		Order("sequence").Limit(limit).Find(&rows).Error
	return rows, translate(err)
}

func (r *SessionStore) InsertProfile(ctx context.Context, p *o.SandboxProfile) error {
	return translate(database.Conn(ctx, r.db).Create((*profileRow)(p)).Error)
}

func (r *SessionStore) Profile(ctx context.Context, org, id string, lock bool) (*o.SandboxProfile, error) {
	db := database.Conn(ctx, r.db)
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row profileRow
	if err := db.Where("organization_id = ? AND id = ?", org, id).Take(&row).Error; err != nil {
		return nil, translate(err)
	}
	return (*o.SandboxProfile)(&row), nil
}

func (r *SessionStore) UpdateProfile(ctx context.Context, p *o.SandboxProfile) error {
	return translate(database.Conn(ctx, r.db).Model((*profileRow)(p)).Where("organization_id = ?", p.OrganizationID).
		Select("name", "base", "resources", "setup", "egress", "max_duration", "updated_at", "archived_at").Updates((*profileRow)(p)).Error)
}

func (r *SessionStore) Profiles(ctx context.Context, org, project string, archived bool, q pagination.Query) (*pagination.Result[o.SandboxProfile], error) {
	base := func() *gorm.DB {
		db := database.Conn(ctx, r.db).Model(&profileRow{}).Where("organization_id = ? AND project_id = ?", org, project)
		if !archived {
			db = db.Where("archived_at IS NULL")
		}
		return db
	}
	page, err := database.Paginate(base, q, database.Keyset[profileRow]{
		Keys:    map[string]database.SortKey[profileRow]{"created_at": database.TimeKey("created_at", func(p *profileRow) time.Time { return p.CreatedAt })},
		Default: "created_at", ID: func(p *profileRow) string { return p.ID },
	})
	if err != nil {
		return nil, err
	}
	return database.ToResult(page, func(row *profileRow) (o.SandboxProfile, error) { return o.SandboxProfile(*row), nil })
}
