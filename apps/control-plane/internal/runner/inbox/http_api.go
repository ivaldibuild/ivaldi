package inbox

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type Controller struct{ service *Service }

func NewController(s *Service) *Controller { return &Controller{s} }

func (c *Controller) RegisterRoutes(h huma.API) {
	operation := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path, Summary: summary,
			Tags: []string{"runner"}, Security: []map[string][]string{{api.BearerAuth: {}}},
			Metadata: map[string]any{api.Telemetry: true},
		}
	}
	huma.Register(h, operation("runner-heartbeat", http.MethodPost, "/runner/heartbeat", "Advertise a worker's supported message versions and get its polling intervals"), c.Heartbeat)
	huma.Register(h, operation("runner-models", http.MethodPost, "/runner/models", "Replace the list of models that a worker's keys can use"), c.Models)
	huma.Register(h, operation("runner-inbox", http.MethodGet, "/runner/inbox", "Acknowledge handled messages and wait for up to 100 messages for this worker"), c.Poll)
}

type HeartbeatRequest struct{ Body runner.Heartbeat }

type HeartbeatResponse struct {
	Body api.Response[workerapi.RunnerIntervals]
}

func (c *Controller) Heartbeat(ctx context.Context, req *HeartbeatRequest) (*HeartbeatResponse, error) {
	caller, ok := identity.CallerFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("a credential is required")
	}
	h := req.Body
	if strings.TrimSpace(h.WorkerVersion) == "" || h.Contracts == nil {
		return nil, huma.Error422UnprocessableEntity("worker_version and contracts are required")
	}
	for name, versions := range h.Contracts {
		if strings.TrimSpace(name) == "" || len(versions) == 0 {
			return nil, huma.Error422UnprocessableEntity("each message type needs a name and supported versions")
		}
		for _, v := range versions {
			if v <= 0 {
				return nil, huma.Error422UnprocessableEntity("contract versions must be positive")
			}
		}
	}
	revision, err := c.service.Heartbeat(ctx, caller, h)
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return &HeartbeatResponse{Body: api.SuccessResponse(nil, workerapi.RunnerIntervals{
		HeartbeatIntervalSeconds: max(1, int(c.service.interval/time.Second)),
		InboxWaitSeconds:         int(maxWait / time.Second),
		PoolKeysRevision:         revision,
	})}, nil
}

type ModelsRequest struct{ Body workerapi.ModelsReport }

func (c *Controller) Models(ctx context.Context, req *ModelsRequest) (*struct{}, error) {
	caller, ok := identity.CallerFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("a credential is required")
	}
	if err := c.service.Models(ctx, caller, req.Body); err != nil {
		return nil, httpError(ctx, err)
	}
	return nil, nil
}

type PollRequest struct {
	After int64  `query:"after" minimum:"0" default:"0" doc:"Last sequence handled. Acknowledges supported messages through this sequence."`
	Wait  string `query:"wait" default:"25s" doc:"Maximum wait, clamped to 25s. Use 0s for an immediate read."`
}

type PollResponse struct {
	CacheControl string `header:"Cache-Control"`
	Body         api.Response[[]runner.Message]
}

func (c *Controller) Poll(ctx context.Context, req *PollRequest) (*PollResponse, error) {
	caller, ok := identity.CallerFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("a credential is required")
	}
	wait, err := time.ParseDuration(req.Wait)
	if err != nil || wait < 0 {
		return nil, huma.Error422UnprocessableEntity("wait must be a non-negative duration")
	}
	messages, err := c.service.Poll(ctx, caller, req.After, min(wait, maxWait))
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return &PollResponse{CacheControl: "no-store", Body: api.SuccessResponse(nil, messages)}, nil
}

func httpError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, runner.ErrNotWorker):
		return huma.Error403Forbidden(runner.ErrNotWorker.Error())
	case errors.Is(err, runner.ErrInvalidCursor):
		return huma.Error422UnprocessableEntity(runner.ErrInvalidCursor.Error())
	default:
		return api.InternalError(ctx, err)
	}
}
