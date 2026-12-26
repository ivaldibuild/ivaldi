// Package items implements the Project-scoped Work Item service and HTTP API.
package items

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/outbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
	"github.com/ivaldibuild/ivaldi/pkg/transaction"
)

type Projects interface {
	LookupProject(ctx context.Context, organizationID, projectID string) (*workspace.Project, error)
}

type Teams interface {
	IsActiveTeam(ctx context.Context, organizationID, teamID string) (bool, error)
}

type service struct {
	repo       workitem.WorkItemRepository
	projects   Projects
	teams      Teams
	principals iam.PrincipalRepository
	access     iam.AccessRepository
	writer     change.Writer
}

type options struct {
	service
	authz authorization.Authorizer
}

type ServiceOption func(*options)

func WithWorkItemRepo(r workitem.WorkItemRepository) ServiceOption {
	return func(o *options) { o.repo = r }
}
func WithProjects(p Projects) ServiceOption { return func(o *options) { o.projects = p } }
func WithTeams(t Teams) ServiceOption       { return func(o *options) { o.teams = t } }
func WithPrincipals(p iam.PrincipalRepository) ServiceOption {
	return func(o *options) { o.principals = p }
}
func WithAccessRepo(a iam.AccessRepository) ServiceOption { return func(o *options) { o.access = a } }
func WithAuthorizer(a authorization.Authorizer) ServiceOption {
	return func(o *options) { o.authz = a }
}
func WithTransactor(tx transaction.Transactor) ServiceOption {
	return func(o *options) { o.writer.Tx = tx }
}
func WithOutboxRecorder(r outbox.Recorder) ServiceOption {
	return func(o *options) { o.writer.Outbox = r }
}
func WithAuditRecorder(r audit.Recorder) ServiceOption {
	return func(o *options) { o.writer.Audit = r }
}

// NewService exposes only the authorizing wrapper.
func NewService(opts ...ServiceOption) (workitem.WorkItemService, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	for _, dep := range []struct {
		name string
		ok   bool
	}{
		{"WorkItemRepo", o.repo != nil}, {"Projects", o.projects != nil}, {"Teams", o.teams != nil},
		{"Principals", o.principals != nil}, {"AccessRepo", o.access != nil}, {"Authorizer", o.authz != nil},
	} {
		if !dep.ok {
			return nil, fmt.Errorf("work item service: %s is required", dep.name)
		}
	}
	if err := o.writer.Check(); err != nil {
		return nil, fmt.Errorf("work item service: %w", err)
	}
	return &authorized{next: &o.service, authz: o.authz}, nil
}

func (s *service) activeProject(ctx context.Context, org, projectID string) (*workspace.Project, error) {
	p, err := s.projects.LookupProject(ctx, org, projectID)
	if errors.Is(err, workspace.ErrNotFound) {
		return nil, workitem.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("look up project: %w", err)
	}
	if p.Archived() {
		return nil, workitem.ErrArchived
	}
	return p, nil
}

func (s *service) checkTeam(ctx context.Context, org, teamID string) error {
	active, err := s.teams.IsActiveTeam(ctx, org, teamID)
	if err != nil {
		return fmt.Errorf("check owning team: %w", err)
	}
	if !active {
		return workitem.ErrInactiveTeam
	}
	return nil
}

