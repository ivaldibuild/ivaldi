// Package claudecode drives the pinned Claude Code CLI over stream-json.
package claudecode

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/proxy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const Version = "2.1.358"

type harness struct{}

func New() worker.Harness { return harness{} }

type running struct {
	subscription bool
	stream       *sandbox.Stream
	events       chan worker.Event
	model        string
	changes      atomic.Bool
	stopping     atomic.Bool
	// A steer arriving before a result belongs to the next Wait. Claude may
	// otherwise merge messages into a single result while the worker waits twice.
	mu      sync.Mutex
	pending []string
	first   bool
	offset  int64
	totals  float64
	tools   map[string]string
	calls   map[string]bool
	input   tokens
	callID  string
	final   *worker.Event // last call, awaiting the turn cost
	summary string
}

func (harness) Start(ctx context.Context, in worker.Input) (worker.Running, error) {
	provider, model, _ := strings.Cut(in.Session.Model, "/")
	if model == "" || strings.HasPrefix(model, "-") {
		return nil, errors.New("invalid Claude model")
	}
	version, err := in.Sandbox.Exec(ctx, sandbox.Command{Args: []string{"claude", "--version"}})
	if err != nil {
		return nil, err
	}
	if version.ExitCode != 0 || !strings.HasPrefix(string(version.Stdout), Version+" ") {
		return nil, fmt.Errorf("the sandbox must have Claude Code %s", Version)
	}
	addr := "http://" + in.Sandbox.ProxyAddr()
	args := append([]string{"env"}, worker.ProxyEnvironment(in.Sandbox)...)
	args = append(args, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "GIT_TERMINAL_PROMPT=0")
	base := strings.TrimSuffix(addr+proxy.ModelPath, "/")
	mode := "--bare"
	if in.Session.ClaudeSubscription {
		if provider != "anthropic" || in.Session.DelegatorPrincipalID == "" {
			return nil, errors.New("a personal Claude subscription needs an Anthropic model and a Session owner")
		}
		// Bare mode skips OAuth. Restricted mode ignores project settings
		// while still allowing the worker's explicitly configured MCP server.
		mode = "--restricted"
		args = append([]string{"env", "-u", "ANTHROPIC_API_KEY", "-u", "ANTHROPIC_AUTH_TOKEN", "-u", "CLAUDE_CODE_USE_BEDROCK", "-u", "CLAUDE_CODE_USE_VERTEX", "-u", "CLAUDE_CODE_USE_FOUNDRY"}, args[1:]...)
		args = append(args, "CLAUDE_CONFIG_DIR=/tmp/ivaldi-claude-"+rand.Text())
	}
	switch provider {
	case "anthropic":
		args = append(args, "ANTHROPIC_BASE_URL="+base)
		if in.Session.ClaudeSubscription {
			args = append(args, "CLAUDE_CODE_OAUTH_TOKEN=added-by-the-worker")
		} else {
			args = append(args, "ANTHROPIC_API_KEY=added-by-the-worker")
		}
	case "bedrock":
		if in.ModelRegion == "" {
			return nil, errors.New("Bedrock needs an AWS region")
		}
		args = append(args, "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_SKIP_BEDROCK_AUTH=1", "AWS_REGION="+in.ModelRegion, "ANTHROPIC_BEDROCK_BASE_URL="+base)
	default:
		return nil, errors.New("Claude Code requires anthropic or bedrock")
	}
	args = append(args, "claude", mode, "-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
		"--no-session-persistence", "--strict-mcp-config", "--setting-sources", "", "--disable-slash-commands", "--model", model,
		"--tools", "Read,Glob,Grep,Bash,Write,Edit", "--permission-mode", "manual", "--permission-prompt-tool", "stdio")
	if in.Session.MaxCost > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(in.Session.MaxCost, 'f', -1, 64))
	}
	if len(in.Session.Tools) > 0 {
		config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"ivaldi": map[string]string{"type": "http", "url": addr + proxy.MCPPath}}})
		args = append(args, "--mcp-config", string(config))
	}
	dir := in.WorkDir
	if len(in.Session.Sources) == 1 {
		dir = path.Join(dir, in.Session.Sources[0].Path)
	}
	stream, err := sandbox.StartStream(ctx, in.Sandbox, sandbox.Command{Args: args, Dir: dir})
	if err != nil {
		return nil, err
	}
	r := &running{subscription: in.Session.ClaudeSubscription, stream: stream, model: in.Session.Model, first: true, events: make(chan worker.Event), tools: make(map[string]string), calls: make(map[string]bool)}
	r.changes.Store(in.Session.Mode != w.ModePlanFirst)
	if err = r.prompt(ctx, in.Prompt); err != nil {
		r.stop()
		return nil, err
	}
	return r, nil
}

