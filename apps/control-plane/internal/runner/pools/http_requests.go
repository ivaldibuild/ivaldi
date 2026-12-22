package pools

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// PageParams are a list operation's paging parameters.
type PageParams struct {
	Limit          int    `query:"limit" minimum:"1" maximum:"100" doc:"Most items to return"`
	SortBy         string `query:"sort_by" enum:"display_name,created_at,updated_at" doc:"Field to sort by"`
	SortOrder      string `query:"sort_order" enum:"asc,desc" doc:"Sort direction"`
	NextCursor     string `query:"next_cursor" doc:"Cursor from a previous page's next_cursor"`
	PreviousCursor string `query:"previous_cursor" doc:"Cursor from a previous page's previous_cursor"`
}

func (p PageParams) query() pagination.Query {
	q := pagination.Query{Limit: p.Limit, SortBy: p.SortBy, SortOrder: p.SortOrder}
	if p.NextCursor != "" {
		q.NextCursor = &p.NextCursor
	}
	if p.PreviousCursor != "" {
		q.PreviousCursor = &p.PreviousCursor
	}
	return q
}

type CreateWorkerPoolRequest struct {
	Body struct {
		DisplayName     string  `json:"display_name" required:"true" minLength:"1" maxLength:"255" doc:"The display name for the Worker Pool"`
		Slug            *string `json:"slug,omitempty" required:"false" doc:"Stable URL slug derived from the display name when omitted"`
		SandboxProvider string  `json:"sandbox_provider" minLength:"1" maxLength:"63" pattern:"^[a-z0-9]+([.-][a-z0-9]+)*$" doc:"Sandbox provider name, such as boat or exe.dev"`
	}
}

func (r *CreateWorkerPoolRequest) input(organizationID string) runner.CreateWorkerPoolInput {
	in := runner.CreateWorkerPoolInput{
		OrganizationID:  organizationID,
		DisplayName:     r.Body.DisplayName,
		SandboxProvider: r.Body.SandboxProvider,
	}
	if r.Body.Slug != nil {
		in.Slug = *r.Body.Slug
	}
	return in
}

type ListWorkerPoolsRequest struct {
	IncludeArchived bool `query:"include_archived" doc:"Include archived Worker Pools"`
	PageParams
}

type WorkerPoolRequest struct {
	WorkerPoolID string `path:"worker_pool_id" doc:"The Worker Pool's ID"`
}

type UpdateWorkerPoolRequest struct {
	WorkerPoolID string `path:"worker_pool_id" doc:"The Worker Pool's ID"`
	Body         struct {
		DisplayName string `json:"display_name" minLength:"1" maxLength:"255" doc:"New display name. The slug and sandbox provider do not change"`
	}
}
