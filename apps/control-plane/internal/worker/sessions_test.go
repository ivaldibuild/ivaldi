package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// scriptedHarness sends its script, then waits for one steer and repeats it.
type scriptedHarness struct {
	script  []Event
	started chan struct{}
	suffix  string
	// last is sent once the harness is interrupted.
	last []Event
}

type scriptedRun struct {
	scriptedHarness
	token  string
	events chan Event
	steers chan string
	result *Result

	interrupted chan struct{}
}

func (h scriptedHarness) Start(_ context.Context, in Input) (Running, error) {
	creds := in.Credentials()
	in.Logger.Info("using "+creds.Token, logging.F("git", creds.Git[0].Token))
	return &scriptedRun{scriptedHarness: h, token: creds.Token, events: make(chan Event), steers: make(chan string, 1), interrupted: make(chan struct{})}, nil
}

func (r *scriptedRun) Events() <-chan Event               { return r.events }
func (r *scriptedRun) AllowChanges(context.Context) error { return nil }
func (r *scriptedRun) Interrupt(context.Context) error    { close(r.interrupted); return nil }
func (r *scriptedRun) Steer(_ context.Context, text string) error {
	r.steers <- text
	return nil
}

func (r *scriptedRun) Wait(ctx context.Context) (Result, error) {
	for _, e := range r.script {
		select {
		case r.events <- e:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	if r.script = nil; r.started != nil {
		close(r.started)
		r.started = nil
	}
	if r.result != nil {
		return *r.result, nil
	}
	select {
	case text := <-r.steers:
		r.result = &Result{Summary: text + " " + r.token + r.suffix}
		return *r.result, nil
	case <-r.interrupted:
		for _, e := range r.last {
			r.events <- e
		}
		return Result{}, errors.New("interrupted")
	case <-ctx.Done():
		return Result{}, ctx.Err()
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
	s := NewSessions(SessionOptions{Client: Client{BaseURL: server.URL, HTTP: server.Client()}, Logger: logs, Max: 1})
	claim := func() *Run {
		t.Helper()
		run, err := s.claim(ctx)
		require.NoError(t, err)
		return run
	}
	control := func(id, kind string) {
		t.Helper()
		require.NoError(t, s.control(w.Message{ID: id, Type: kind, Body: json.RawMessage(`{"session_id":"ses_1","message":"continue"}`)}))
	}
	h := scriptedHarness{started: make(chan struct{})}
	for range 63 {
		h.script = append(h.script, Event{Kind: "message", Body: map[string]any{"text": "session-secret and repository-secret", "nested": map[string]string{"key": "repository-secret"}, "usage": 123}})
	}
	h.script = append(h.script, Event{Kind: "tool_result", Body: map[string]any{"output": strings.Repeat("x", 70000)}})
	done := make(chan error, 1)
	run := claim()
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
	control("message", "steer")
	control("message", "steer")
	require.NoError(t, <-done)
	require.Empty(t, run.steers)
	require.Equal(t, w.FinishSession{Status: "succeeded", Summary: "continue ****"}, <-finishes)
	require.NotContains(t, logs.String(), "secret")
	require.Contains(t, logs.String(), "****")

	// A rune crossing the byte limit is omitted after masking. The prefix
	// verifies that the token was replaced before applying the limit.
	run = claim()
	h = scriptedHarness{started: make(chan struct{}), suffix: strings.Repeat("x", w.MaxSummaryBytes-1-len("continue ****")) + "€"}
	control("long-message", "steer")
	require.NoError(t, run.Execute(ctx, h))
	require.Equal(t, w.FinishSession{Status: "succeeded", Summary: "continue ****" + strings.TrimSuffix(h.suffix, "€")}, <-finishes)

	// The last call to the model of a Session that a person stops is counted.
	for len(uploads) > 0 {
		<-uploads
	}
	run = claim()
	h = scriptedHarness{started: make(chan struct{}), last: []Event{{Kind: "usage", Body: map[string]any{"cost_usd": 0.5}}}}
	require.Equal(t, []string{"ses_1"}, s.ActiveSessionIDs())
	go func() { done <- run.Execute(ctx, h) }()
	select {
	case <-h.started:
	case <-ctx.Done():
		t.Fatal("worker did not start")
	}
	control("stop", "stop")
	control("stop", "stop")
	require.ErrorIs(t, <-done, context.Canceled)
	require.Empty(t, finishes)
	for last := false; !last; {
		batch = w.EventBatch{}
		require.NoError(t, json.Unmarshal(receive(), &batch))
		last = batch.Stopped
	}
	require.Equal(t, "usage", batch.Events[len(batch.Events)-1].Kind)

	// So is that of one that the stopping worker ends.
	stopping := NewSessions(s.SessionOptions)
	run, err := stopping.claim(ctx)
	require.NoError(t, err)
	h.started = make(chan struct{})
	go func() { done <- run.Execute(ctx, h) }()
	<-h.started
	close(stopping.quit)
	require.Error(t, <-done)
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "worker_stopped"}, <-finishes)
	kinds := ""
	for len(uploads) > 0 {
		kinds += string(<-uploads)
	}
	require.Contains(t, kinds, "usage")
	require.NotContains(t, kinds, `"stopped"`)
	require.Equal(t, []string{}, s.ActiveSessionIDs())

	run = claim()
	h = scriptedHarness{started: make(chan struct{})}
	err = run.ExecuteInSandbox(ctx, h, sandbox.Config{}, func(in Input) (http.Handler, error) {
		require.Equal(t, "ses_1", in.Session.ID)
		require.NotEmpty(t, in.Credentials().Token)
		return http.NotFoundHandler(), nil
	})
	require.Error(t, err)
	require.Empty(t, h.started)
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "sandbox_failed"}, <-finishes)
	run = claim()
	err = run.ExecuteInSandbox(ctx, h, sandbox.Config{}, func(Input) (http.Handler, error) { return nil, config.ErrModelCredential })
	require.ErrorIs(t, err, config.ErrModelCredential)
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "model_credential_missing"}, <-finishes)
	run = claim()
	err = run.ExecuteInSandbox(ctx, h, sandbox.Config{Provider: refusingProvider{}}, func(Input) (http.Handler, error) { return http.NotFoundHandler(), nil })
	require.ErrorIs(t, err, sandbox.ErrKeyRefused)
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "sandbox_key_refused"}, <-finishes)
	require.Empty(t, s.ActiveSessionIDs())
}