// Assignment is to a durable principal. An Agent's own grants, including
// Team and ancestor grants, determine whether it can read this Project.
func (s *service) checkAssignee(ctx context.Context, w *workitem.WorkItem) error {
	id := w.AssigneePrincipalID()
	if id == nil {
		return nil
	}
	p, err := s.principals.Get(ctx, w.OrganizationID(), *id)
	if errors.Is(err, iam.ErrNotFound) {
		return workitem.ErrInvalidAssignee
	}
	if err != nil {
		return fmt.Errorf("look up assignee: %w", err)
	}
	if p.Status != iam.PrincipalActive || (p.Kind != iam.PrincipalUser && p.Kind != iam.PrincipalAgent) {
		return workitem.ErrInvalidAssignee
	}
	if p.Kind == iam.PrincipalAgent {
		access, err := s.access.Access(ctx, iam.AccessQuery{
			OrganizationID: w.OrganizationID(), PrincipalID: *id, ResourceID: w.ProjectID(), At: clock.Now(),
		})
		if err != nil {
			return fmt.Errorf("check agent access: %w", err)
		}
		if !access.OrganizationActive || !access.ResourceFound || access.PrincipalStatus != iam.PrincipalActive || !access.RolesAllow(workitem.PermissionWorkItemRead) {
			return workitem.ErrAgentAccess
		}
	}
	return nil
}

func (s *service) CreateWorkItem(ctx context.Context, actor identity.Actor, in workitem.CreateWorkItemInput) (*workitem.WorkItem, error) {
	var w *workitem.WorkItem
	err := s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		project, err := s.activeProject(ctx, in.OrganizationID, in.ProjectID)
		if err != nil {
			return err
		}
		owner := cmp.Or(in.OwnerTeamID, project.OwnerTeamID())
		if err := s.checkTeam(ctx, in.OrganizationID, owner); err != nil {
			return err
		}
		number, err := s.repo.NextWorkItemNumber(ctx, in.OrganizationID, in.ProjectID)
		if err != nil {
			return fmt.Errorf("allocate work item number: %w", err)
		}
		criteria := make([]workitem.NewAcceptanceCriterionProps, len(in.AcceptanceCriteria))
		for i, description := range in.AcceptanceCriteria {
			criteria[i].Description = description
		}
		w, err = workitem.NewWorkItem(workitem.NewWorkItemProps{
			OrganizationID: in.OrganizationID, WorkspaceID: project.WorkspaceID(), ProjectID: in.ProjectID,
			Number: number, Title: in.Title, Description: in.Description, Kind: in.Kind, Priority: in.Priority,
			Labels: in.Labels, OwnerTeamID: owner, AssigneePrincipalID: in.AssigneePrincipalID, AcceptanceCriteria: criteria,
		}, nil)
		if err != nil {
			return err
		}
		if err := s.checkAssignee(ctx, w); err != nil {
			return err
		}
		if err := s.repo.CreateWorkItem(ctx, w); err != nil {
			return fmt.Errorf("create work item: %w", err)
		}
		if err := s.writer.Events(ctx, workitem.AggregateWorkItem, w.ID(), w); err != nil {
			return err
		}
		return s.writer.AuditRecord(ctx, audit.Event{
			Type: workitem.EventWorkItemCreated, OrganizationID: in.OrganizationID, ResourceID: w.ID(), Actor: actor, After: w.Snapshot(),
		})
	})
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (s *service) GetWorkItem(ctx context.Context, _ identity.Actor, org, itemID string) (*workitem.WorkItem, error) {
	return s.repo.GetWorkItem(ctx, org, itemID)
}

func (s *service) GetWorkItemByNumber(ctx context.Context, _ identity.Actor, org, projectID string, number int64) (*workitem.WorkItem, error) {
	return s.repo.GetWorkItemByNumber(ctx, org, projectID, number)
}

func (s *service) ListWorkItems(ctx context.Context, _ identity.Actor, query workitem.ListWorkItemsQuery) (*pagination.Result[*workitem.WorkItem], error) {
	return s.repo.ListWorkItems(ctx, query)
}

