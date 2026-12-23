package postgres

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

type agentSessionEntity struct {
	PrincipalID          string     `gorm:"column:principal_id;primaryKey"`
	OrganizationID       string     `gorm:"column:organization_id"`
	SessionID            string     `gorm:"column:session_id"`
	WorkItemID           string     `gorm:"column:work_item_id"`
	AgentPrincipalID     string     `gorm:"column:agent_principal_id"`
	DelegatorPrincipalID string     `gorm:"column:delegator_principal_id"`
	ExpiresAt            time.Time  `gorm:"column:expires_at"`
	RevokedAt            *time.Time `gorm:"column:revoked_at"`
}

func (agentSessionEntity) TableName() string { return "iam.agent_sessions" }

type agentSessionRepository struct{ db *gorm.DB }

// NewAgentSessionRepository returns the PostgreSQL AgentSessionRepository.
func NewAgentSessionRepository(db *gorm.DB) iam.AgentSessionRepository {
	return &agentSessionRepository{db: db}
}

func (r *agentSessionRepository) Get(ctx context.Context, organizationID, principalID string) (*iam.AgentSession, error) {
	conn := database.Conn(ctx, r.db)
	var p principalEntity
	if err := conn.Where("organization_id = ? AND id = ? AND kind = ?", organizationID, principalID, string(iam.PrincipalAgentSession)).
		Take(&p).Error; err != nil {
		return nil, translate(err)
	}
	var s agentSessionEntity
	if err := conn.Where("organization_id = ? AND principal_id = ?", organizationID, principalID).Take(&s).Error; err != nil {
		return nil, translate(err)
	}
	var scope []string
	if err := conn.Table("iam.agent_session_scopes").Where("organization_id = ? AND principal_id = ?", organizationID, principalID).
		Order("resource_id").Pluck("resource_id", &scope).Error; err != nil {
		return nil, translate(err)
	}
	props, err := principalProps(&p)
	if err != nil {
		return nil, err
	}
	return iam.NewAgentSession(iam.NewAgentSessionProps{
		PrincipalProps:       props,
		SessionID:            s.SessionID,
		WorkItemID:           s.WorkItemID,
		AgentPrincipalID:     s.AgentPrincipalID,
		DelegatorPrincipalID: s.DelegatorPrincipalID,
		ExpiresAt:            s.ExpiresAt.UTC(),
		RevokedAt:            utcPtr(s.RevokedAt),
		ScopeResourceIDs:     scope,
	}, &p.ID)
}

// CheckParticipants reads all three statuses together. A Session token can
// reach endpoints that authenticate without asking the grant authorizer.
func (r *agentSessionRepository) CheckParticipants(ctx context.Context, session *iam.AgentSession) error {
	var active bool
	err := database.Conn(ctx, r.db).Raw(`
		SELECT EXISTS (
			SELECT 1 FROM iam.organizations o
			JOIN iam.principals a ON a.organization_id = o.id
			JOIN iam.principals d ON d.organization_id = o.id
			WHERE o.id = ? AND o.status = 'active'
			  AND a.id = ? AND a.kind = 'agent' AND a.status = 'active'
			  AND d.id = ? AND d.kind IN ('user', 'service_account') AND d.status = 'active'
		)`, session.OrganizationID(), session.AgentPrincipalID(), session.DelegatorPrincipalID()).Scan(&active).Error
	if err != nil {
		return translate(err)
	}
	if !active {
		return fmt.Errorf("%w: a Session needs an active Organization, Agent and delegating user or service account", iam.ErrStatus)
	}
	return nil
}

// Create inserts all three parts together, joining the transaction that
// creates the orchestration Session.
func (r *agentSessionRepository) Create(ctx context.Context, session *iam.AgentSession) error {
	s := session.Snapshot()
	p, err := principalRow(s.PrincipalSnapshot)
	if err != nil {
		return err
	}
	return translate(database.Conn(ctx, r.db).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(p).Error; err != nil {
			return err
		}
		row := agentSessionEntity{
			PrincipalID: s.ID, OrganizationID: s.OrganizationID,
			SessionID: s.SessionID, WorkItemID: s.WorkItemID,
			AgentPrincipalID: s.AgentPrincipalID, DelegatorPrincipalID: s.DelegatorPrincipalID,
			ExpiresAt: s.ExpiresAt, RevokedAt: s.RevokedAt,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		type scope struct {
			OrganizationID string
			PrincipalID    string
			ResourceID     string
		}
		rows := make([]scope, len(s.ScopeResourceIDs))
		for i, id := range s.ScopeResourceIDs {
			rows[i] = scope{s.OrganizationID, s.ID, id}
		}
		return tx.Table("iam.agent_session_scopes").Create(&rows).Error
	}))
}

func (r *agentSessionRepository) Revoke(ctx context.Context, session *iam.AgentSession) (bool, error) {
	if !session.Revoked() {
		return false, iam.NewErrInvalidInput("session has no revocation time")
	}
	var changed bool
	err := database.Conn(ctx, r.db).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&agentSessionEntity{}).
			Where("organization_id = ? AND principal_id = ? AND revoked_at IS NULL", session.OrganizationID(), session.ID()).
			UpdateColumn("revoked_at", session.RevokedAt())
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		changed = true
		return tx.Model(&principalEntity{}).Where("organization_id = ? AND id = ?", session.OrganizationID(), session.ID()).
			UpdateColumn("updated_at", session.UpdatedAt()).Error
	})
	return changed && err == nil, translate(err)
}
