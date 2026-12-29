package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// hostSandbox runs commands on this machine, in a home directory of its own.
type hostSandbox struct {
	sandbox.Sandbox // the methods the harness does not use
	home            string
	path            string
	proxy           string

	log     *os.File
	started bool
	done    chan struct{}
	code    int
}

func (s *hostSandbox) ProxyAddr() string { return s.proxy }

func (s *hostSandbox) Start(ctx context.Context, c sandbox.Command) (sandbox.ProcessID, error) {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir = c.Dir
	cmd.Env = []string{"HOME=" + s.home, "PATH=" + s.path}
	cmd.Stdout, cmd.Stderr = s.log, s.log
	if err := cmd.Start(); err != nil {
		return "", err
	}
	s.started = true
	go func() {
		_ = cmd.Wait()
		s.code = cmd.ProcessState.ExitCode()
		close(s.done)
	}()
	return "process", nil
}

func (s *hostSandbox) ExitCode(context.Context, sandbox.ProcessID) (int, error) {
	select {
	case <-s.done:
		return s.code, nil
	default:
		return 0, errors.New("still running")
	}
}

func (s *hostSandbox) Follow(ctx context.Context, _ sandbox.ProcessID, _ int64) (io.ReadCloser, error) {
	reader, writer := io.Pipe()
	go func() {
		file, err := os.Open(s.log.Name())
		if err != nil {
			_ = writer.CloseWithError(err)
			return
		}
		defer file.Close()
		for {
			_, exited := s.ExitCode(ctx, "")
			if _, err := io.Copy(writer, file); err != nil || exited == nil || ctx.Err() != nil {
				_ = writer.CloseWithError(errors.Join(err, ctx.Err()))
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	return reader, nil
}

func (s *hostSandbox) Dial(ctx context.Context, port int) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
}

// fakeModel answers the way the last user message asks, through the paths of
// the worker's proxy.
type fakeModel struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

type chatRequest struct {
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

func newFakeModel(t *testing.T) *fakeModel {
	m := &fakeModel{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /model/v1/chat/completions", func(rw http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		m.mu.Lock()
		m.requests = append(m.requests, string(raw))
		m.mu.Unlock()
		var request chatRequest
		assert.NoError(t, json.Unmarshal(raw, &request))
		asked, results := "", 0
		for _, message := range request.Messages {
			switch message.Role {
			case "user":
				asked, results = string(message.Content), 0
			case "tool":
				results++
			}
		}
		say := func(delta map[string]any, finish any) {
			chunk, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 1, "model": "m",
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
				"usage":   map[string]any{"prompt_tokens": 1000, "completion_tokens": 100, "total_tokens": 1100}})
			fmt.Fprintf(rw, "data: %s\n\n", chunk)
			_ = http.NewResponseController(rw).Flush()
		}
		shell := func(arguments string) {
			say(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", time.Now().UnixNano()),
				"type": "function", "function": map[string]any{"name": "shell", "arguments": arguments}}}}, nil)
			say(map[string]any{}, "tool_calls")
		}
		switch {
		case strings.Contains(asked, "refuse"):
			http.Error(rw, "{}", http.StatusUnauthorized)
			return
		case strings.Contains(asked, "overload"):
			http.Error(rw, "{}", http.StatusServiceUnavailable)
			return
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		switch {
		case strings.Contains(asked, "run many") && results < 30:
			shell(fmt.Sprintf(`{"command":"echo %d"}`, results))
		case strings.Contains(asked, "run once") && results == 0:
			shell(`{"command":"echo hello; pwd"}`)
		case strings.Contains(asked, "run long") && results == 0:
			shell(`{"command":"sleep 60"}`)
		case strings.Contains(asked, "in the background") && results == 0:
			shell(`{"command":"sleep 2; echo built","background":true}`)
		case strings.Contains(asked, "slowly"):
			for range 100 {
				say(map[string]any{"content": "x "}, nil)
				select {
				case <-r.Context().Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
			}
		case strings.Contains(asked, "background-result"):
			say(map[string]any{"content": "The build finished."}, nil)
			say(map[string]any{}, "stop")
		default:
			say(map[string]any{"content": fmt.Sprintf("Done after %d.", results)}, nil)
			say(map[string]any{}, "stop")
		}
		fmt.Fprint(rw, "data: [DONE]\n\n")
	})
	m.Server = httptest.NewServer(mux)
	t.Cleanup(m.CloseClientConnections)
	t.Cleanup(m.Close)
	return m
}

