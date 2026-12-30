package claudecode

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/proxy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Exercise the real CLI and detached input/output without a model key.
type host struct {
	sandbox.Sandbox
	home, bin, addr string
	log             *os.File
	cmd             *exec.Cmd
	done            chan struct{}
}

func (s *host) ProxyAddr() string { return s.addr }
func (s *host) command(ctx context.Context, c sandbox.Command) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir = c.Dir
	cmd.Env = []string{"HOME=" + s.home, "PATH=" + filepath.Dir(s.bin) + ":" + os.Getenv("PATH")}
	return cmd
}
func (s *host) Exec(ctx context.Context, c sandbox.Command) (sandbox.Result, error) {
	if c.Args[0] == "claude" {
		c.Args[0] = s.bin
	}
	out, err := s.command(ctx, c).CombinedOutput()
	return sandbox.Result{Stdout: out}, err
}
func (s *host) WriteFile(_ context.Context, p string, b []byte) error {
	return os.WriteFile(p, b, 0600)
}
func (s *host) Start(ctx context.Context, c sandbox.Command) (sandbox.ProcessID, error) {
	s.cmd = s.command(ctx, c)
	s.cmd.Stdout = s.log
	s.cmd.Stderr = s.log
	if err := s.cmd.Start(); err != nil {
		return "", err
	}
	go func() { _ = s.cmd.Wait(); close(s.done) }()
	return "test", nil
}
func (s *host) ExitCode(context.Context, sandbox.ProcessID) (int, error) {
	<-s.done
	return s.cmd.ProcessState.ExitCode(), nil
}
func (s *host) Follow(ctx context.Context, _ sandbox.ProcessID, offset int64) (io.ReadCloser, error) {
	f, err := os.Open(s.log.Name())
	if err != nil {
		return nil, err
	}
	_, err = f.Seek(offset, 0)
	if err != nil {
		f.Close()
		return nil, err
	}
	reader, writer := io.Pipe()
	go func() {
		defer f.Close()
		defer writer.Close()
		for {
			if _, err := io.Copy(writer, f); err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-s.done:
				io.Copy(writer, f)
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return reader, nil
}

const (
	anthropicModel = "anthropic/claude-sonnet-4-6"
	bedrockModel   = "bedrock/us.anthropic.claude-sonnet-4-6"
)

func TestCLI(t *testing.T) {
	for _, model := range []string{anthropicModel, bedrockModel} {
		t.Run(model, func(t *testing.T) { testCLI(t, model, 0, false) })
	}
}

func TestCLIBudgetAcrossTurns(t *testing.T) {
	testCLI(t, anthropicModel, 0.0006, false)
}

func TestClaudeResultErrors(t *testing.T) {
	for _, tc := range []struct {
		name         string
		subscription bool
		status       int
		result       string
		wantHint     bool
	}{
		{"temporary throttle", true, 429, "Server is temporarily limiting requests (not your usage limit)", false},
		{"usage limit", true, 429, "You've hit your 5-hour limit · resets 8:46pm (UTC)", false},
		{"proxy refusal", true, 403, "only the Session model is allowed", false},
		{"expired token", true, 401, "Invalid OAuth token", true},
		{"invalid API key", false, 401, "Invalid API key", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := envelope{Subtype: "success", IsError: true, APIStatus: tc.status, Result: tc.result}
			err := msg.resultError(tc.subscription)
			require.ErrorContains(t, err, "Claude Code: "+tc.result)
			assert.Equal(t, tc.wantHint, strings.Contains(err.Error(), "claude setup-token"))
		})
	}
}

func TestCLISubscription(t *testing.T) {
	for _, model := range []string{anthropicModel, anthropicModel + "[1m]"} {
		t.Run(model, func(t *testing.T) { testCLI(t, model, 0, true) })
	}
}

func testCLI(t *testing.T, model string, budget float64, subscription bool) {
	bin := os.Getenv("IVALDI_TEST_CLAUDE")
	if bin == "" {
		t.Skip("set IVALDI_TEST_CLAUDE to the pinned binary")
	}
	server := httptest.NewServer(fakeModel(t, model, subscription))
	defer server.Close()
	dir := t.TempDir()
	log, err := os.Create(filepath.Join(dir, "log"))
	require.NoError(t, err)
	defer log.Close()
	h := &host{home: dir, bin: bin, addr: server.Listener.Addr().String(), log: log, done: make(chan struct{})}
	exercise(t, h, dir, model, budget, subscription)
}

// subscriptionTransport replaces the provider after the real worker proxy.
type subscriptionTransport struct{ upstream http.Handler }

func (tr subscriptionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	rw := httptest.NewRecorder()
	tr.upstream.ServeHTTP(rw, req)
	return rw.Result(), nil
}

func fakeModel(t *testing.T, model string, subscription bool) http.Handler {
	const setupToken = "sk-ant-oat01-synthetic-worker-token"
	var calls atomic.Int32
	mux := http.NewServeMux()
	respond := func(rw http.ResponseWriter, req *http.Request) {
		bedrock := strings.HasPrefix(req.URL.Path, "/model/model/")
		raw, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		if bedrock {
			assert.Empty(t, req.Header.Get("Authorization"))
			assert.Contains(t, string(raw), "bedrock-2023-05-31")
			rw.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		} else {
			if subscription {
				assert.Equal(t, "Bearer "+setupToken, req.Header.Get("Authorization"))
				assert.Empty(t, req.Header.Get("x-api-key"))
				assert.Contains(t, req.Header.Get("Anthropic-Beta"), "oauth-")
				if strings.HasSuffix(model, "[1m]") {
					assert.Contains(t, req.Header.Get("Anthropic-Beta"), "context-1m")
				}
			} else {
				assert.Equal(t, "added-by-the-worker", req.Header.Get("x-api-key"))
			}
			rw.Header().Set("Content-Type", "text/event-stream")
		}
		n := calls.Add(1)
		if n == 2 {
			assert.Contains(t, string(raw), "unavailable while planning")
		}
		if n == 4 {
			assert.Contains(t, string(raw), "approved-output")
		}
		event := func(kind string, b map[string]any) {
			b["type"] = kind
			data, _ := json.Marshal(b)
			if bedrock {
				_, _ = rw.Write(bedrockChunk(data))
				return
			}
			fmt.Fprintf(rw, "event: %s\ndata: %s\n\n", kind, data)
		}
		event("message_start", map[string]any{"message": map[string]any{"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": "claude-sonnet-4-6", "content": []string{}, "usage": map[string]int{"input_tokens": 50, "output_tokens": 1}}})
		stop := "end_turn"
		start := map[string]any{"type": "text", "text": ""}
		delta := map[string]any{"type": "text_delta", "text": fmt.Sprintf("Answer %d", n)}
		if n == 1 || n == 3 {
			stop = "tool_use"
			start = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", n), "name": "Bash", "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": `{"command":"touch changed && echo approved-output"}`}
		}
		event("content_block_start", map[string]any{"index": 0, "content_block": start})
		event("content_block_delta", map[string]any{"index": 0, "delta": delta})
		event("content_block_stop", map[string]any{"index": 0})
		event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 5}})
		event("message_stop", map[string]any{})
	}
	if subscription {
		file := filepath.Join(t.TempDir(), "token")
		require.NoError(t, os.WriteFile(file, []byte(setupToken), 0600))
		cfg := config.Worker{ModelCredentials: map[string]config.ModelCredential{
			"personal": {Auth: config.ClaudeSubscription, OwnerPrincipalID: "prn_owner", KeyFile: file},
		}}
		mux.HandleFunc("POST /v1/messages", respond)
		p := proxy.New(cfg, keys.New(keys.Options{Config: cfg}), subscriptionTransport{mux})
		handler, err := p.Session(proxy.Session{
			Spec: w.ClaimedSession{Harness: "claude-code", Model: model, ModelCredential: "personal", ClaudeSubscription: true, DelegatorPrincipalID: "prn_owner"},
			Mask: func(...string) {}, Logger: logging.Nop(),
		})
		require.NoError(t, err)
		return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			assert.Equal(t, "Bearer added-by-the-worker", req.Header.Get("Authorization"))
			handler.ServeHTTP(rw, req)
		})
	}
	mux.HandleFunc("POST /model/v1/messages", respond)
	mux.HandleFunc("POST /model/model/"+strings.TrimPrefix(bedrockModel, "bedrock/")+"/invoke-with-response-stream", respond)
	return mux
}

