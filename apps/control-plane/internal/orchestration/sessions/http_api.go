package sessions

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type Controller struct{ service *Service }

func NewController(s *Service) *Controller { return &Controller{s} }

type SessionRequest struct {
	ID string `path:"session_id"`
}
type ProfileRequest struct {
	ID string `path:"profile_id"`
}
type Page struct {
	Limit          int    `query:"limit" minimum:"1" maximum:"100"`
	NextCursor     string `query:"next_cursor"`
	PreviousCursor string `query:"previous_cursor"`
}

func (p Page) query() pagination.Query {
	q := pagination.Query{Limit: p.Limit, SortOrder: pagination.SortDescending}
	if p.NextCursor != "" {
		q.NextCursor = &p.NextCursor
	}
	if p.PreviousCursor != "" {
		q.PreviousCursor = &p.PreviousCursor
	}
	return q
}

type StartRequest struct {
	Item string `path:"work_item_id"`
	Body o.StartSessionInput
}
type ProjectRequest struct {
	Project string `path:"project_id"`
}
type ByProject struct {
	Page
	Project string `path:"project_id"`
}
type ByItem struct {
	Page
	Item string `path:"work_item_id"`
}
type SteerRequest struct {
	SessionRequest
	Body struct {
		Message string `json:"message" minLength:"1" maxLength:"65536"`
	}
}
type ApprovePlanRequest struct {
	SessionRequest
	Body struct {
		QuestionID string `json:"question_id" minLength:"1" doc:"The ID of the Session's question that holds the plan, so that only the plan you read is approved"`
	}
}
type CreateProfileRequest struct {
	Project string `path:"project_id"`
	Body    o.ProfileInput
}
type PatchProfileRequest struct {
	ProfileRequest
	Body o.ProfilePatch
}
type ListProfilesRequest struct {
	ByProject
	IncludeArchived bool `query:"include_archived"`
}

func operation(id, method, path, summary string) huma.Operation {
	return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"sessions"}, Security: []map[string][]string{{api.BearerAuth: {}}}}
}

type response[T any] struct{ Body api.Response[T] }

func register[I, T any](h huma.API, op huma.Operation, handler func(context.Context, identity.Caller, *I) (*T, error)) {
	huma.Register(h, op, func(ctx context.Context, in *I) (*response[T], error) {
		who, ok := identity.CallerFrom(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("an access token is required")
		}
		value, err := handler(ctx, who, in)
		if err != nil {
			return nil, httpError(ctx, err)
		}
		return &response[T]{Body: api.SuccessResponse(nil, *value)}, nil
	})
}

func (c *Controller) RegisterRoutes(h huma.API) {
	c.workerRoutes(h)
	c.toolRoutes(h)
	const (
		item     = "/work-items/{work_item_id}/sessions"
		project  = "/projects/{project_id}/sessions"
		session  = "/sessions/{session_id}"
		setup    = "/projects/{project_id}/session-setup"
		profiles = "/projects/{project_id}/sandbox-profiles"
		profile  = "/sandbox-profiles/{profile_id}"
	)
	s := c.service
	start := operation("start-session", http.MethodPost, item, "Queue a Session on a Work Item")
	start.DefaultStatus = http.StatusCreated
	register(h, start, func(ctx context.Context, who identity.Caller, r *StartRequest) (*o.Session, error) {
		return s.Start(ctx, who, r.Item, r.Body)
	})
	register(h, operation("list-work-item-sessions", http.MethodGet, item, "List a Work Item's Sessions"), func(ctx context.Context, who identity.Caller, r *ByItem) (*pagination.Result[o.Session], error) {
		return s.List(ctx, who, "", r.Item, r.query())
	})
	register(h, operation("list-project-sessions", http.MethodGet, project, "List a Project's Sessions"), func(ctx context.Context, who identity.Caller, r *ByProject) (*pagination.Result[o.Session], error) {
		return s.List(ctx, who, r.Project, "", r.query())
	})
	register(h, operation("get-session", http.MethodGet, session, "Get a Session"), func(ctx context.Context, who identity.Caller, r *SessionRequest) (*o.Session, error) {
		return s.Get(ctx, who, r.ID)
	})
	register(h, operation("get-session-worker-pool", http.MethodGet, session+"/worker-pool", "Describe the Worker Pool that runs a Session"), func(ctx context.Context, who identity.Caller, r *SessionRequest) (*runner.PoolSummary, error) {
		return s.SessionPool(ctx, who, r.ID)
	})
	register(h, operation("get-session-setup", http.MethodGet, setup, "Say what a new Session in a Project would get"), func(ctx context.Context, who identity.Caller, r *ProjectRequest) (*Setup, error) {
		return s.Setup(ctx, who, r.Project)
	})
	register(h, operation("cancel-session", http.MethodPost, session+"/stop", "Cancel a Session"), func(ctx context.Context, who identity.Caller, r *SessionRequest) (*o.Session, error) {
		return s.Cancel(ctx, who, r.ID)
	})
	register(h, operation("steer-session", http.MethodPost, session+"/messages", "Send instructions to a Session"), func(ctx context.Context, who identity.Caller, r *SteerRequest) (*o.Session, error) {
		return s.Steer(ctx, who, r.ID, r.Body.Message)
	})
	register(h, operation("approve-session-plan", http.MethodPost, session+"/plan/approve", "Let a Session carry out its plan"), func(ctx context.Context, who identity.Caller, r *ApprovePlanRequest) (*o.Session, error) {
		return s.ApprovePlan(ctx, who, r.ID, r.Body.QuestionID)
	})
	c.registerEvents(h, session+"/events")

	create := operation("create-sandbox-profile", http.MethodPost, profiles, "Create a Sandbox Profile")
	create.DefaultStatus = http.StatusCreated
	register(h, create, func(ctx context.Context, who identity.Caller, r *CreateProfileRequest) (*o.SandboxProfile, error) {
		return s.CreateProfile(ctx, who, r.Project, r.Body)
	})
	register(h, operation("list-sandbox-profiles", http.MethodGet, profiles, "List Sandbox Profiles"), func(ctx context.Context, who identity.Caller, r *ListProfilesRequest) (*pagination.Result[o.SandboxProfile], error) {
		return s.ListProfiles(ctx, who, r.Project, r.IncludeArchived, r.query())
	})
	register(h, operation("get-sandbox-profile", http.MethodGet, profile, "Get a Sandbox Profile"), func(ctx context.Context, who identity.Caller, r *ProfileRequest) (*o.SandboxProfile, error) {
		return s.GetProfile(ctx, who, r.ID)
	})
	register(h, operation("update-sandbox-profile", http.MethodPatch, profile, "Update a Sandbox Profile"), func(ctx context.Context, who identity.Caller, r *PatchProfileRequest) (*o.SandboxProfile, error) {
		return s.UpdateProfile(ctx, who, r.ID, r.Body)
	})
	register(h, operation("archive-sandbox-profile", http.MethodPost, profile+"/archive", "Archive a Sandbox Profile"), func(ctx context.Context, who identity.Caller, r *ProfileRequest) (*o.SandboxProfile, error) {
		return s.ArchiveProfile(ctx, who, r.ID, true)
	})
	register(h, operation("restore-sandbox-profile", http.MethodPost, profile+"/restore", "Restore a Sandbox Profile"), func(ctx context.Context, who identity.Caller, r *ProfileRequest) (*o.SandboxProfile, error) {
		return s.ArchiveProfile(ctx, who, r.ID, false)
	})
}

