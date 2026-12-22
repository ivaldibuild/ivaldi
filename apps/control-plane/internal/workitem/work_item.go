// Package workitem owns Project work and its ordered acceptance criteria.
// Only the Work Item changes its criteria and records their events.
package workitem

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/pointers"
)

const AggregateWorkItem = "workitem.WorkItem"

func init() {
	id.MustRegister(WorkItem{}.Prefix(), AggregateWorkItem)
	id.MustRegister(AcceptanceCriterion{}.Prefix(), "workitem.AcceptanceCriterion")
}

// WorkItem keeps its Project and number for its lifetime, including on archive.
type WorkItem struct {
	aggregate.Root
	organizationID      string
	workspaceID         string
	projectID           string
	number              int64
	title               string
	description         string
	kind                Kind
	priority            Priority
	labels              []string
	status              Status
	startedAt           *time.Time
	completedAt         *time.Time
	blockedReason       *string
	ownerTeamID         string
	assigneePrincipalID *string
	criteria            []*AcceptanceCriterion
	createdAt           time.Time
	updatedAt           time.Time
	archivedAt          *time.Time
}

// WorkItemSnapshot is the state carried by events and read by the repository.
type WorkItemSnapshot struct {
	ID                  string                        `json:"id"`
	OrganizationID      string                        `json:"organization_id"`
	WorkspaceID         string                        `json:"workspace_id"`
	ProjectID           string                        `json:"project_id"`
	Number              int64                         `json:"number"`
	Title               string                        `json:"title"`
	Description         string                        `json:"description"`
	Kind                Kind                          `json:"kind" enum:"task,bug,feature,chore,incident"`
	Priority            Priority                      `json:"priority" enum:"none,low,medium,high,urgent"`
	Labels              []string                      `json:"labels"`
	Status              Status                        `json:"status" enum:"open,ready,in_progress,in_review,blocked,done,cancelled"`
	StartedAt           *time.Time                    `json:"started_at"`
	CompletedAt         *time.Time                    `json:"completed_at"`
	BlockedReason       *string                       `json:"blocked_reason"`
	OwnerTeamID         string                        `json:"owner_team_id"`
	AssigneePrincipalID *string                       `json:"assignee_principal_id"`
	AcceptanceCriteria  []AcceptanceCriterionSnapshot `json:"acceptance_criteria"`
	CreatedAt           time.Time                     `json:"created_at"`
	UpdatedAt           time.Time                     `json:"updated_at"`
	ArchivedAt          *time.Time                    `json:"archived_at"`
}

// NewWorkItemProps supplies a number allocated within the Project. A repository
// rebuilding an item supplies its timestamps and criteria in position order.
type NewWorkItemProps struct {
	OrganizationID      string
	WorkspaceID         string
	ProjectID           string
	Number              int64
	Title               string
	Description         string
	Kind                Kind
	Priority            Priority
	Labels              []string
	Status              Status
	StartedAt           *time.Time
	CompletedAt         *time.Time
	BlockedReason       *string
	OwnerTeamID         string
	AssigneePrincipalID *string
	AcceptanceCriteria  []NewAcceptanceCriterionProps
	CreatedAt           *time.Time
	UpdatedAt           *time.Time
	ArchivedAt          *time.Time
}

