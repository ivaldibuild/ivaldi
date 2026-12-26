package items

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type authorized struct {
	next  workitem.WorkItemService
	authz authorization.Authorizer
}

func (a *authorized) allow(ctx context.Context, actor identity.Actor, organizationID, projectID, permission, action string, proposal any) (context.Context, error) {
	if projectID == "" {
		return nil, workitem.ErrInvalid
	}
	d, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, OrganizationID: organizationID, ResourceID: projectID,
		Permission: permission, Action: action, Proposal: proposal,
	})
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

// A Work Item never changes Projects. Read its Project for the decision,
// then reload the item under lock when applying the change.
func (a *authorized) manage(ctx context.Context, actor identity.Actor, organizationID, itemID, action string, proposal any) (context.Context, error) {
	w, err := a.next.GetWorkItem(ctx, actor, organizationID, itemID)
	if err != nil {
		return nil, err
	}
	return a.allow(ctx, actor, organizationID, w.ProjectID(), workitem.PermissionWorkItemManage, action, proposal)
}

func (a *authorized) CreateWorkItem(ctx context.Context, actor identity.Actor, in workitem.CreateWorkItemInput) (*workitem.WorkItem, error) {
	ctx, err := a.allow(ctx, actor, in.OrganizationID, in.ProjectID, workitem.PermissionWorkItemCreate, workitem.ActionWorkItemCreate, in)
	if err != nil {
		return nil, err
	}
	return a.next.CreateWorkItem(ctx, actor, in)
}

func (a *authorized) GetWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*workitem.WorkItem, error) {
	w, err := a.next.GetWorkItem(ctx, actor, organizationID, itemID)
	if err != nil {
		return nil, err
	}
	if _, err := a.allow(ctx, actor, organizationID, w.ProjectID(), workitem.PermissionWorkItemRead, workitem.ActionWorkItemRead, nil); err != nil {
		return nil, err
	}
	return w, nil
}

func (a *authorized) GetWorkItemByNumber(ctx context.Context, actor identity.Actor, organizationID, projectID string, number int64) (*workitem.WorkItem, error) {
	ctx, err := a.allow(ctx, actor, organizationID, projectID, workitem.PermissionWorkItemRead, workitem.ActionWorkItemRead, nil)
	if err != nil {
		return nil, err
	}
	return a.next.GetWorkItemByNumber(ctx, actor, organizationID, projectID, number)
}

func (a *authorized) ListWorkItems(ctx context.Context, actor identity.Actor, query workitem.ListWorkItemsQuery) (*pagination.Result[*workitem.WorkItem], error) {
	ctx, err := a.allow(ctx, actor, query.OrganizationID, query.ProjectID, workitem.PermissionWorkItemRead, workitem.ActionWorkItemList, nil)
	if err != nil {
		return nil, err
	}
	return a.next.ListWorkItems(ctx, actor, query)
}

func (a *authorized) UpdateWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string, props workitem.UpdateWorkItemProps) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemUpdate, props)
	if err != nil {
		return nil, err
	}
	return a.next.UpdateWorkItem(ctx, actor, organizationID, itemID, props)
}

func (a *authorized) ChangeStatus(ctx context.Context, actor identity.Actor, organizationID, itemID string, status workitem.Status, reason string) (*workitem.WorkItem, error) {
	if !actor.IsUser() {
		return nil, authorization.ErrDenied
	}
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemChangeStatus, struct {
		Status workitem.Status
		Reason string
	}{status, reason})
	if err != nil {
		return nil, err
	}
	return a.next.ChangeStatus(ctx, actor, organizationID, itemID, status, reason)
}

func (a *authorized) Assign(ctx context.Context, actor identity.Actor, organizationID, itemID string, principalID *string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemAssign, principalID)
	if err != nil {
		return nil, err
	}
	return a.next.Assign(ctx, actor, organizationID, itemID, principalID)
}

func (a *authorized) ArchiveWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemArchive, nil)
	if err != nil {
		return nil, err
	}
	return a.next.ArchiveWorkItem(ctx, actor, organizationID, itemID)
}

func (a *authorized) RestoreWorkItem(ctx context.Context, actor identity.Actor, organizationID, itemID string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemRestore, nil)
	if err != nil {
		return nil, err
	}
	return a.next.RestoreWorkItem(ctx, actor, organizationID, itemID)
}

func (a *authorized) AddCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, description string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemAddCriterion, description)
	if err != nil {
		return nil, err
	}
	return a.next.AddCriterion(ctx, actor, organizationID, itemID, description)
}

func (a *authorized) UpdateCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID, description string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemUpdateCriterion, struct{ CriterionID, Description string }{criterionID, description})
	if err != nil {
		return nil, err
	}
	return a.next.UpdateCriterion(ctx, actor, organizationID, itemID, criterionID, description)
}

func (a *authorized) MoveCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string, position int) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemMoveCriterion, struct {
		CriterionID string
		Position    int
	}{criterionID, position})
	if err != nil {
		return nil, err
	}
	return a.next.MoveCriterion(ctx, actor, organizationID, itemID, criterionID, position)
}

func (a *authorized) RemoveCriterion(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemRemoveCriterion, criterionID)
	if err != nil {
		return nil, err
	}
	return a.next.RemoveCriterion(ctx, actor, organizationID, itemID, criterionID)
}

func (a *authorized) ProposeCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string, kind workitem.EvidenceKind, reference string) (*workitem.WorkItem, error) {
	if !actor.IsAgent() {
		return nil, authorization.ErrDenied
	}
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemProposeCriterion, struct {
		CriterionID string
		Kind        workitem.EvidenceKind
		Reference   string
	}{criterionID, kind, reference})
	if err != nil {
		return nil, err
	}
	return a.next.ProposeCriterionMet(ctx, actor, organizationID, itemID, criterionID, kind, reference)
}

func (a *authorized) MarkCriterionMet(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string, kind workitem.EvidenceKind, reference string) (*workitem.WorkItem, error) {
	if !actor.IsUser() {
		return nil, authorization.ErrDenied
	}
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemMarkCriterionMet, struct {
		CriterionID string
		Kind        workitem.EvidenceKind
		Reference   string
	}{criterionID, kind, reference})
	if err != nil {
		return nil, err
	}
	return a.next.MarkCriterionMet(ctx, actor, organizationID, itemID, criterionID, kind, reference)
}

func (a *authorized) MarkCriterionUnmet(ctx context.Context, actor identity.Actor, organizationID, itemID string, criterionID string) (*workitem.WorkItem, error) {
	ctx, err := a.manage(ctx, actor, organizationID, itemID, workitem.ActionWorkItemMarkCriterionUnmet, criterionID)
	if err != nil {
		return nil, err
	}
	return a.next.MarkCriterionUnmet(ctx, actor, organizationID, itemID, criterionID)
}
