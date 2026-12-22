package workitem

import (
	"context"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/team"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
)

// Lookup lets other capabilities read Work Items after authorizing their own
// operations. It also reports what would prevent a Team or Project archive.
type Lookup struct {
	repo WorkItemRepository
}

func NewLookup(repo WorkItemRepository) *Lookup { return &Lookup{repo: repo} }

func (l *Lookup) LookupWorkItem(ctx context.Context, organizationID, itemID string) (*WorkItem, error) {
	return l.repo.GetWorkItem(ctx, organizationID, itemID)
}

func (l *Lookup) ActiveOwned(ctx context.Context, organizationID, teamID string) ([]team.Owned, error) {
	n, err := l.repo.CountOpenWorkItemsOwnedBy(ctx, organizationID, teamID)
	if err != nil {
		return nil, fmt.Errorf("count open work items: %w", err)
	}
	return []team.Owned{{Capability: "workitem", Kind: "Work Item", Count: n}}, nil
}

func (l *Lookup) ActiveDependents(ctx context.Context, target workspace.ArchiveTarget) ([]workspace.Dependency, error) {
	if target.ProjectID == "" {
		return nil, nil
	}
	n, err := l.repo.CountActiveWorkItems(ctx, target.OrganizationID, target.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("count active work items: %w", err)
	}
	return []workspace.Dependency{{Capability: "workitem", Kind: "Work Item", Count: n}}, nil
}
