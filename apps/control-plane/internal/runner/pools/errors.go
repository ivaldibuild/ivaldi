package pools

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// translateToHttpError turns a service error into the HTTP error the API returns.
// Anything unexpected is logged and becomes a 500 with no detail, since its
// message may describe internals such as SQL.
func translateToHttpError(ctx context.Context, err error) error {
	var approval *authorization.ApprovalRequiredError

	switch {
	case errors.Is(err, runner.ErrInvalid), errors.Is(err, pagination.ErrInvalidQuery):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, runner.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, runner.ErrSlugTaken):
		return huma.Error409Conflict("the slug is already in use")
	case errors.Is(err, runner.ErrArchived):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &approval):
		return huma.Error403Forbidden("the change needs approval; decision " + approval.DecisionID)
	case errors.Is(err, authorization.ErrDenied):
		return huma.Error403Forbidden("you are not allowed to do that")
	}

	return api.InternalError(ctx, err)
}
