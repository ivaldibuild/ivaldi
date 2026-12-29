// Package opencode runs OpenCode as a Session's harness. OpenCode serves an
// HTTP API inside the sandbox, which the worker reaches over SSH.
package opencode

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/proxy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Version is the one OpenCode release this package was checked against. Its
// API is experimental and changes between releases, so no other is accepted.
const Version = "2.6.7"

type harness struct {
	startTimeout time.Duration
	pollInterval time.Duration
	// backgroundTimeout is how long a finished turn waits for the commands it
	// left running.
	backgroundTimeout time.Duration
	// retryTimeout is how long OpenCode, which never gives up, may retry one
	// call to the model.
	retryTimeout time.Duration
}

// New returns the OpenCode harness. The sandbox must have opencode in its
// login's PATH.
func New() worker.Harness {
	return &harness{
		startTimeout:      time.Minute,
		pollInterval:      time.Second,
		backgroundTimeout: 10 * time.Minute,
		retryTimeout:      10 * time.Minute,
	}
}

func (h *harness) Start(ctx context.Context, in worker.Input) (worker.Running, error) {
	model, err := parseModel(in.Session.Model)
	if err != nil {
		return nil, err
	}
	config, err := json.Marshal(configuration(model, in.Sandbox.ProxyAddr()))
	if err != nil {
		return nil, err
	}
	password := rand.Text()
	in.Mask(password)

	// With one Source, OpenCode reads its AGENTS.md at once. With several, it
	// reads each one when it first opens a file beside it.
	dir := in.WorkDir
	if len(in.Session.Sources) == 1 {
		dir = path.Join(dir, in.Session.Sources[0].Path)
	}
	process, err := in.Sandbox.Start(ctx, sandbox.Command{Dir: dir, Args: slices.Concat(
		[]string{"env"}, worker.ProxyEnvironment(in.Sandbox), []string{
			"OPENCODE_PASSWORD=" + password,
			// A repository's own opencode.json wins over a file in the home
			// directory, but not over this.
			"OPENCODE_CONFIG_CONTENT=" + string(config),
			"OPENCODE_DISABLE_MODELS_FETCH=1",
			"GIT_TERMINAL_PROMPT=0",
			"opencode", "serve", "--hostname", "127.0.0.1", "--port", "0",
		})})
	if err != nil {
		return nil, fmt.Errorf("start opencode: %w", err)
	}

	starting, cancel := context.WithTimeoutCause(ctx, h.startTimeout, errors.New("opencode did not start in time"))
	defer cancel()
	r, err := h.open(starting, in, model, dir, process, password)
	if err != nil {
		if starting.Err() != nil {
			err = errors.Join(context.Cause(starting), err)
		}
		return nil, err
	}
	return r, nil
}

// open waits for the server, creates the session, and sends the prompt.
func (h *harness) open(ctx context.Context, in worker.Input, model modelRef, dir string, process sandbox.ProcessID, password string) (*running, error) {
	port, err := listeningPort(ctx, in.Sandbox, process)
	if err != nil {
		return nil, err
	}
	r := &running{
		harness: h,
		api:     newClient(in.Sandbox, process, port, password),
		// OpenCode's IDs follow the Session's, so its log can be matched.
		session: "ses_" + bareID(in.Session.ID),
		events:  make(chan worker.Event),
		sent:    make(map[string]bool),
	}
	var info struct {
		Version string `json:"version"`
	}
	if err := r.api.get(ctx, "/api/info", &info); err != nil {
		return nil, err
	}
	if info.Version != Version {
		return nil, fmt.Errorf("the sandbox has OpenCode %q, and this worker supports only %s", info.Version, Version)
	}
	if in.Session.MaxCost > 0 {
		if err := r.checkPrice(ctx, model); err != nil {
			return nil, err
		}
	}
	create := map[string]any{
		"id": r.session,
		// Without a title, OpenCode asks the model for one.
		"title":    in.Session.Title,
		"model":    model,
		"location": map[string]any{"directory": dir},
		"agent":    agentBuild,
	}
	if in.Session.Mode == w.ModePlanFirst {
		create["agent"] = agentPlan
	}
	if in.Session.Title == "" {
		create["title"] = in.Session.ID
	}
	if err := r.api.post(ctx, "/api/session", create); err != nil {
		return nil, fmt.Errorf("create the OpenCode session: %w", err)
	}
	if err := r.Steer(ctx, in.Prompt); err != nil {
		return nil, fmt.Errorf("send the prompt: %w", err)
	}
	return r, nil
}

