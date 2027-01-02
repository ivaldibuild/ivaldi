package postgres

import (
	"context"
	"time"

	"gorm.io/gorm/clause"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

type pullRequestRow o.PullRequest

func (pullRequestRow) TableName() string { return "orchestration.session_pull_requests" }

// InsertPullRequest records a pull request, unless it is recorded already.
func (r *SessionStore) InsertPullRequest(ctx context.Context, p *o.PullRequest) error {
	return translate(database.Conn(ctx, r.db).Clauses(clause.OnConflict{DoNothing: true}).Create((*pullRequestRow)(p)).Error)
}

func (r *SessionStore) PullRequest(ctx context.Context, org, source string, number int, lock bool) (*o.PullRequest, error) {
	db := database.Conn(ctx, r.db)
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row pullRequestRow
	if err := db.Where("organization_id=? AND source_id=? AND number=?", org, source, number).Take(&row).Error; err != nil {
		return nil, translate(err)
	}
	return (*o.PullRequest)(&row), nil
}

// WorkItemPullRequests returns those of all the Work Item's Sessions, oldest
// first.
func (r *SessionStore) WorkItemPullRequests(ctx context.Context, org, item string) ([]o.PullRequest, error) {
	var rows []o.PullRequest
	err := database.Conn(ctx, r.db).Model(&pullRequestRow{}).
		Where("organization_id=? AND work_item_id=?", org, item).Order("opened_at, source_id, number").Find(&rows).Error
	return rows, translate(err)
}

func (r *SessionStore) UpdatePullRequest(ctx context.Context, p *o.PullRequest) error {
	return translate(database.Conn(ctx, r.db).Model(&pullRequestRow{}).
		Where("organization_id=? AND source_id=? AND number=?", p.OrganizationID, p.SourceID, p.Number).
		UpdateColumns(map[string]any{
			"current_session_id": p.CurrentSessionID,
			"status":             p.Status,
			"merge_commit":       p.MergeCommit,
			"settled_at":         p.SettledAt,
			"next_check_at":      p.NextCheckAt,
		}).Error)
}

// PostponePullRequest leaves a pull request alone until next.
func (r *SessionStore) PostponePullRequest(ctx context.Context, p *o.PullRequest, next time.Time) error {
	return translate(database.Conn(ctx, r.db).Model(&pullRequestRow{}).
		Where("organization_id=? AND source_id=? AND number=?", p.OrganizationID, p.SourceID, p.Number).
		UpdateColumn("next_check_at", next).Error)
}

// TakeDuePullRequests returns open pull requests that are due for a check, and
// makes them due again at next, so that no other replica takes them too.
func (r *SessionStore) TakeDuePullRequests(ctx context.Context, now, next time.Time, limit int) ([]o.PullRequest, error) {
	var rows []o.PullRequest
	err := database.Conn(ctx, r.db).Raw(`UPDATE orchestration.session_pull_requests SET next_check_at = ?
 WHERE (organization_id, source_id, number) IN (
  SELECT organization_id, source_id, number FROM orchestration.session_pull_requests
  WHERE status = 'open' AND next_check_at <= ? ORDER BY next_check_at LIMIT ? FOR UPDATE SKIP LOCKED)
 RETURNING *`, next, now, limit).Scan(&rows).Error
	return rows, translate(err)
}

// LiveSessions returns the IDs of the Work Item's Sessions that have not ended.
func (r *SessionStore) LiveSessions(ctx context.Context, org, item string) ([]string, error) {
	var ids []string
	err := database.Conn(ctx, r.db).Model(&sessionRow{}).
		Where("organization_id=? AND work_item_id=? AND ended_at IS NULL", org, item).Pluck("id", &ids).Error
	return ids, translate(err)
}