func (s *service) change(ctx context.Context, actor identity.Actor, org, itemID, event string, apply func(context.Context, *workitem.WorkItem) error) (*workitem.WorkItem, error) {
	return change.Run(ctx, s.writer, actor, change.Spec[*workitem.WorkItem]{
		AggregateType: workitem.AggregateWorkItem,
		AggregateID:   func(w *workitem.WorkItem) string { return w.ID() },
		Load: func(ctx context.Context) (*workitem.WorkItem, error) {
			return s.repo.GetWorkItemForUpdate(ctx, org, itemID)
		},
		Apply:    apply,
		Save:     s.repo.UpdateWorkItem,
		Snapshot: func(w *workitem.WorkItem) any { return w.Snapshot() },
		Event: func(w *workitem.WorkItem) audit.Event {
			return audit.Event{Type: event, OrganizationID: org, ResourceID: w.ID()}
		},
	})
}

func (s *service) UpdateWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string, props workitem.UpdateWorkItemProps) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemUpdated, func(ctx context.Context, w *workitem.WorkItem) error {
		if props.OwnerTeamID != nil {
			if err := s.checkTeam(ctx, organizationID, *props.OwnerTeamID); err != nil {
				return err
			}
		}
		return w.Update(props)
	})
}

func (s *service) ChangeStatus(ctx context.Context, actor identity.Actor, organizationID, itemID string, status workitem.Status, reason string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemStatusChanged, func(ctx context.Context, w *workitem.WorkItem) error {
		// A Team may have been archived while its work was finished.
		if w.Status().Terminal() && !status.Terminal() {
			if err := s.checkTeam(ctx, organizationID, w.OwnerTeamID()); err != nil {
				return err
			}
		}
		return w.ChangeStatus(status, reason)
	})
}

func (s *service) Assign(ctx context.Context, actor identity.Actor, organizationID, itemID string, principalID *string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemAssigneeChanged, func(ctx context.Context, w *workitem.WorkItem) error {
		if err := w.Assign(principalID); err != nil {
			return err
		}
		return s.checkAssignee(ctx, w)
	})
}

func (s *service) ArchiveWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemArchived, func(ctx context.Context, w *workitem.WorkItem) error {
		if w.Archived() {
			return change.ErrUnchanged
		}
		w.Archive()
		return nil
	})
}

func (s *service) RestoreWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemRestored, func(ctx context.Context, w *workitem.WorkItem) error {
		if !w.Archived() {
			return change.ErrUnchanged
		}
		if _, err := s.activeProject(ctx, organizationID, w.ProjectID()); err != nil {
			return err
		}
		if err := s.checkTeam(ctx, organizationID, w.OwnerTeamID()); err != nil {
			return err
		}
		w.Restore()
		return nil
	})
}

func (s *service) AddCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, description string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionAdded, func(_ context.Context, w *workitem.WorkItem) error {
		_, err := w.AddCriterion(description)
		return err
	})
}

func (s *service) UpdateCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID, description string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionUpdated, func(_ context.Context, w *workitem.WorkItem) error {
		return w.UpdateCriterion(criterionID, description)
	})
}

func (s *service) MoveCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string, position int) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionMoved, func(_ context.Context, w *workitem.WorkItem) error {
		return w.MoveCriterion(criterionID, position)
	})
}

func (s *service) RemoveCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionRemoved, func(_ context.Context, w *workitem.WorkItem) error {
		return w.RemoveCriterion(criterionID)
	})
}

func (s *service) ProposeCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string, kind workitem.EvidenceKind, reference string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionProposed, func(_ context.Context, w *workitem.WorkItem) error {
		return w.ProposeCriterionMet(criterionID, kind, reference, actor.SessionID, actor.PrincipalID)
	})
}

func (s *service) MarkCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string, kind workitem.EvidenceKind, reference string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionMet, func(_ context.Context, w *workitem.WorkItem) error {
		return w.MarkCriterionMet(criterionID, kind, reference, actor.PrincipalID)
	})
}

func (s *service) MarkCriterionUnmet(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string) (*workitem.WorkItem, error) {
	return s.change(ctx, actor, organizationID, itemID, workitem.EventWorkItemCriterionUnmet, func(_ context.Context, w *workitem.WorkItem) error {
		return w.MarkCriterionUnmet(criterionID)
	})
}
