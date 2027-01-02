package postgres

import (
	"cmp"
	"context"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

type commentRepository struct{ db *gorm.DB }

func NewCommentRepository(db *gorm.DB) o.CommentRepository { return &commentRepository{db} }

type commentRequestRow o.CommentRequest

func (commentRequestRow) TableName() string { return "orchestration.comment_requests" }

type commentReplyRow o.CommentReply

func (commentReplyRow) TableName() string { return "orchestration.comment_replies" }

func (r *commentRepository) requests(ctx context.Context, org string) *gorm.DB {
	return database.Conn(ctx, r.db).Model(&commentRequestRow{}).Where("organization_id = ?", org)
}

func exists(db *gorm.DB) (bool, error) {
	var n int64
	err := db.Limit(1).Count(&n).Error
	return n > 0, translate(err)
}

func (r *commentRepository) HasRequest(ctx context.Context, org, source string, kind vcs.CommentKind, externalID string) (bool, error) {
	return exists(r.requests(ctx, org).Where("source_id = ? AND kind = ? AND external_id = ?", source, kind, externalID))
}

func (r *commentRepository) InsertRequest(ctx context.Context, c *o.CommentRequest) (bool, error) {
	done := database.Conn(ctx, r.db).Clauses(clause.OnConflict{DoNothing: true}).Create((*commentRequestRow)(c))
	return done.RowsAffected > 0, translate(done.Error)
}

func (r *commentRepository) UpdateRequest(ctx context.Context, c *o.CommentRequest) error {
	return translate(r.requests(ctx, c.OrganizationID).
		Where("source_id = ? AND kind = ? AND external_id = ?", c.SourceID, c.Kind, c.ExternalID).
		UpdateColumns(map[string]any{"outcome": c.Outcome, "session_id": c.SessionID}).Error)
}

func (r *commentRepository) ToldToConnect(ctx context.Context, org, author string) (bool, error) {
	return exists(r.requests(ctx, org).Where("author_id = ? AND outcome = ?", author, o.CommentNotConnected))
}

func (r *commentRepository) LatestRequest(ctx context.Context, org, session string) (*o.CommentRequest, error) {
	var row commentRequestRow
	if err := r.requests(ctx, org).Where("session_id = ?", session).Order("created_at DESC").Take(&row).Error; err != nil {
		return nil, translate(err)
	}
	return (*o.CommentRequest)(&row), nil
}

func (r *commentRepository) InsertReply(ctx context.Context, c *o.CommentReply) error {
	return translate(database.Conn(ctx, r.db).Create((*commentReplyRow)(c)).Error)
}

func (r *commentRepository) UpdateReply(ctx context.Context, c *o.CommentReply) error {
	return translate(database.Conn(ctx, r.db).Model(&commentReplyRow{}).
		Where("organization_id = ? AND id = ?", c.OrganizationID, c.ID).
		UpdateColumns(map[string]any{"status": c.Status, "attempts": c.Attempts, "next_attempt_at": c.NextAttemptAt, "error": c.Error}).Error)
}

func (r *commentRepository) TakeDueReplies(ctx context.Context, now, next time.Time, limit int) ([]o.CommentReply, error) {
	var rows []o.CommentReply
	err := database.Conn(ctx, r.db).Raw(`UPDATE orchestration.comment_replies SET next_attempt_at = ?
 WHERE id IN (
  SELECT id FROM orchestration.comment_replies
  WHERE status = 'pending' AND next_attempt_at <= ? ORDER BY created_at, id LIMIT ? FOR UPDATE SKIP LOCKED)
 RETURNING *`, next, now, limit).Scan(&rows).Error
	// RETURNING keeps no order, and a Session's replies must.
	slices.SortFunc(rows, func(a, b o.CommentReply) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return rows, translate(err)
}
