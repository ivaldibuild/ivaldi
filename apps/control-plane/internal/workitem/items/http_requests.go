package items

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type CreateWorkItemRequest struct {
	ProjectID string `path:"project_id"`
	Body      struct {
		Title               string            `json:"title" minLength:"1" maxLength:"512"`
		Description         string            `json:"description,omitempty"`
		Kind                workitem.Kind     `json:"kind,omitempty" enum:"task,bug,feature,chore,incident"`
		Priority            workitem.Priority `json:"priority,omitempty" enum:"none,low,medium,high,urgent"`
		Labels              []string          `json:"labels,omitempty"`
		OwnerTeamID         string            `json:"owner_team_id,omitempty" minLength:"1" doc:"Defaults to the Project's owning Team"`
		AssigneePrincipalID *string           `json:"assignee_principal_id,omitempty" minLength:"1"`
		AcceptanceCriteria  []string          `json:"acceptance_criteria,omitempty" doc:"Criterion descriptions in order"`
	}
}

type WorkItemRequest struct {
	WorkItemID string `path:"work_item_id"`
}

type WorkItemByNumberRequest struct {
	ProjectID string `path:"project_id"`
	Number    int64  `path:"number" minimum:"1"`
}

type ListWorkItemsRequest struct {
	ProjectID           string          `path:"project_id"`
	OwnerTeamID         string          `query:"owner_team_id"`
	AssigneePrincipalID string          `query:"assignee_principal_id"`
	Status              workitem.Status `query:"status" enum:"open,ready,in_progress,in_review,blocked,done,cancelled"`
	IncludeArchived     bool            `query:"include_archived"`
	Limit               int             `query:"limit" minimum:"1" maximum:"100"`
	SortBy              string          `query:"sort_by" enum:"created_at,updated_at,title"`
	SortOrder           string          `query:"sort_order" enum:"asc,desc"`
	NextCursor          string          `query:"next_cursor"`
	PreviousCursor      string          `query:"previous_cursor"`
}

func (r *ListWorkItemsRequest) query(org string) workitem.ListWorkItemsQuery {
	page := pagination.Query{Limit: r.Limit, SortBy: r.SortBy, SortOrder: r.SortOrder}
	if r.NextCursor != "" {
		page.NextCursor = &r.NextCursor
	}
	if r.PreviousCursor != "" {
		page.PreviousCursor = &r.PreviousCursor
	}
	return workitem.ListWorkItemsQuery{
		OrganizationID: org, ProjectID: r.ProjectID, OwnerTeamID: r.OwnerTeamID,
		AssigneePrincipalID: r.AssigneePrincipalID, Status: r.Status, IncludeArchived: r.IncludeArchived, Page: page,
	}
}

type UpdateWorkItemRequest struct {
	WorkItemRequest
	Body struct {
		Title       *string            `json:"title,omitempty" minLength:"1" maxLength:"512"`
		Description *string            `json:"description,omitempty"`
		Kind        *workitem.Kind     `json:"kind,omitempty" enum:"task,bug,feature,chore,incident"`
		Priority    *workitem.Priority `json:"priority,omitempty" enum:"none,low,medium,high,urgent"`
		Labels      []string           `json:"labels,omitempty" doc:"Replace the labels. An empty list clears them."`
		OwnerTeamID *string            `json:"owner_team_id,omitempty" minLength:"1"`
	}
}

type ChangeWorkItemStatusRequest struct {
	WorkItemRequest
	Body struct {
		Status        workitem.Status `json:"status" enum:"open,ready,in_progress,in_review,blocked,done,cancelled"`
		BlockedReason string          `json:"blocked_reason,omitempty" doc:"Required only when blocked"`
	}
}

type AssignWorkItemRequest struct {
	WorkItemRequest
	Body struct {
		AssigneePrincipalID string `json:"assignee_principal_id" minLength:"1"`
	}
}

type WorkItemCriterionRequest struct {
	WorkItemRequest
	CriterionID string `path:"criterion_id"`
}

type WorkItemCriterionBody struct {
	Description string `json:"description" minLength:"1"`
}

type AddWorkItemCriterionRequest struct {
	WorkItemRequest
	Body WorkItemCriterionBody
}

type UpdateWorkItemCriterionRequest struct {
	WorkItemCriterionRequest
	Body WorkItemCriterionBody
}

type MoveWorkItemCriterionRequest struct {
	WorkItemCriterionRequest
	Body struct {
		Position int `json:"position" minimum:"0" doc:"Zero-based position"`
	}
}

type MarkWorkItemCriterionMetRequest struct {
	WorkItemCriterionRequest
	Body struct {
		Kind      workitem.EvidenceKind `json:"kind" enum:"check,commit,pull_request,note"`
		Reference string                `json:"reference" minLength:"1"`
	}
}
