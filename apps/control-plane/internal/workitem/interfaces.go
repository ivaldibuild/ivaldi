package workitem

import (
	"context"

	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// ListWorkItemsQuery combines the supplied filters within one Organization.
// Lists exclude archived items by default and sort by created_at (default),
// updated_at or title, with the Work Item ID breaking ties.
type ListWorkItemsQuery struct {
	OrganizationID      string
	ProjectID           string
	WorkspaceID         string
	OwnerTeamID         string
	AssigneePrincipalID string
	Status              Status
	IncludeArchived     bool
	Page                pagination.Query
}

// WorkItemRepository stores Work Items with their ordered acceptance criteria.
// Both ID and Project-number lookups include archived items and return
// ErrNotFound when the item does not exist in the Organization.
type WorkItemRepository interface {
	// NextWorkItemNumber allocates a number starting at one. Call it in the
	// same transaction as NewWorkItem and CreateWorkItem so a failed create
	// rolls the counter back with the item.
	NextWorkItemNumber(ctx context.Context, organizationID, projectID string) (int64, error)
	CreateWorkItem(ctx context.Context, item *WorkItem) error
	GetWorkItem(ctx context.Context, organizationID, workItemID string) (*WorkItem, error)
	GetWorkItemByNumber(ctx context.Context, organizationID, projectID string, number int64) (*WorkItem, error)
	// GetWorkItemForUpdate locks the parent row until the transaction ends.
	// Call it inside a transaction before changing the item or its criteria.
	GetWorkItemForUpdate(ctx context.Context, organizationID, workItemID string) (*WorkItem, error)
	UpdateWorkItem(ctx context.Context, item *WorkItem) error
	CountOpenWorkItemsOwnedBy(ctx context.Context, organizationID, teamID string) (int, error)
	CountActiveWorkItems(ctx context.Context, organizationID, projectID string) (int, error)
	ListWorkItems(ctx context.Context, query ListWorkItemsQuery) (*pagination.Result[*WorkItem], error)
}

// CreateWorkItemInput names the Project. The service derives the Workspace,
// allocates the number and defaults ownership to the Project's Team.
type CreateWorkItemInput struct {
	OrganizationID      string
	ProjectID           string
	Title               string
	Description         string
	Kind                Kind
	Priority            Priority
	Labels              []string
	OwnerTeamID         string
	AssigneePrincipalID *string
	AcceptanceCriteria  []string
}

// WorkItemService checks every operation on the Work Item's Project.
type WorkItemService interface {
	CreateWorkItem(ctx context.Context, actor identity.Actor, in CreateWorkItemInput) (*WorkItem, error)
	GetWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*WorkItem, error)
	GetWorkItemByNumber(ctx context.Context, actor identity.Actor, organizationID, projectID string, number int64) (*WorkItem, error)
	ListWorkItems(ctx context.Context, actor identity.Actor, query ListWorkItemsQuery) (*pagination.Result[*WorkItem], error)
	UpdateWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string, props UpdateWorkItemProps) (*WorkItem, error)
	ChangeStatus(ctx context.Context, actor identity.Actor, organizationID, itemID string, status Status, reason string) (*WorkItem, error)
	// Assign clears the assignee when principalID is nil.
	Assign(ctx context.Context, actor identity.Actor, organizationID, itemID string, principalID *string) (*WorkItem, error)
	ArchiveWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*WorkItem, error)
	RestoreWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*WorkItem, error)
	AddCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID, description string) (*WorkItem, error)
	UpdateCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID, description string) (*WorkItem, error)
	MoveCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID string, position int) (*WorkItem, error)
	RemoveCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID string) (*WorkItem, error)
	// ProposeCriterionMet records an agent Session's claim for a person to
	// confirm. Only an agent Session may propose.
	ProposeCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID string, kind EvidenceKind, reference string) (*WorkItem, error)
	MarkCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID string, kind EvidenceKind, reference string) (*WorkItem, error)
	MarkCriterionUnmet(ctx context.Context, actor identity.Actor, organizationID, itemID, criterionID string) (*WorkItem, error)
}
