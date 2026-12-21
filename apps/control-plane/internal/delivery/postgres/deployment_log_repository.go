package postgres

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

type deploymentLogLineEntity struct {
	Position     int64     `gorm:"column:position;primaryKey"`
	DeploymentID string    `gorm:"column:deployment_id"`
	Attempt      string    `gorm:"column:attempt"`
	Sequence     int       `gorm:"column:sequence"`
	Level        string    `gorm:"column:level"`
	Message      string    `gorm:"column:message"`
	Attributes   []byte    `gorm:"column:attributes;type:jsonb"`
	LoggedAt     time.Time `gorm:"column:logged_at"`
}

func (deploymentLogLineEntity) TableName() string { return "delivery.deployment_log_lines" }

// NewDeploymentLogRepository returns the PostgreSQL DeploymentLogRepository.
func NewDeploymentLogRepository(db *gorm.DB) delivery.DeploymentLogRepository {
	return &deploymentLogRepository{db: db}
}

type deploymentLogRepository struct {
	db *gorm.DB
}

func (r *deploymentLogRepository) conn(ctx context.Context) *gorm.DB { return database.Conn(ctx, r.db) }

// AppendDeploymentLog inserts the batch in one statement, in the order given,
// so its lines get positions in that order.
func (r *deploymentLogRepository) AppendDeploymentLog(ctx context.Context, organizationID, deploymentID, attempt string, lines []delivery.DeploymentLogEntry) error {
	if len(lines) == 0 {
		return nil
	}
	var sql strings.Builder
	sql.WriteString(`INSERT INTO delivery.deployment_log_lines
		(organization_id, deployment_id, attempt, sequence, level, message, attributes, logged_at) VALUES `)
	args := make([]any, 0, len(lines)*8)
	for i, l := range lines {
		if i > 0 {
			sql.WriteString(", ")
		}
		sql.WriteString("(?, ?, ?, ?, ?, ?, ?::jsonb, ?)")
		var attrs any
		if len(l.Attributes) > 0 {
			attrs = string(l.Attributes)
		}
		args = append(args, organizationID, deploymentID, attempt, l.Sequence, string(l.Level), l.Message, attrs, l.LoggedAt.UTC())
	}
	sql.WriteString(" ON CONFLICT (deployment_id, attempt, sequence) DO NOTHING")
	return translate(r.conn(ctx).Exec(sql.String(), args...).Error)
}

func (r *deploymentLogRepository) ListDeploymentLog(ctx context.Context, query delivery.DeploymentLogQuery) ([]delivery.DeploymentLogLine, error) {
	var entities []deploymentLogLineEntity
	err := r.conn(ctx).
		Where("organization_id = ? AND deployment_id = ? AND position > ?", query.OrganizationID, query.DeploymentID, query.After).
		Order("position").Limit(query.Limit).Find(&entities).Error
	if err != nil {
		return nil, translate(err)
	}
	out := make([]delivery.DeploymentLogLine, len(entities))
	for i, e := range entities {
		out[i] = delivery.DeploymentLogLine{
			Position: e.Position, DeploymentID: e.DeploymentID, Attempt: e.Attempt, Sequence: e.Sequence,
			Level: delivery.DeploymentLogLevel(e.Level), Message: e.Message, Attributes: e.Attributes, LoggedAt: e.LoggedAt.UTC(),
		}
	}
	return out, nil
}