func TestSessionWithoutRepositoryPermission(t *testing.T) {
	const detail = "Ivaldi's App lacks Contents: Read and write"
	var asked int
	var events w.EventBatch
	var finish w.FinishSession
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var data any = w.WorkerStatus{ID: "ses_1"}
		switch req.URL.Path {
		case "/v1/worker/sessions/claim":
			data = w.ClaimResult{Session: &w.ClaimedSession{ID: "ses_1"}}
		case "/v1/worker/sessions/ses_1/credentials":
			asked++
			rw.Header().Set("Content-Type", "application/problem+json")
			rw.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(rw).Encode(map[string]any{"type": w.ProblemRepositoryPermission, "status": http.StatusConflict, "detail": detail})
			return
		case "/v1/worker/sessions/ses_1/events":
			assert.NoError(t, json.NewDecoder(req.Body).Decode(&events))
		case "/v1/worker/sessions/ses_1/finish":
			assert.NoError(t, json.NewDecoder(req.Body).Decode(&finish))
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": data})
	}))
	defer server.Close()
	s := NewSessions(SessionOptions{Client: Client{BaseURL: server.URL, HTTP: server.Client()}, Logger: loggingtest.NewRecorder(), Max: 1})
	run, err := s.claim(t.Context())
	require.NoError(t, err)
	require.ErrorContains(t, run.Execute(t.Context(), scriptedHarness{}), detail)
	require.Equal(t, 1, asked, "asking again cannot help")
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "repository_permission_missing"}, finish)
	require.Len(t, events.Events, 1)
	require.Equal(t, "error", events.Events[0].Kind)
	require.JSONEq(t, `{"error":"`+detail+`"}`, string(events.Events[0].Body))
}

// refusingProvider does not accept the worker's key.
type refusingProvider struct{ sandbox.Provider }

func (refusingProvider) Create(context.Context, sandbox.Spec, ssh.PublicKey) (sandbox.Endpoint, error) {
	return sandbox.Endpoint{}, sandbox.ErrKeyRefused
}
