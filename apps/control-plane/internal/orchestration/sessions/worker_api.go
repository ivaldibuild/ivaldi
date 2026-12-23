package sessions

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type uploadRequest struct {
	SessionRequest
	Body w.EventBatch
}
type finishRequest struct {
	SessionRequest
	Body w.FinishSession
}
type credentialResponse struct {
	CacheControl string `header:"Cache-Control"`
	Body         api.Response[w.SessionCredentials]
}

func (c *Controller) workerRoutes(h huma.API) {
	const base = "/worker/sessions"
	const session = base + "/{session_id}"
	s := c.service
	register(h, operation("claim-session", http.MethodPost, base+"/claim", "Claim the oldest queued Session in the worker pool"), func(ctx context.Context, who identity.Caller, _ *struct{}) (*w.ClaimResult, error) {
		return s.Claim(ctx, who)
	})
	register(h, operation("worker-session-status", http.MethodPost, base+"/status", "Check Session statuses in the worker pool"), func(ctx context.Context, who identity.Caller, r *struct{ Body w.StatusQuery }) (*w.StatusResult, error) {
		return s.Statuses(ctx, who, r.Body.IDs)
	})
	upload := operation("upload-session-events", http.MethodPost, session+"/events", "Report an ordered batch of worker events and renew the lease")
	upload.MaxBodyBytes = 5 << 20
	api.AsTelemetry(&upload)
	register(h, upload, func(ctx context.Context, who identity.Caller, r *uploadRequest) (*w.WorkerStatus, error) {
		return s.Upload(ctx, who, r.ID, r.Body)
	})
	register(h, operation("finish-session", http.MethodPost, session+"/finish", "Finish a leased Session"), func(ctx context.Context, who identity.Caller, r *finishRequest) (*w.WorkerStatus, error) {
		return s.Finish(ctx, who, r.ID, r.Body)
	})
	credentials := operation("issue-session-credentials", http.MethodPost, session+"/credentials", "Issue or refresh credentials for a leased Session")
	api.AsTelemetry(&credentials)
	huma.Register(h, credentials, func(ctx context.Context, r *SessionRequest) (*credentialResponse, error) {
		who, ok := identity.CallerFrom(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("an access token is required")
		}
		result, err := s.Credentials(ctx, who, r.ID)
		if err != nil {
			return nil, httpError(ctx, err)
		}
		return &credentialResponse{CacheControl: "no-store", Body: api.SuccessResponse(nil, *result)}, nil
	})
}
