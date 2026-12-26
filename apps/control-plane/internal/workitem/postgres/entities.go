package postgres

import (
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/database"
)

// The domain assigns IDs and timestamps, including on changes to criteria.
type workItemEntity struct {
	ID                  string             `gorm:"column:id;primaryKey"`
	OrganizationID      string             `gorm:"column:organization_id"`
	WorkspaceID         string             `gorm:"column:workspace_id"`
	ProjectID           string             `gorm:"column:project_id"`
	Number              int64              `gorm:"column:number"`
	Title               string             `gorm:"column:title"`
	Description         string             `gorm:"column:description"`
	Kind                string             `gorm:"column:kind"`
	Priority            string             `gorm:"column:priority"`
	Labels              database.TextArray `gorm:"column:labels;type:text[]"`
	Status              string             `gorm:"column:status"`
	StartedAt           *time.Time         `gorm:"column:started_at"`
	CompletedAt         *time.Time         `gorm:"column:completed_at"`
	BlockedReason       *string            `gorm:"column:blocked_reason"`
	OwnerTeamID         string             `gorm:"column:owner_team_id"`
	AssigneePrincipalID *string            `gorm:"column:assignee_principal_id"`
	CreatedAt           time.Time          `gorm:"column:created_at;autoCreateTime:false"`
	UpdatedAt           time.Time          `gorm:"column:updated_at;autoUpdateTime:false"`
	ArchivedAt          *time.Time         `gorm:"column:archived_at"`
}

func (workItemEntity) TableName() string { return "work_item.work_items" }

type criterionEntity struct {
	ID                    string     `gorm:"column:id;primaryKey"`
	OrganizationID        string     `gorm:"column:organization_id"`
	WorkItemID            string     `gorm:"column:work_item_id"`
	Position              int        `gorm:"column:position"`
	Description           string     `gorm:"column:description"`
	Met                   bool       `gorm:"column:met"`
	EvidenceKind          *string    `gorm:"column:evidence_kind"`
	EvidenceReference     *string    `gorm:"column:evidence_reference"`
	MetByPrincipalID      *string    `gorm:"column:met_by_principal_id"`
	MetAt                 *time.Time `gorm:"column:met_at"`
	ProposalKind          *string    `gorm:"column:proposal_kind"`
	ProposalReference     *string    `gorm:"column:proposal_reference"`
	ProposalSessionID     *string    `gorm:"column:proposal_session_id"`
	ProposedByPrincipalID *string    `gorm:"column:proposed_by_principal_id"`
	ProposedAt            *time.Time `gorm:"column:proposed_at"`
	CreatedAt             time.Time  `gorm:"column:created_at;autoCreateTime:false"`
	UpdatedAt             time.Time  `gorm:"column:updated_at;autoUpdateTime:false"`
}

func (criterionEntity) TableName() string { return "work_item.work_item_acceptance_criteria" }

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}
