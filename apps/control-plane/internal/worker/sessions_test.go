package worker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type scriptedHarness struct {
	script  []Event
	started chan struct{}
	suffix  string
}

func (h scriptedHarness) Run(ctx context.Context, in Input, out chan<- Event) (string, error) {
	creds := in.Credentials()
	in.Logger.Info("using "+creds.Token, logging.F("git", creds.Git[0].Token))
	for _, e := range h.script {
		select {
		case out <- e:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	close(h.started)
	select {
	case message := <-in.Steers:
		return message + " " + creds.Token + h.suffix, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestWorkerSessions(t *testing.T) {
	uploads := make(chan []byte, 5)
	finishes := make(chan w.FinishSession, 2)
	retry := true
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodPost, req.Method)
		var data any
		switch req.URL.Path {
		case "/v1/worker/sessions/claim":
			data = w.ClaimResult{Session: &w.ClaimedSession{ID: "ses_1"}}
		case "/v1/worker/sessions/ses_1/credentials":
			expiry := time.Now().Add(time.Hour)
			data = w.SessionCredentials{Token: "session-secret", ExpiresAt: expiry, Git: []w.GitCredential{{Token: "repository-secret", ExpiresAt: expiry}}}
		case "/v1/worker/sessions/ses_1/events":
			body, err := io.ReadAll(req.Body)
			assert.NoError(t, err)
			uploads <- body
			if retry {
				retry = false
				rw.WriteHeader(503)
				return
			}
			data = w.WorkerStatus{ID: "ses_1", Status: "running"}
		case "/v1/worker/sessions/ses_1/finish":
			var finish w.FinishSession
			assert.NoError(t, json.NewDecoder(req.Body).Decode(&finish))
			finishes <- finish
			data = w.WorkerStatus{ID: "ses_1", Status: finish.Status}
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			rw.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": data})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	logs := loggingtest.NewRecorder()
	s := NewSessions(Client{BaseURL: server.URL, HTTP: server.Client()}, logs)
	handle := func(id, kind string) *Run {
		t.Helper()
		run, err := s.Handle(ctx, id, kind, json.RawMessage(`{"session_id":"ses_1","message":"continue"}`))
		require.NoError(t, err)
		return run
	}
	h := scriptedHarness{started: make(chan struct{})}
	h.script = append(h.script, Event{"status_changed", map[string]any{"status": "running"}})
	for range 63 {
		h.script = append(h.script, Event{"message", map[string]any{"text": "session-secret and repository-secret", "nested": map[string]string{"key": "repository-secret"}, "usage": 123}})
	}
	h.script = append(h.script, Event{"tool_result", map[string]any{"output": strings.Repeat("x", 70000)}})
	done := make(chan error, 1)
	run := handle("available", "work_available")
	require.Equal(t, []string{"ses_1"}, s.ActiveSessionIDs())
	go func() { done <- run.Execute(ctx, h) }()
	receive := func() []byte {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for worker batch")
			return nil
		case body := <-uploads:
			return body
		}
	}
	first := receive()
	require.Equal(t, first, receive(), "the retry must use the same event IDs")
	require.NotContains(t, string(first), "secret")
	var batch w.EventBatch
	require.NoError(t, json.Unmarshal(first, &batch))
	require.Len(t, batch.Events, 64)
	require.Contains(t, string(batch.Events[1].Body), `"usage":123`)
	require.Equal(t, int64(64), batch.Events[63].Sequence)
	// The harness is waiting for a steer. The timer must flush the partial batch.
	require.NoError(t, json.Unmarshal(receive(), &batch))
	require.Len(t, batch.Events, 1)
	require.Equal(t, int64(65), batch.Events[0].Sequence)
	require.Contains(t, string(batch.Events[0].Body), `"truncated":true`)
	handle("message", "steer")
	handle("message", "steer")
	require.NoError(t, <-done)
	require.Empty(t, run.steers)
	require.Equal(t, w.FinishSession{Status: "succeeded", Summary: "continue ****"}, <-finishes)
	require.NotContains(t, logs.String(), "secret")
	require.Contains(t, logs.String(), "****")

	// A rune crossing the byte limit is omitted after masking. The prefix
	// verifies that the token was replaced before applying the limit.
	run = handle("long", "work_available")
	h = scriptedHarness{started: make(chan struct{}), suffix: strings.Repeat("x", w.MaxSummaryBytes-1-len("continue ****")) + "€"}
	handle("long-message", "steer")
	require.NoError(t, run.Execute(ctx, h))
	require.Equal(t, w.FinishSession{Status: "succeeded", Summary: "continue ****" + strings.TrimSuffix(h.suffix, "€")}, <-finishes)

	run = handle("next", "work_available")
	h = scriptedHarness{started: make(chan struct{})}
	require.Equal(t, []string{"ses_1"}, s.ActiveSessionIDs())
	go func() { done <- run.Execute(ctx, h) }()
	select {
	case <-h.started:
	case <-ctx.Done():
		t.Fatal("worker did not start")
	}
	handle("stop", "stop")
	handle("stop", "stop")
	require.ErrorIs(t, <-done, context.Canceled)
	require.Empty(t, finishes)
	require.Equal(t, []string{}, s.ActiveSessionIDs())

	run = handle("failed", "work_available")
	h = scriptedHarness{started: make(chan struct{})}
	err := run.ExecuteInSandbox(ctx, h, sandbox.Config{}, func(in Input) (http.Handler, error) {
		require.Equal(t, "ses_1", in.Session.ID)
		require.NotEmpty(t, in.Credentials().Token)
		return http.NotFoundHandler(), nil
	})
	require.Error(t, err)
	require.Empty(t, h.started)
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "sandbox_failed"}, <-finishes)
	run = handle("no credential", "work_available")
	err = run.ExecuteInSandbox(ctx, h, sandbox.Config{}, func(Input) (http.Handler, error) { return nil, config.ErrModelCredential })
	require.ErrorIs(t, err, config.ErrModelCredential)
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "model_credential_missing"}, <-finishes)
	require.Empty(t, s.ActiveSessionIDs())
}
