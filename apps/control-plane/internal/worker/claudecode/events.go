package claudecode

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
)

type tokens struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
	Read   int64 `json:"cache_read_input_tokens"`
	Write  int64 `json:"cache_creation_input_tokens"`
}

type block struct {
	Type, ID, Name, Text string
	Input                map[string]any
	ToolID               string `json:"tool_use_id"`
	Failed               bool   `json:"is_error"`
	Content              json.RawMessage
}
type envelope struct {
	APIStatus             int `json:"api_error_status"`
	Type, Subtype, Result string
	IsError               bool `json:"is_error"`
	Errors                []string
	Cost                  *float64 `json:"total_cost_usd"`
	Message               struct{ Content json.RawMessage }
	RequestID             string `json:"request_id"`
	Request               struct {
		Subtype string
		Name    string `json:"tool_name"`
		Input   map[string]any
	}
	CallID string `json:"api_message_id"`
	Event  json.RawMessage
}
type streamEvent struct {
	Type    string
	Message struct {
		ID    string
		Usage tokens
	}
	Usage tokens
	Delta struct {
		Reason string `json:"stop_reason"`
	}
}

func (r *running) emit(ctx context.Context, e worker.Event) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r.events <- e:
		return nil
	}
}

func (r *running) handle(ctx context.Context, m envelope) error {
	switch m.Type {
	case "control_request":
		// Only Ivaldi's own MCP server is configured. Approval belongs to the
		// worker, never to a prompt or a tool call in the model conversation.
		if m.Request.Subtype != "can_use_tool" {
			return fmt.Errorf("unexpected Claude control request %q", m.Request.Subtype)
		}
		response := map[string]any{"behavior": "deny", "message": "This action is unavailable while planning."}
		name := m.Request.Name
		if !r.stopping.Load() && (r.changes.Load() || name == "Read" || name == "Grep" || name == "Glob" || strings.HasPrefix(name, "mcp__ivaldi__")) {
			response = map[string]any{"behavior": "allow", "updatedInput": m.Request.Input}
		}
		return r.send(ctx, map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": m.RequestID, "response": response}})
	case "stream_event":
		// Claude emits a separate assistant message for each content block. The
		// final streaming delta is the one record per call with its stop reason.
		var e streamEvent
		if err := json.Unmarshal(m.Event, &e); err != nil {
			return err
		}
		switch e.Type {
		case "message_start":
			if r.final != nil {
				r.final.Usage.Continues = true
				if err := r.finishUsage(ctx, nil); err != nil {
					return err
				}
			}
			r.input = e.Message.Usage
			r.callID = e.Message.ID
		case "message_delta":
			id := m.CallID
			if id == "" {
				id = r.callID
			}
			if id == "" || e.Delta.Reason == "" || r.calls[id] {
				return nil
			}
			r.calls[id] = true
			t := r.input
			if u := e.Usage; u.Input != 0 {
				t.Input = u.Input
			}
			t.Output = e.Usage.Output
			event := worker.Event{Kind: "usage", Body: map[string]any{
				"model": r.model, "input_tokens": t.Input, "output_tokens": t.Output,
				"cache_read_tokens": t.Read, "cache_write_tokens": t.Write,
			}, Usage: &worker.Usage{Turn: true, Continues: e.Delta.Reason == "tool_use" || e.Delta.Reason == "pause_turn"}}
			if event.Usage.Continues {
				return r.emit(ctx, event)
			}
			r.final = &event
		}
	case "assistant", "user":
		var parts []block
		if len(m.Message.Content) == 0 || m.Message.Content[0] != '[' {
			return nil
		}
		if err := json.Unmarshal(m.Message.Content, &parts); err != nil {
			return err
		}
		for _, p := range parts {
			var e worker.Event
			switch p.Type {
			case "text":
				if m.Type != "assistant" || strings.TrimSpace(p.Text) == "" {
					continue
				}
				e = worker.Event{Kind: "message", Body: map[string]any{"role": "assistant", "text": p.Text}}
			case "tool_use":
				name := strings.ToLower(strings.Replace(p.Name, "mcp__ivaldi__", "ivaldi_", 1))
				r.tools[p.ID] = name
				if file, ok := p.Input["file_path"]; ok {
					p.Input["filePath"] = file
					delete(p.Input, "file_path")
				}
				e = worker.Event{Kind: "tool_call", Body: map[string]any{"id": p.ID, "tool": name, "input": p.Input}}
			case "tool_result":
				name := r.tools[p.ToolID]
				delete(r.tools, p.ToolID)
				e = worker.Event{Kind: "tool_result", Body: map[string]any{"id": p.ToolID, "tool": name, "output": output(p.Content), "failed": p.Failed}}
			default:
				continue
			}
			if err := r.emit(ctx, e); err != nil {
				return err
			}
		}
	}
	return nil
}

// A result carries a cumulative dollar estimate. Attach only the increase
// to the last call. Sending another call would trip an exact turn limit.
func (r *running) finishUsage(ctx context.Context, total *float64) error {
	event := r.final
	r.final = nil
	if total != nil && *total > r.totals {
		delta := *total - r.totals
		r.totals = *total
		if event == nil {
			// A cancelled call can have a cost but no final token counts.
			event = &worker.Event{Kind: "usage", Body: map[string]any{"model": r.model}}
		} else {
			event.Usage.CostUSD = delta
		}
		event.Body["cost_usd"] = delta
	}
	if event != nil {
		return r.emit(ctx, *event)
	}
	return nil
}

func output(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var lines []string
	for _, b := range blocks {
		if b.Type == "text" {
			lines = append(lines, b.Text)
		}
	}
	return strings.Join(lines, "\n")
}
