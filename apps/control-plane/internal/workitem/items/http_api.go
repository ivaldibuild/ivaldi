package items

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type Controller struct {
	service workitem.WorkItemService
}

func NewController(service workitem.WorkItemService) *Controller {
	return &Controller{service: service}
}

type WorkItemResponse struct {
	Body api.Response[workitem.WorkItemSnapshot]
}

type WorkItemListResponse struct {
	Body api.Response[pagination.Result[workitem.WorkItemSnapshot]]
}

func (c *Controller) RegisterRoutes(h huma.API) {
	const collection = "/projects/{project_id}/work-items"
	const item = "/work-items/{work_item_id}"
	const criteria = item + "/criteria"
	const criterion = criteria + "/{criterion_id}"

	huma.Register(h, operation("list-work-items", http.MethodGet, collection, "List a Project's Work Items", 0), c.listWorkItems)
	register(h, "create-work-item", http.MethodPost, collection, "Create a Work Item in a Project", http.StatusCreated, c.createWorkItem)
	register(h, "get-work-item-by-number", http.MethodGet, collection+"/{number}", "Get a Work Item by Project and number", 0, c.getWorkItemByNumber)
	register(h, "get-work-item", http.MethodGet, item, "Get a Work Item by ID", 0, c.getWorkItem)
	register(h, "update-work-item", http.MethodPatch, item, "Update a Work Item", 0, c.updateWorkItem)
	register(h, "change-work-item-status", http.MethodPut, item+"/status", "Set a Work Item's status", 0, c.changeWorkItemStatus)
	register(h, "assign-work-item", http.MethodPut, item+"/assignee", "Assign a Work Item to a user or Agent", 0, c.assignWorkItem)
	register(h, "unassign-work-item", http.MethodDelete, item+"/assignee", "Clear a Work Item's assignee", 0, c.unassignWorkItem)
	register(h, "archive-work-item", http.MethodPost, item+"/archive", "Archive a Work Item", 0, c.archiveWorkItem)
	register(h, "restore-work-item", http.MethodPost, item+"/restore", "Restore an archived Work Item", 0, c.restoreWorkItem)
	register(h, "add-work-item-criterion", http.MethodPost, criteria, "Append an acceptance criterion", 0, c.addWorkItemCriterion)
	register(h, "update-work-item-criterion", http.MethodPut, criterion, "Change an acceptance criterion", 0, c.updateWorkItemCriterion)
	register(h, "move-work-item-criterion", http.MethodPut, criterion+"/position", "Move an acceptance criterion", 0, c.moveWorkItemCriterion)
	register(h, "remove-work-item-criterion", http.MethodDelete, criterion, "Remove an acceptance criterion", 0, c.removeWorkItemCriterion)
	register(h, "mark-work-item-criterion-met", http.MethodPut, criterion+"/met", "Mark an acceptance criterion met with evidence", 0, c.markWorkItemCriterionMet)
	register(h, "mark-work-item-criterion-unmet", http.MethodDelete, criterion+"/met", "Mark an acceptance criterion unmet, clearing its evidence and any proposal", 0, c.markWorkItemCriterionUnmet)
}

func operation(id, method, path, summary string, status int) huma.Operation {
	return huma.Operation{
		OperationID: id, Method: method, Path: path, Summary: summary, DefaultStatus: status,
		Tags: []string{"work-items"}, Security: []map[string][]string{{api.BearerAuth: {}}},
	}
}

// Every single-item operation returns the complete Work Item, including its
// ordered criteria. Only the authenticated caller supplies the Organization.
func register[I any](h huma.API, id, method, path, summary string, status int, handler func(context.Context, identity.Caller, *I) (*workitem.WorkItem, error)) {
	huma.Register(h, operation(id, method, path, summary, status), func(ctx context.Context, req *I) (*WorkItemResponse, error) {
		who, ok := identity.CallerFrom(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("an access token is required")
		}
		w, err := handler(ctx, who, req)
		if err != nil {
			return nil, httpError(ctx, err)
		}
		return &WorkItemResponse{Body: api.SuccessResponse(nil, w.Snapshot())}, nil
	})
}

func (c *Controller) listWorkItems(ctx context.Context, req *ListWorkItemsRequest) (*WorkItemListResponse, error) {
	who, ok := identity.CallerFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("an access token is required")
	}
	page, err := c.service.ListWorkItems(ctx, who.Actor, req.query(who.OrganizationID))
	if err != nil {
		return nil, httpError(ctx, err)
	}
	snapshots := make([]workitem.WorkItemSnapshot, len(page.Items))
	for i, w := range page.Items {
		snapshots[i] = w.Snapshot()
	}
	result := pagination.NewResult(snapshots, page.TotalCount, page.HasNext, page.HasPrevious, page.NextCursor, page.PreviousCursor)
	return &WorkItemListResponse{Body: api.SuccessResponse(nil, *result)}, nil
}

