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

// replayModel serves the recording as an API that is compatible with OpenAI's.
// How many answers a request already holds says which comes next, so a request
// that OpenCode repeats gets the same one.
func replayModel(t *testing.T, key, criterion string) *httptest.Server {
	t.Helper()
	raw, err := os.ReadFile(recordingFile)
	require.NoError(t, err)
	var turns []modelTurn
	require.NoError(t, json.Unmarshal([]byte(strings.ReplaceAll(string(raw), criterionPlaceholder, criterion)), &turns))

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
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
		if !assert.Less(t, answered, len(turns), "OpenCode asked the model for more than the recording holds") {
			http.Error(rw, "{}", http.StatusBadRequest)
			return
		}
		turns[answered].stream(rw, answered)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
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