func (r *running) Events() <-chan worker.Event        { return r.events }
func (r *running) AllowChanges(context.Context) error { r.changes.Store(true); return nil }
func (r *running) Steer(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = append(r.pending, text)
	return nil
}
func (r *running) send(ctx context.Context, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return r.stream.Send(ctx, line)
}
func (r *running) prompt(ctx context.Context, text string) error {
	return r.send(ctx, map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": text}})
}
func (r *running) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = r.stream.Stop(ctx)
}
func (r *running) Interrupt(ctx context.Context) error {
	r.stopping.Store(true)
	err := r.send(ctx, map[string]any{"type": "control_request", "request_id": rand.Text(), "request": map[string]string{"subtype": "interrupt"}})
	if err != nil {
		r.stop()
	}
	return err
}

func (r *running) Wait(ctx context.Context) (result worker.Result, err error) {
	defer func() {
		if err != nil {
			r.stop()
		}
	}()
	if !r.first {
		r.mu.Lock()
		pending := r.pending
		r.pending = nil
		r.mu.Unlock()
		if len(pending) == 0 {
			// Several steers can arrive before Wait takes the queue. The
			// worker may then ask once more after the batch has settled.
			return worker.Result{Summary: r.summary}, nil
		}
		if err = r.prompt(ctx, strings.Join(pending, "\n\n")); err != nil {
			return result, err
		}
	}
	r.first = false
	out, err := r.stream.Follow(ctx, r.offset)
	if err != nil {
		return result, err
	}
	defer out.Close()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 32<<20)
	for lines.Scan() {
		r.offset += int64(len(lines.Bytes()) + 1)
		var msg envelope
		if err = json.Unmarshal(lines.Bytes(), &msg); err != nil {
			return result, fmt.Errorf("decode Claude Code output: %w", err)
		}
		if msg.Type == "result" {
			if err = r.finishUsage(ctx, msg.Cost); err != nil {
				return result, err
			}
			if err := msg.resultError(r.subscription); err != nil {
				return result, err
			}
			r.summary = msg.Result
			return worker.Result{Summary: msg.Result}, nil
		}
		if err = r.handle(ctx, msg); err != nil {
			return result, err
		}
	}
	if err = lines.Err(); err != nil {
		return result, err
	}
	return result, r.stream.ExitError(ctx)
}

func (msg envelope) resultError(subscription bool) error {
	if msg.Subtype == "error_max_budget_usd" {
		return worker.ErrBudgetReached
	}
	if !msg.IsError && msg.Subtype == "success" {
		return nil
	}
	detail := strings.TrimSpace(msg.Result + " " + strings.Join(msg.Errors, ", "))
	if subscription && msg.APIStatus == 401 {
		detail += "\nIf the worker token has expired, replace it with one from claude setup-token."
	}
	// API failures can carry subtype "success" with is_error set.
	if msg.Subtype == "success" {
		return fmt.Errorf("Claude Code: %s", detail)
	}
	return fmt.Errorf("Claude Code %s: %s", msg.Subtype, detail)
}