func (c *Controller) createWorkItem(ctx context.Context, who identity.Caller, req *CreateWorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.CreateWorkItem(ctx, who.Actor, workitem.CreateWorkItemInput{
		OrganizationID: who.OrganizationID, ProjectID: req.ProjectID, Title: req.Body.Title, Description: req.Body.Description,
		Kind: req.Body.Kind, Priority: req.Body.Priority, Labels: req.Body.Labels, OwnerTeamID: req.Body.OwnerTeamID,
		AssigneePrincipalID: req.Body.AssigneePrincipalID, AcceptanceCriteria: req.Body.AcceptanceCriteria,
	})
}

func (c *Controller) getWorkItemByNumber(ctx context.Context, who identity.Caller, req *WorkItemByNumberRequest) (*workitem.WorkItem, error) {
	return c.service.GetWorkItemByNumber(ctx, who.Actor, who.OrganizationID, req.ProjectID, req.Number)
}

func (c *Controller) getWorkItem(ctx context.Context, who identity.Caller, req *WorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.GetWorkItem(ctx, who.Actor, who.OrganizationID, req.WorkItemID)
}

func (c *Controller) updateWorkItem(ctx context.Context, who identity.Caller, req *UpdateWorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.UpdateWorkItem(ctx, who.Actor, who.OrganizationID, req.WorkItemID, workitem.UpdateWorkItemProps{
		Title: req.Body.Title, Description: req.Body.Description, Kind: req.Body.Kind, Priority: req.Body.Priority,
		Labels: req.Body.Labels, OwnerTeamID: req.Body.OwnerTeamID,
	})
}

func (c *Controller) changeWorkItemStatus(ctx context.Context, who identity.Caller, req *ChangeWorkItemStatusRequest) (*workitem.WorkItem, error) {
	return c.service.ChangeStatus(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.Body.Status, req.Body.BlockedReason)
}

func (c *Controller) assignWorkItem(ctx context.Context, who identity.Caller, req *AssignWorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.Assign(ctx, who.Actor, who.OrganizationID, req.WorkItemID, &req.Body.AssigneePrincipalID)
}

func (c *Controller) unassignWorkItem(ctx context.Context, who identity.Caller, req *WorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.Assign(ctx, who.Actor, who.OrganizationID, req.WorkItemID, nil)
}

func (c *Controller) archiveWorkItem(ctx context.Context, who identity.Caller, req *WorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.ArchiveWorkItem(ctx, who.Actor, who.OrganizationID, req.WorkItemID)
}

func (c *Controller) restoreWorkItem(ctx context.Context, who identity.Caller, req *WorkItemRequest) (*workitem.WorkItem, error) {
	return c.service.RestoreWorkItem(ctx, who.Actor, who.OrganizationID, req.WorkItemID)
}

func (c *Controller) addWorkItemCriterion(ctx context.Context, who identity.Caller, req *AddWorkItemCriterionRequest) (*workitem.WorkItem, error) {
	return c.service.AddCriterion(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.Body.Description)
}

func (c *Controller) updateWorkItemCriterion(ctx context.Context, who identity.Caller, req *UpdateWorkItemCriterionRequest) (*workitem.WorkItem, error) {
	return c.service.UpdateCriterion(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.CriterionID, req.Body.Description)
}

func (c *Controller) moveWorkItemCriterion(ctx context.Context, who identity.Caller, req *MoveWorkItemCriterionRequest) (*workitem.WorkItem, error) {
	return c.service.MoveCriterion(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.CriterionID, req.Body.Position)
}

func (c *Controller) removeWorkItemCriterion(ctx context.Context, who identity.Caller, req *WorkItemCriterionRequest) (*workitem.WorkItem, error) {
	return c.service.RemoveCriterion(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.CriterionID)
}

func (c *Controller) markWorkItemCriterionMet(ctx context.Context, who identity.Caller, req *MarkWorkItemCriterionMetRequest) (*workitem.WorkItem, error) {
	return c.service.MarkCriterionMet(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.CriterionID, req.Body.Kind, req.Body.Reference)
}

func (c *Controller) markWorkItemCriterionUnmet(ctx context.Context, who identity.Caller, req *WorkItemCriterionRequest) (*workitem.WorkItem, error) {
	return c.service.MarkCriterionUnmet(ctx, who.Actor, who.OrganizationID, req.WorkItemID, req.CriterionID)
}

func httpError(ctx context.Context, err error) error {
	var approval *authorization.ApprovalRequiredError
	switch {
	case errors.Is(err, workitem.ErrInvalid):
		return huma.Error422UnprocessableEntity("the request is invalid")
	case errors.Is(err, workitem.ErrInactiveTeam), errors.Is(err, workitem.ErrInvalidAssignee), errors.Is(err, workitem.ErrAgentAccess):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, workitem.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, workitem.ErrArchived):
		return huma.Error409Conflict("the Work Item or its Project is archived")
	case errors.Is(err, workitem.ErrConflict):
		return huma.Error409Conflict("work item conflict")
	case errors.As(err, &approval):
		return huma.Error403Forbidden("the change needs approval. Decision " + approval.DecisionID)
	case errors.Is(err, authorization.ErrDenied):
		return huma.Error403Forbidden("you are not allowed to do that")
	}
	return api.InternalError(ctx, err)
}