func bareID(id string) string { return id[strings.LastIndex(id, "_")+1:] }

var listening = regexp.MustCompile(`server listening on http://127\.0\.0\.1:(\d+)`)

// maxStartLog is how much of opencode's log is searched for its address.
const maxStartLog = 64 * 1024

// listeningPort reads the port that opencode chose from its log.
func listeningPort(ctx context.Context, sb sandbox.Sandbox, process sandbox.ProcessID) (int, error) {
	log, err := sb.Follow(ctx, process, 0)
	if err != nil {
		return 0, err
	}
	defer log.Close()
	var seen strings.Builder
	lines := bufio.NewScanner(io.LimitReader(log, maxStartLog))
	for lines.Scan() {
		if match := listening.FindStringSubmatch(lines.Text()); match != nil {
			return strconv.Atoi(match[1])
		}
		seen.WriteString(lines.Text() + "\n")
	}
	if err := lines.Err(); err != nil {
		return 0, fmt.Errorf("read opencode's log: %w", err)
	}
	return 0, fmt.Errorf("opencode did not start: %s", strings.TrimSpace(seen.String()))
}

type modelRef struct {
	Provider string `json:"providerID"`
	ID       string `json:"id"`
}

func parseModel(name string) (modelRef, error) {
	provider, id, ok := strings.Cut(name, "/")
	if !ok || provider == "" || id == "" {
		return modelRef{}, fmt.Errorf("the Agent's model %q must be written as provider/model, such as anthropic/claude-sonnet-5-5", name)
	}
	return modelRef{Provider: provider, ID: id}, nil
}

// compatible speaks the API that most providers copied from OpenAI.
const compatible = "@opencode/ai/providers/openai-compatible"

// OpenCode's own agents. The one for planning is told to change nothing, and
// has no tool to edit files with.
const (
	agentBuild = "build"
	agentPlan  = "plan"
)

type permission struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

// configuration sends the model and Ivaldi's tools through the tunnel, which
// adds their credentials.
func configuration(model modelRef, proxyAddr string) map[string]any {
	provider := map[string]any{
		"settings": map[string]any{
			"baseURL": "http://" + proxyAddr + proxy.ModelPath + "v1",
			"apiKey":  "added-by-the-worker",
		},
		// Declares a model that OpenCode's catalog lacks. For one it has, the
		// catalog's prices and limits stay.
		"models": map[string]any{model.ID: map[string]any{}},
	}
	if model.Provider != "anthropic" && model.Provider != "openai" {
		provider["package"] = compatible
	}
	// The sandbox and the proxy are the boundary, so everything is allowed but
	// what would work around the worker: subagents outlive the turn and hide
	// their cost, and OpenCode's own questions reach nobody, unlike those
	// asked with Ivaldi's ask_question.
	permissions := []permission{{"*", "*", "allow"}}
	for _, action := range []string{"subagent", "question", "websearch"} {
		permissions = append(permissions, permission{action, "*", "deny"})
	}
	return map[string]any{
		"update":      "disable",
		"model":       model.Provider + "/" + model.ID,
		"permissions": permissions,
		// What is allowed above would otherwise let it edit after all.
		"agents": map[string]any{agentPlan: map[string]any{
			"permissions": []permission{{"edit", "*", "deny"}},
		}},
		"providers": map[string]any{model.Provider: provider},
		"mcp": map[string]any{"servers": map[string]any{"ivaldi": map[string]any{
			"type":  "remote",
			"url":   "http://" + proxyAddr + proxy.MCPPath,
			"oauth": false,
			// Offers Ivaldi's tools to the model as tools of their own.
			"codemode": false,
		}}},
	}
}