// Bedrock wraps each Anthropic event in a chunk of an AWS event stream.
func bedrockChunk(event []byte) []byte {
	var headers []byte
	for _, h := range [][2]string{{":message-type", "event"}, {":event-type", "chunk"}, {":content-type", "application/json"}} {
		headers = append(headers, byte(len(h[0])))
		headers = append(headers, h[0]...)
		headers = append(headers, 7, 0, byte(len(h[1]))) // string and its length
		headers = append(headers, h[1]...)
	}
	payload, _ := json.Marshal(map[string][]byte{"bytes": event})
	frame := binary.BigEndian.AppendUint32(nil, uint32(16+len(headers)+len(payload)))
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(headers)))
	frame = binary.BigEndian.AppendUint32(frame, crc32.ChecksumIEEE(frame))
	frame = append(frame, headers...)
	frame = append(frame, payload...)
	return binary.BigEndian.AppendUint32(frame, crc32.ChecksumIEEE(frame))
}

func exercise(t *testing.T, sb sandbox.Sandbox, dir, model string, budget float64, subscription bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	run, err := New().Start(ctx, worker.Input{Sandbox: sb, WorkDir: dir, ModelRegion: "us-east-1", Session: w.ClaimedSession{Mode: w.ModePlanFirst, Model: model, MaxCost: budget, ClaudeSubscription: subscription, DelegatorPrincipalID: "prn_owner"}, Prompt: "Plan"})
	require.NoError(t, err)
	r := run.(*running)
	if h, ok := sb.(*host); ok {
		defer func() {
			r.stop()
			<-h.done
			// StartStream's fifth argument is the temporary stream directory.
			if d := h.cmd.Args[4]; strings.HasPrefix(d, "/tmp/ivaldi-stream-") {
				os.RemoveAll(d)
			}
		}()
	} else {
		defer r.stop()
	}
	for turn := 1; turn <= 2; turn++ {
		done := make(chan error, 1)
		go func() {
			result, err := run.Wait(ctx)
			if err == nil {
				assert.Equal(t, fmt.Sprintf("Answer %d", turn*2), result.Summary)
			}
			done <- err
		}()
		var turns, results int
		var cost float64
	collecting:
		for {
			select {
			case e := <-run.Events():
				if e.Kind == "tool_result" {
					results++
					assert.Equal(t, turn == 1, e.Body["failed"])
				}
				if e.Usage != nil {
					cost += e.Usage.CostUSD
					if e.Usage.Turn {
						turns++
						assert.Equal(t, int64(5), e.Body["output_tokens"])
					}
				}
			case err := <-done:
				if turn == 2 && budget > 0 {
					require.ErrorIs(t, err, worker.ErrBudgetReached)
					require.Equal(t, 1, turns)
					return
				}
				require.NoError(t, err)
				break collecting
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		require.Equal(t, 2, turns)
		require.Equal(t, 1, results)
		require.InDelta(t, 0.00045, cost, 0.0000001)
		if turn == 1 {
			require.NoError(t, run.AllowChanges(ctx))
			require.NoError(t, run.Steer(ctx, "Approved"))
		}
	}
}

func TestStreamsCountCallsOnce(t *testing.T) {
	r := &running{events: make(chan worker.Event, 4), calls: map[string]bool{}}
	var msg envelope
	require.NoError(t, json.NewDecoder(bytes.NewBufferString(`{"type":"stream_event","api_message_id":"m","event":{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":17}}}`)).Decode(&msg))
	for range 2 {
		require.NoError(t, r.handle(t.Context(), msg))
	}
	require.Len(t, r.events, 1)
	require.True(t, (<-r.events).Usage.Continues)
}
