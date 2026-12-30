//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingFile holds what a real model answered in a run of the Sessions
// test, one entry per call to it. IVALDI_E2E_RECORD replaces it.
const recordingFile = "testdata/session.json"

// criterionPlaceholder stands in the recording for the acceptance criterion's
// ID, which every run has its own of.
const criterionPlaceholder = "{{criterion_id}}"

// modelTurn is what the model answered to one call.
type modelTurn struct {
	Text      string     `json:"text,omitempty"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
}

type toolCall struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// replayModel serves the recording using the harness's model protocol.
// How many answers a request already holds says which comes next, so a request
// that OpenCode repeats gets the same one.
func replayModel(t *testing.T, key, criterion string, claude bool) *httptest.Server {
	t.Helper()
	raw, err := os.ReadFile(recordingFile)
	require.NoError(t, err)
	var turns []modelTurn
	require.NoError(t, json.Unmarshal([]byte(strings.ReplaceAll(string(raw), criterionPlaceholder, criterion)), &turns))

	mux := http.NewServeMux()
	route, header, secret := "POST /v1/chat/completions", "Authorization", "Bearer "+key
	if claude {
		route, header, secret = "POST /v1/messages", "X-Api-Key", key
	}
	mux.HandleFunc(route, func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get(header) != secret {
			http.Error(rw, "{}", http.StatusUnauthorized)
			return
		}
		var request struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
			http.Error(rw, "{}", http.StatusBadRequest)
			return
		}
		answered := 0
		for _, message := range request.Messages {
			if message.Role == "assistant" {
				answered++
			}
		}
		if !assert.Less(t, answered, len(turns), "the harness asked the model for more than the recording holds") {
			http.Error(rw, "{}", http.StatusBadRequest)
			return
		}
		if claude {
			turns[answered].anthropic(rw, answered)
			return
		}
		turns[answered].stream(rw, answered)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// anthropic replays the same work using Claude Code's tool names and SSE.
func (m modelTurn) anthropic(rw http.ResponseWriter, turn int) {
	rw.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, body obj) {
		body["type"] = kind
		raw, _ := json.Marshal(body)
		fmt.Fprintf(rw, "event: %s\ndata: %s\n\n", kind, raw)
	}
	send("message_start", obj{"message": obj{"id": fmt.Sprintf("msg_%d", turn), "type": "message", "role": "assistant", "content": []obj{}, "model": "claude-sonnet-4-6", "usage": obj{"input_tokens": 100, "output_tokens": 1}}})
	stop := "end_turn"
	for i, call := range m.ToolCalls {
		stop = "tool_use"
		tool := call.Tool
		switch tool {
		case "write":
			// The bare CLI offers Bash for creating files. Replay the path
			// and content verbatim, including the final newline.
			var file struct{ Content, Path string }
			if err := json.Unmarshal(call.Input, &file); err != nil {
				panic(err)
			}
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
			tool = "Bash"
			call.Input, _ = json.Marshal(obj{"command": "printf %s " + quote(file.Content) + " > " + quote(file.Path)})
		case "shell":
			tool = "Bash"
		default:
			tool = "mcp__ivaldi__" + strings.TrimPrefix(tool, "ivaldi_")
		}
		send("content_block_start", obj{"index": i, "content_block": obj{"type": "tool_use", "id": fmt.Sprintf("toolu_%d_%d", turn, i), "name": tool, "input": obj{}}})
		send("content_block_delta", obj{"index": i, "delta": obj{"type": "input_json_delta", "partial_json": string(call.Input)}})
		send("content_block_stop", obj{"index": i})
	}
	if m.Text != "" {
		i := len(m.ToolCalls)
		send("content_block_start", obj{"index": i, "content_block": obj{"type": "text", "text": ""}})
		send("content_block_delta", obj{"index": i, "delta": obj{"type": "text_delta", "text": m.Text}})
		send("content_block_stop", obj{"index": i})
	}
	send("message_delta", obj{"delta": obj{"stop_reason": stop, "stop_sequence": nil}, "usage": obj{"output_tokens": 10}})
	send("message_stop", obj{})
}

// stream sends the turn as server-sent events.
func (m modelTurn) stream(rw http.ResponseWriter, turn int) {
	calls := []obj{}
	for i, call := range m.ToolCalls {
		calls = append(calls, obj{
			"index": i, "id": fmt.Sprintf("call_%d_%d", turn, i), "type": "function",
			"function": obj{"name": call.Tool, "arguments": string(call.Input)},
		})
	}
	delta, finish := obj{"role": "assistant", "content": m.Text}, "stop"
	if len(calls) > 0 {
		delta["tool_calls"], finish = calls, "tool_calls"
	}
	rw.Header().Set("Content-Type", "text/event-stream")
	for _, choice := range []obj{
		{"index": 0, "delta": delta, "finish_reason": nil},
		{"index": 0, "delta": obj{}, "finish_reason": finish},
	} {
		chunk, _ := json.Marshal(obj{
			"id": fmt.Sprintf("turn_%d", turn), "object": "chat.completion.chunk", "created": 1, "model": "recorded",
			"choices": []obj{choice},
			"usage":   obj{"prompt_tokens": 1000, "completion_tokens": 100, "total_tokens": 1100},
		})
		fmt.Fprintf(rw, "data: %s\n\n", chunk)
	}
	fmt.Fprint(rw, "data: [DONE]\n\n")
}

// record writes the model's answers in a Session's events to recordingFile.
// A usage event ends each call to the model.
func record(t *testing.T, events []sessionEvent, session, criterion string) {
	t.Helper()
	var turns []modelTurn
	var turn modelTurn
	for _, event := range events {
		switch event.Kind {
		case "message":
			turn.Text = event.Body.Text
		case "tool_call":
			turn.ToolCalls = append(turn.ToolCalls, toolCall{Tool: event.Body.Tool, Input: event.Body.Input})
		case "usage":
			turns = append(turns, turn)
			turn = modelTurn{}
		}
	}
	raw, err := json.MarshalIndent(turns, "", "  ")
	require.NoError(t, err)
	recording := strings.ReplaceAll(string(raw), criterion, criterionPlaceholder)
	require.NotContains(t, recording, session, "the model named its Session, whose ID the next run does not have; record again")
	require.NoError(t, os.WriteFile(recordingFile, []byte(recording+"\n"), 0o644))
	t.Logf("recorded %d calls to the model in %s", len(turns), recordingFile)
}
