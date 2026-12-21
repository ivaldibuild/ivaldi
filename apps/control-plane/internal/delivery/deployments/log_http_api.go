package deployments

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
)

// LogController serves a Deployment's log: the runtime agent appends to it
// while it applies, and people read it.
type LogController struct {
	service delivery.DeploymentLogService
}

var _ api.Routes = (*LogController)(nil)

func NewLogController(service delivery.DeploymentLogService) *LogController {
	return &LogController{service: service}
}

func (c *LogController) RegisterRoutes(h huma.API) {
	register(h, "append-deployment-log", http.MethodPost, "/deployments/{deployment_id}/log",
		"Append lines to a Deployment's log as its Target's runtime agent", http.StatusNoContent, c.AppendDeploymentLog,
		api.AsTelemetry)
	register(h, "get-deployment-log", http.MethodGet, "/deployments/{deployment_id}/log",
		"Read the log the runtime agent kept while applying a Deployment", 0, c.DeploymentLog)
}

type AppendDeploymentLogRequest struct {
	DeploymentID string `path:"deployment_id" doc:"The Deployment"`
	Body         struct {
		Attempt string                    `json:"attempt" required:"true" minLength:"1" maxLength:"64" doc:"Names one run of the apply by one runtime agent process; its lines are numbered from zero"`
		Lines   []AppendDeploymentLogLine `json:"lines" required:"true" maxItems:"500" doc:"The lines, in order"`
	}
}

type AppendDeploymentLogLine struct {
	Sequence   int             `json:"sequence" minimum:"0" doc:"The line's number in its attempt; a line sent again is stored once"`
	Level      string          `json:"level" enum:"debug,info,warn,error" doc:"How severe the line is"`
	Message    string          `json:"message" maxLength:"8192" doc:"What was logged, with secret values masked"`
	Attributes json.RawMessage `json:"attributes,omitempty" required:"false" doc:"The line's structured fields, as a JSON object"`
	LoggedAt   time.Time       `json:"logged_at" doc:"When it was logged, by the runtime agent's clock"`
}

type AppendDeploymentLogResponse struct{}

type DeploymentLogRequest struct {
	DeploymentID string `path:"deployment_id" doc:"The Deployment"`
	After        int64  `query:"after" minimum:"0" doc:"Only lines after this position: the next of a previous read. Zero reads from the start"`
	Limit        int    `query:"limit" minimum:"1" maximum:"1000" doc:"Most lines to return; 500 by default"`
}

type DeploymentLogResponse struct {
	Body api.Response[delivery.DeploymentLog]
}

func (c *LogController) AppendDeploymentLog(ctx context.Context, req *AppendDeploymentLogRequest) (*AppendDeploymentLogResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	in := delivery.AppendDeploymentLogInput{
		OrganizationID: who.OrganizationID, DeploymentID: req.DeploymentID, Attempt: req.Body.Attempt,
		Lines: make([]delivery.DeploymentLogEntry, len(req.Body.Lines)),
	}
	for i, l := range req.Body.Lines {
		in.Lines[i] = delivery.DeploymentLogEntry{
			Sequence: l.Sequence, Level: delivery.DeploymentLogLevel(l.Level), Message: l.Message,
			Attributes: l.Attributes, LoggedAt: l.LoggedAt,
		}
	}
	if err := c.service.AppendDeploymentLog(ctx, who.Actor, in); err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return &AppendDeploymentLogResponse{}, nil
}

func (c *LogController) DeploymentLog(ctx context.Context, req *DeploymentLogRequest) (*DeploymentLogResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	out, err := c.service.DeploymentLog(ctx, who.Actor, delivery.DeploymentLogQuery{
		OrganizationID: who.OrganizationID, DeploymentID: req.DeploymentID, After: req.After, Limit: req.Limit,
	})
	if err != nil {
		return nil, translateToHttpError(ctx, err)
	}
	return &DeploymentLogResponse{Body: api.SuccessResponse(nil, *out)}, nil
}
