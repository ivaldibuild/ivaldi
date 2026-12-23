package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

type EventRequest struct {
	SessionRequest
	Stream      bool  `query:"stream" doc:"Follow new events using server-sent events. Reconnect with Last-Event-ID."`
	After       int64 `query:"after" minimum:"0" doc:"Only events after this sequence"`
	LastEventID int64 `header:"Last-Event-ID" minimum:"0"`
	Limit       int   `query:"limit" minimum:"1" maximum:"100" default:"100" doc:"Page or stream batch size"`
}

func (c *Controller) registerEvents(h huma.API, path string) {
	op := operation("list-session-events", http.MethodGet, path, "Read or stream a Session's events in sequence order")
	schema := h.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[api.Response[[]o.SessionEvent]](), true, "")
	op.Responses = map[string]*huma.Response{
		"204": {Description: "Stream has reached the end of a terminal Session"},
		"200": {Description: "A page of events or a live event stream", Content: map[string]*huma.MediaType{
			"application/json":  {Schema: schema},
			"text/event-stream": {Schema: &huma.Schema{Type: huma.TypeString}},
		}}}
	huma.Register(h, op, c.events)
}

func (c *Controller) events(ctx context.Context, r *EventRequest) (*huma.StreamResponse, error) {
	who, ok := identity.CallerFrom(ctx)
	if !ok {
		return nil, huma.Error401Unauthorized("an access token is required")
	}
	after := max(r.After, r.LastEventID)
	rows, done, err := c.service.Events(ctx, who, r.ID, after, r.Limit)
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return &huma.StreamResponse{Body: func(h huma.Context) {
		h.SetHeader("Cache-Control", "no-store")
		if !r.Stream {
			h.SetHeader("Content-Type", "application/json")
			h.SetStatus(http.StatusOK)
			_ = json.NewEncoder(h.BodyWriter()).Encode(api.SuccessResponse(nil, rows))
			return
		}
		// EventSource stops reconnecting after a 204. A reconnect that has
		// already seen the last event of a terminal Session is complete.
		if done && len(rows) == 0 {
			h.SetStatus(http.StatusNoContent)
			return
		}
		h.SetHeader("Content-Type", "text/event-stream")
		h.SetHeader("X-Accel-Buffering", "no")
		h.SetStatus(http.StatusOK)
		w := h.BodyWriter()
		flush := func() {
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		// Bound each connection so reconnects recheck the bearer credential.
		// No transaction or database connection is held while waiting.
		ctx, cancel := context.WithTimeout(h.Context(), 25*time.Second)
		defer cancel()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			for _, event := range rows {
				data, err := json.Marshal(event)
				if err != nil {
					return
				}
				if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Kind, data); err != nil {
					return
				}
				after = event.Sequence
			}
			flush()
			if done {
				return
			}
			if len(rows) < r.Limit {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
			rows, done, err = c.service.Events(ctx, who, r.ID, after, r.Limit)
			if err != nil {
				return
			}
		}
	}}, nil
}
