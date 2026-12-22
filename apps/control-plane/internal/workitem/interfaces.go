package workitem

import (
	"context"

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
	ListWorkItems(ctx context.Context, query ListWorkItemsQuery) (*pagination.Result[*WorkItem], error)
}