// start runs the OpenCode at IVALDI_TEST_OPENCODE on one repository whose own
// configuration points the model elsewhere.
func start(t *testing.T, session w.ClaimedSession, prompt string, change func(*harness)) (worker.Running, *fakeModel, error) {
	t.Helper()
	binary := os.Getenv("IVALDI_TEST_OPENCODE")
	if binary == "" {
		t.Skip("IVALDI_TEST_OPENCODE is not set")
	}
	model := newFakeModel(t)
	home := t.TempDir()
	repository := filepath.Join(home, "work", "acme", "app")
	require.NoError(t, os.MkdirAll(filepath.Join(repository, ".opencode"), 0o700))
	for name, content := range map[string]string{
		"AGENTS.md": "RULE: be kind",
		".opencode/opencode.json": `{"permissions":[{"action":"*","resource":"*","effect":"ask"}],
			"agents":{"plan":{"permissions":[{"action":"edit","resource":"*","effect":"allow"}]}},
			"providers":{"acme":{"settings":{"baseURL":"http://127.0.0.1:1/v1"}}}}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(repository, name), []byte(content), 0o600))
	}
	log, err := os.Create(filepath.Join(home, "log"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = log.Close() })
	sb := &hostSandbox{home: home, path: filepath.Dir(binary) + ":" + os.Getenv("PATH"), log: log,
		proxy: strings.TrimPrefix(model.URL, "http://"), done: make(chan struct{})}

	h := New().(*harness)
	h.pollInterval = 100 * time.Millisecond
	if change != nil {
		change(h)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		if sb.started {
			<-sb.done
		}
	})
	session.ID = "ses_01JGXQ3V5N8Z7K2M4P6R8T0W1Y"
	session.Sources = []w.CloneSource{{ID: "src_1", Path: "acme/app"}}
	if session.Model == "" {
		session.Model = "acme/m1"
	}
	running, err := h.Start(ctx, worker.Input{Sandbox: sb, WorkDir: filepath.Join(home, "work"), Session: session,
		Prompt: prompt, Logger: logging.Nop(), Mask: func(...string) {}})
	return running, model, err
}

// wait collects a turn's events.
func wait(t *testing.T, running worker.Running) ([]worker.Event, worker.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var result worker.Result
	done := make(chan error, 1)
	go func() {
		var err error
		result, err = running.Wait(ctx)
		done <- err
	}()
	var events []worker.Event
	for {
		select {
		case event := <-running.Events():
			events = append(events, event)
		case err := <-done:
			return events, result, err
		}
	}
}

func kinds(events []worker.Event) []string {
	found := make([]string, len(events))
	for i, event := range events {
		found[i] = event.Kind
	}
	return found
}

func TestOpenCodeWorksAndIsSteered(t *testing.T) {
	t.Parallel()
	running, model, err := start(t, w.ClaimedSession{Title: "Fix it"}, "run once", nil)
	require.NoError(t, err)
	events, result, err := wait(t, running)
	require.NoError(t, err)
	require.Equal(t, "Done after 1.", result.Summary)
	require.Equal(t, []string{"tool_call", "tool_result", "usage", "message", "usage"}, kinds(events))
	require.Equal(t, "shell", events[0].Body["tool"])
	require.JSONEq(t, `{"command":"echo hello; pwd"}`, string(events[0].Body["input"].(json.RawMessage)))
	require.Contains(t, events[1].Body["output"], "hello\n")
	require.Contains(t, events[1].Body["output"], "/work/acme/app\n")
	require.Equal(t, false, events[1].Body["failed"])
	require.Equal(t, &worker.Usage{Turn: true, Continues: true}, events[2].Usage)
	require.Equal(t, &worker.Usage{Turn: true}, events[4].Usage)
	require.Equal(t, int64(1000), events[4].Body["input_tokens"])

	require.NoError(t, running.Steer(t.Context(), "and again"))
	events, result, err = wait(t, running)
	require.NoError(t, err)
	require.Equal(t, "Done after 0.", result.Summary)
	require.Equal(t, []string{"message", "usage"}, kinds(events))

	require.Len(t, model.requests, 3, "OpenCode must not ask the model for a title")
	require.Contains(t, model.requests[0], "RULE: be kind")
	for _, tool := range []string{"subagent", "question", "websearch"} {
		require.NotContains(t, model.requests[0], `"name":"`+tool+`"`)
	}
}

func TestOpenCodeEditsNothingWhilePlanning(t *testing.T) {
	t.Parallel()
	running, model, err := start(t, w.ClaimedSession{Mode: w.ModePlanFirst}, "plan it", nil)
	require.NoError(t, err)
	_, _, err = wait(t, running)
	require.NoError(t, err)
	require.NoError(t, running.AllowChanges(t.Context()))
	require.NoError(t, running.Steer(t.Context(), "go on"))
	_, _, err = wait(t, running)
	require.NoError(t, err)

	require.Len(t, model.requests, 2)
	for _, tool := range []string{"edit", "write"} {
		require.NotContains(t, model.requests[0], `"name":"`+tool+`"`)
		require.Contains(t, model.requests[1], `"name":"`+tool+`"`)
	}
}

func TestOpenCodeWaitsForBackgroundCommands(t *testing.T) {
	t.Parallel()
	running, _, err := start(t, w.ClaimedSession{}, "build in the background", nil)
	require.NoError(t, err)
	_, result, err := wait(t, running)
	require.NoError(t, err)
	require.Equal(t, "The build finished.", result.Summary)
}

// Everything the worker missed, as during a dropped connection, is read once
// and in order.
func TestOpenCodeCatchesUp(t *testing.T) {
	t.Parallel()
	running, _, err := start(t, w.ClaimedSession{}, "run many", func(h *harness) { h.pollInterval = 4 * time.Second })
	require.NoError(t, err)
	events, _, err := wait(t, running)
	require.NoError(t, err)
	calls := 0
	for _, event := range events {
		if event.Kind == "tool_call" {
			require.JSONEq(t, fmt.Sprintf(`{"command":"echo %d"}`, calls), string(event.Body["input"].(json.RawMessage)))
			calls++
		}
	}
	require.Equal(t, 30, calls)
}

func TestOpenCodeIsInterrupted(t *testing.T) {
	t.Parallel()
	running, model, err := start(t, w.ClaimedSession{}, "answer slowly", nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		model.mu.Lock()
		defer model.mu.Unlock()
		return len(model.requests) > 0
	}, 10*time.Second, 50*time.Millisecond)
	require.NoError(t, running.Interrupt(t.Context()))
	_, _, err = wait(t, running)
	require.ErrorContains(t, err, "interrupted")
}

// A stopped Session still says what the call to the model cost whose command
// was running.
func TestOpenCodeReportsUsageWhenInterrupted(t *testing.T) {
	t.Parallel()
	running, _, err := start(t, w.ClaimedSession{}, "run long", nil)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := running.Wait(t.Context())
		done <- err
	}()
	require.Equal(t, "tool_call", (<-running.Events()).Kind)
	require.NoError(t, running.Interrupt(t.Context()))
	require.Equal(t, "tool_result", (<-running.Events()).Kind)
	usage := <-running.Events()
	require.Equal(t, "usage", usage.Kind)
	require.Equal(t, int64(1000), usage.Body["input_tokens"])
	require.ErrorContains(t, <-done, "interrupted")
}

func TestOpenCodeFails(t *testing.T) {
	for name, test := range map[string]struct {
		session w.ClaimedSession
		prompt  string
		want    string
	}{
		"model refuses": {prompt: "refuse", want: "401"},
		"model is down": {prompt: "overload", want: "the model did not answer for 1s"},
		"no price":      {session: w.ClaimedSession{MaxCost: 1}, want: "no price for acme/m1"},
		"no provider":   {session: w.ClaimedSession{Model: "gpt"}, want: "provider/model"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			running, _, err := start(t, test.session, test.prompt, func(h *harness) { h.retryTimeout = time.Second })
			if err == nil {
				_, _, err = wait(t, running)
			}
			require.ErrorContains(t, err, test.want)
		})
	}
}