func httpError(ctx context.Context, err error) error {
	var invalid *o.ErrInvalidInput
	var approval *authorization.ApprovalRequiredError
	var permission *vcs.PermissionError
	switch {
	case errors.As(err, &invalid):
		return huma.Error422UnprocessableEntity(invalid.Message)
	case errors.Is(err, o.ErrInvalid), errors.Is(err, pagination.ErrInvalidQuery), errors.Is(err, iam.ErrInvalid):
		return huma.Error422UnprocessableEntity("invalid request")
	case errors.Is(err, ErrToolNotAllowed):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, o.ErrQuestionOpen), errors.Is(err, ErrCannotWait),
		errors.Is(err, o.ErrPlanChanged), errors.Is(err, ErrCannotPlan), errors.Is(err, ErrPlanNotApproved):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, workitem.ErrInvalid), errors.Is(err, provenance.ErrInvalid):
		return huma.Error422UnprocessableEntity("invalid request")
	case errors.Is(err, workitem.ErrCriterionMet):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, provenance.ErrAlreadyExists):
		return huma.Error409Conflict("another Change has just recorded these commits; try again")
	case errors.As(err, &permission):
		return &huma.ErrorModel{
			Type:   w.ProblemRepositoryPermission,
			Title:  http.StatusText(http.StatusConflict),
			Status: http.StatusConflict,
			Detail: permission.Error(),
		}
	case errors.Is(err, vcs.ErrNotFound):
		return huma.Error409Conflict("the version-control provider has no such repository, or Ivaldi's App cannot reach it")
	case errors.Is(err, vcs.ErrUnauthorized):
		return huma.Error409Conflict("the version-control provider refused; the Ivaldi App may lack write access to pull requests")
	case errors.Is(err, vcs.ErrRangeTooLarge), errors.Is(err, vcs.ErrUnsupportedProvider):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, vcs.ErrUnavailable):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, workitem.ErrAgentAccess):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, authorization.ErrDenied), errors.As(err, &approval):
		return huma.Error403Forbidden("you are not allowed to do that")
	case errors.Is(err, o.ErrNotFound), errors.Is(err, workspace.ErrNotFound), errors.Is(err, runner.ErrNotFound), errors.Is(err, iam.ErrNotFound), errors.Is(err, workitem.ErrNotFound), errors.Is(err, versioncontrol.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, o.ErrNoWorker):
		return huma.Error409Conflict("no worker in this Worker Pool can take a Session now; try again shortly")
	case errors.Is(err, versioncontrol.ErrLookupInDataPlane):
		return huma.Error409Conflict("the control plane cannot issue Git credentials for a data-plane Connection")
	case errors.Is(err, versioncontrol.ErrInactiveConnection), errors.Is(err, runner.ErrUnsupportedContract), errors.Is(err, o.ErrConflict), errors.Is(err, iam.ErrStatus), errors.Is(err, workitem.ErrArchived):
		return huma.Error409Conflict("the current state prevents this operation")
	}
	return api.InternalError(ctx, err)
}
