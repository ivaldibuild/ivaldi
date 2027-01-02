package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// SettingUsage finds the Projects a setting value applies to, for
// capabilities that warn before something a setting names stops working. It
// does not authorize.
type SettingUsage interface {
	// ProjectsUsing returns the Organization's active Projects whose effective
	// value for key is value, sorted by display name.
	ProjectsUsing(ctx context.Context, organizationID, key string, value json.RawMessage) ([]*Project, error)
}

// NewSettingUsage returns a SettingUsage over the same sources as
// NewSettingResolver.
func NewSettingUsage(repo Repository, definitions *Definitions, locks LockSource) (SettingUsage, error) {
	if repo == nil || definitions == nil || locks == nil {
		return nil, fmt.Errorf("setting usage: a Repository, Definitions, and a LockSource are required")
	}
	return &usage{repo: repo, definitions: definitions, locks: locks}, nil
}

type usage struct {
	repo        Repository
	definitions *Definitions
	locks       LockSource
}

func (u *usage) ProjectsUsing(ctx context.Context, organizationID, key string, value json.RawMessage) ([]*Project, error) {
	def, ok := u.definitions.Lookup(key)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownSetting, key)
	}
	stored, err := u.repo.SettingsByKey(ctx, organizationID, key)
	if err != nil {
		return nil, fmt.Errorf("read setting %s: %w", key, err)
	}
	candidates, err := u.candidates(ctx, organizationID, stored, value)
	if err != nil {
		return nil, err
	}
	// A candidate may still resolve to another value: its own, or a locked one.
	lockedAt := map[string]Level{}
	out := []*Project{}
	for _, p := range candidates {
		at, ok := lockedAt[p.WorkspaceID()]
		if !ok {
			locked, err := u.locks.LockedKeys(ctx, organizationID, p.WorkspaceID())
			if err != nil {
				return nil, fmt.Errorf("read setting locks: %w", err)
			}
			at = locked[key]
			lockedAt[p.WorkspaceID()] = at
		}
		var applying []*Setting
		for _, s := range stored {
			if scope := s.Scope(); (scope.WorkspaceID == "" || scope.WorkspaceID == p.WorkspaceID()) &&
				(scope.ProjectID == "" || scope.ProjectID == p.ID()) {
				applying = append(applying, s)
			}
		}
		if bytes.Equal(resolve(def, applying, at).Value, value) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *Project) int { return strings.Compare(a.DisplayName(), b.DisplayName()) })
	return out, nil
}

// candidates returns the active Projects at or below each level value is
// stored at, each once.
func (u *usage) candidates(ctx context.Context, organizationID string, stored []*Setting, value json.RawMessage) ([]*Project, error) {
	var workspaceIDs, projectIDs []string
	for _, s := range stored {
		if !bytes.Equal(s.Value(), value) {
			continue
		}
		switch s.Scope().Level() {
		case LevelProject:
			projectIDs = append(projectIDs, s.Scope().ProjectID)
		case LevelWorkspace:
			workspaceIDs = append(workspaceIDs, s.Scope().WorkspaceID)
		case LevelOrganization:
			workspaces, err := u.repo.ListWorkspaces(ctx, organizationID, false)
			if err != nil {
				return nil, err
			}
			for _, w := range workspaces {
				workspaceIDs = append(workspaceIDs, w.ID())
			}
		}
	}
	found := map[string]*Project{}
	if len(projectIDs) > 0 {
		projects, err := u.repo.GetProjects(ctx, organizationID, projectIDs)
		if err != nil {
			return nil, err
		}
		for _, p := range projects {
			if !p.Archived() {
				found[p.ID()] = p
			}
		}
	}
	slices.Sort(workspaceIDs)
	for _, workspaceID := range slices.Compact(workspaceIDs) {
		query := ListProjectsQuery{OrganizationID: organizationID, WorkspaceID: workspaceID, Page: pagination.Query{Limit: 100}}
		for {
			page, err := u.repo.ListProjects(ctx, query)
			if err != nil {
				return nil, err
			}
			for _, p := range page.Items {
				found[p.ID()] = p
			}
			if !page.HasNext {
				break
			}
			query.Page.NextCursor = page.NextCursor
		}
	}
	out := make([]*Project, 0, len(found))
	for _, p := range found {
		out = append(out, p)
	}
	return out, nil
}