// NewWorkItem creates an open task by default. Supplying a stored ID rebuilds
// the item without emitting creation or criterion events.
func NewWorkItem(p NewWorkItemProps, workItemID *string) (*WorkItem, error) {
	if strings.TrimSpace(p.OrganizationID) == "" || strings.TrimSpace(p.WorkspaceID) == "" || strings.TrimSpace(p.ProjectID) == "" {
		return nil, fmt.Errorf("%w: organization, workspace and project IDs are required", ErrInvalid)
	}
	if p.Number <= 0 {
		return nil, fmt.Errorf("%w: work item number must be positive", ErrInvalid)
	}
	root, err := aggregate.NewRoot(WorkItem{}.Prefix(), workItemID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if root.IsNew() {
		p.Kind = cmp.Or(p.Kind, KindTask)
		p.Priority = cmp.Or(p.Priority, PriorityNone)
		p.Status = cmp.Or(p.Status, StatusOpen)
	}
	p.Title = strings.TrimSpace(p.Title)
	if err := validateDetails(p.Title, p.Kind, p.Priority, p.OwnerTeamID); err != nil {
		return nil, err
	}
	labels, err := normalizeLabels(p.Labels)
	if err != nil {
		return nil, err
	}
	if p.AssigneePrincipalID != nil {
		if err := validatePrincipal(*p.AssigneePrincipalID); err != nil {
			return nil, err
		}
	}
	reason := strings.TrimSpace(optional.Or(p.BlockedReason, ""))
	if err := p.Status.validate(reason); err != nil {
		return nil, err
	}
	now := clock.Now()
	if root.IsNew() {
		if p.Status.working() {
			p.StartedAt = &now
		}
		if p.Status.Terminal() {
			p.CompletedAt = &now
		}
	}
	if (p.Status.working() && p.StartedAt == nil) || p.Status.Terminal() != (p.CompletedAt != nil) {
		return nil, fmt.Errorf("%w: timestamps do not match status %q", ErrInvalid, p.Status)
	}
	w := &WorkItem{
		Root:                root,
		organizationID:      p.OrganizationID,
		workspaceID:         p.WorkspaceID,
		projectID:           p.ProjectID,
		number:              p.Number,
		title:               p.Title,
		description:         p.Description,
		kind:                p.Kind,
		priority:            p.Priority,
		labels:              labels,
		status:              p.Status,
		startedAt:           clock.CopyTime(p.StartedAt),
		completedAt:         clock.CopyTime(p.CompletedAt),
		blockedReason:       optional.Of(reason),
		ownerTeamID:         p.OwnerTeamID,
		assigneePrincipalID: pointers.Copy(p.AssigneePrincipalID),
		createdAt:           optional.Or(p.CreatedAt, now),
		updatedAt:           optional.Or(p.UpdatedAt, now),
		archivedAt:          clock.CopyTime(p.ArchivedAt),
	}
	seen := make(map[string]bool, len(p.AcceptanceCriteria))
	for _, props := range p.AcceptanceCriteria {
		c, err := newCriterion(props, now)
		if err != nil {
			return nil, err
		}
		if seen[c.ID()] {
			return nil, fmt.Errorf("%w: duplicate criterion %s", ErrInvalid, c.ID())
		}
		seen[c.ID()] = true
		w.criteria = append(w.criteria, c)
	}
	if w.IsNew() {
		w.RecordEvent(WorkItemCreated{w.Snapshot()})
	}
	return w, nil
}

func (WorkItem) Prefix() string                  { return "wki" }
func (w *WorkItem) OrganizationID() string       { return w.organizationID }
func (w *WorkItem) WorkspaceID() string          { return w.workspaceID }
func (w *WorkItem) ProjectID() string            { return w.projectID }
func (w *WorkItem) Number() int64                { return w.number }
func (w *WorkItem) Title() string                { return w.title }
func (w *WorkItem) Description() string          { return w.description }
func (w *WorkItem) Kind() Kind                   { return w.kind }
func (w *WorkItem) Priority() Priority           { return w.priority }
func (w *WorkItem) Labels() []string             { return slices.Clone(w.labels) }
func (w *WorkItem) Status() Status               { return w.status }
func (w *WorkItem) StartedAt() *time.Time        { return clock.CopyTime(w.startedAt) }
func (w *WorkItem) CompletedAt() *time.Time      { return clock.CopyTime(w.completedAt) }
func (w *WorkItem) BlockedReason() *string       { return pointers.Copy(w.blockedReason) }
func (w *WorkItem) OwnerTeamID() string          { return w.ownerTeamID }
func (w *WorkItem) AssigneePrincipalID() *string { return pointers.Copy(w.assigneePrincipalID) }
func (w *WorkItem) CreatedAt() time.Time         { return w.createdAt }
func (w *WorkItem) UpdatedAt() time.Time         { return w.updatedAt }
func (w *WorkItem) ArchivedAt() *time.Time       { return clock.CopyTime(w.archivedAt) }
func (w *WorkItem) Archived() bool               { return w.archivedAt != nil }

func (w *WorkItem) Snapshot() WorkItemSnapshot {
	return WorkItemSnapshot{
		ID:                  w.ID(),
		OrganizationID:      w.organizationID,
		WorkspaceID:         w.workspaceID,
		ProjectID:           w.projectID,
		Number:              w.number,
		Title:               w.title,
		Description:         w.description,
		Kind:                w.kind,
		Priority:            w.priority,
		Labels:              w.Labels(),
		Status:              w.status,
		StartedAt:           w.StartedAt(),
		CompletedAt:         w.CompletedAt(),
		BlockedReason:       w.BlockedReason(),
		OwnerTeamID:         w.ownerTeamID,
		AssigneePrincipalID: w.AssigneePrincipalID(),
		AcceptanceCriteria:  w.AcceptanceCriteria(),
		CreatedAt:           w.createdAt,
		UpdatedAt:           w.updatedAt,
		ArchivedAt:          w.ArchivedAt(),
	}
}

func (w *WorkItem) checkActive() error {
	if w.Archived() {
		return fmt.Errorf("%w: work item %s", ErrArchived, w.ID())
	}
	return nil
}

// UpdateWorkItemProps changes only the fields supplied. An empty slice clears labels.
type UpdateWorkItemProps struct {
	Title       *string
	Description *string
	Kind        *Kind
	Priority    *Priority
	Labels      []string
	OwnerTeamID *string
}

func (w *WorkItem) Update(p UpdateWorkItemProps) error {
	if err := w.checkActive(); err != nil {
		return err
	}
	title := strings.TrimSpace(optional.Or(p.Title, w.title))
	description := optional.Or(p.Description, w.description)
	kind := optional.Or(p.Kind, w.kind)
	priority := optional.Or(p.Priority, w.priority)
	owner := optional.Or(p.OwnerTeamID, w.ownerTeamID)
	if err := validateDetails(title, kind, priority, owner); err != nil {
		return err
	}
	labels := w.labels
	if p.Labels != nil {
		var err error
		labels, err = normalizeLabels(p.Labels)
		if err != nil {
			return err
		}
	}
	if title == w.title && description == w.description && kind == w.kind && priority == w.priority &&
		owner == w.ownerTeamID && slices.Equal(labels, w.labels) {
		return nil
	}
	w.title, w.description, w.kind, w.priority = title, description, kind, priority
	w.ownerTeamID, w.labels = owner, labels
	w.updatedAt = clock.Now()
	w.RecordEvent(WorkItemUpdated{w.Snapshot()})
	return nil
}

// ChangeStatus allows direct moves. The first start survives reopening.
// A reason belongs only to a block, and completion only to a terminal status.
func (w *WorkItem) ChangeStatus(status Status, reason string) error {
	if err := w.checkActive(); err != nil {
		return err
	}
	reason = strings.TrimSpace(reason)
	if err := status.validate(reason); err != nil {
		return err
	}
	if w.status == status && optional.Or(w.blockedReason, "") == reason {
		return nil
	}
	previous := w.status
	now := clock.Now()
	w.status, w.blockedReason = status, optional.Of(reason)
	if status.working() && w.startedAt == nil {
		w.startedAt = &now
	}
	w.completedAt = nil
	if status.Terminal() {
		w.completedAt = &now
	}
	w.updatedAt = now
	w.RecordEvent(WorkItemStatusChanged{WorkItem: w.Snapshot(), PreviousStatus: previous})
	return nil
}

// Assign sets the responsible principal, or clears it when given nil.
// The caller checks the principal's kind, access and active status.
func (w *WorkItem) Assign(principalID *string) error {
	if err := w.checkActive(); err != nil {
		return err
	}
	if principalID != nil {
		if err := validatePrincipal(*principalID); err != nil {
			return err
		}
	}
	if pointers.Equal(w.assigneePrincipalID, principalID) {
		return nil
	}
	previous := w.assigneePrincipalID
	w.assigneePrincipalID = pointers.Copy(principalID)
	w.updatedAt = clock.Now()
	w.RecordEvent(WorkItemAssigneeChanged{WorkItem: w.Snapshot(), PreviousAssigneePrincipalID: previous})
	return nil
}

func (w *WorkItem) Archive() {
	if !w.Archived() {
		now := clock.Now()
		w.archivedAt = &now
		w.updatedAt = now
		w.RecordEvent(WorkItemArchived{w.Snapshot()})
	}
}

func (w *WorkItem) Restore() {
	if w.Archived() {
		w.archivedAt = nil
		w.updatedAt = clock.Now()
		w.RecordEvent(WorkItemRestored{w.Snapshot()})
	}
}
