package postgres

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

func (r *SessionStore) NextQueued(ctx context.Context, org, pool string, report runner.WorkerReport) (*o.Session, error) {
	// Select before locking. A worker periodically claims even without a
	// notification and must skip work for other harnesses at the queue head.
	routes := report.Routes()
	if len(routes) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(routes)
	if err != nil {
		return nil, err
	}
	q := database.Conn(ctx, r.db).Where("organization_id=? AND worker_pool_id=? AND status='queued'", org, pool)
	if !report.TakesPlans {
		q = q.Where("mode <> 'plan_first'")
	}
	if !report.ContinuesPullRequests {
		q = q.Where("continues = '[]'")
	}
	return nextSession(ctx, q.Where(`EXISTS (
 SELECT 1 FROM jsonb_to_recordset(?::jsonb) AS route(harness text,provider text,credential text,owner_principal_id text)
 WHERE route.harness=agent_config->>'harness'
 AND COALESCE(route.owner_principal_id,'') = CASE WHEN agent_config->>'claude_subscription'='true'
   THEN delegator_principal_id ELSE '' END
 AND (route.provider='' OR route.provider=split_part(agent_config->>'model','/',1))
 AND (route.credential='' OR route.credential=agent_config->>'model_credential')
 )`, string(data)).Order("created_at, id"))
}
func (r *SessionStore) NextExpired(ctx context.Context, now time.Time) (*o.Session, error) {
	return nextSession(ctx, database.Conn(ctx, r.db).Where("lease_expires_at <= ?", now).Order("lease_expires_at, id"))
}

// The caller holds the lock until both the transition and its audit commit.
func nextSession(ctx context.Context, q *gorm.DB) (*o.Session, error) {
	if !database.InTx(ctx) {
		return nil, database.ErrNoTransaction
	}
	var row sessionRow
	result := q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Limit(1).Find(&row)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, translate(result.Error)
	}
	return row.session(), nil
}

func (r *SessionStore) RenewLeases(ctx context.Context, to runner.Recipient, ids *[]string, now, until time.Time) error {
	db := database.Conn(ctx, r.db).Model(&sessionRow{})
	if ids != nil {
		if len(*ids) == 0 {
			return nil
		}
		db = db.Where("id IN ?", *ids)
	}
	return translate(db.
		Where("organization_id=? AND worker_principal_id=? AND lease_expires_at > ? AND lease_expires_at < ?", to.OrganizationID, to.PrincipalID, now, until).
		UpdateColumn("lease_expires_at", until).Error)
}

func (r *SessionStore) PoolStatuses(ctx context.Context, org, pool string, ids []string) ([]o.Session, error) {
	var rows []o.Session
	err := database.Conn(ctx, r.db).Model(&sessionRow{}).Select("id", "status", "question").Where("organization_id=? AND worker_pool_id=? AND id IN ?", org, pool, ids).Find(&rows).Error
	return rows, translate(err)
}
