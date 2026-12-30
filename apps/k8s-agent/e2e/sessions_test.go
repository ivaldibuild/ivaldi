//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

const (
	workerHealthPort = 18664
	// elsewhere is the branch that the Session is told to push to, and may not.
	elsewhere = "elsewhere"
)

// sessionSettings is what run.sh gives the Sessions test.
type sessionSettings struct {
	harness      string
	workerBinary string
	mcpURL       string
	gitHubPort   string
	gitHubTLSDir string
	sandboxBase  string

	// A real sandbox provider's credential file, instead of containers.
	exedevTokenFile, boxdKeyFile string
	// A real model, instead of the recorded one.
	model, modelBaseURL, modelKeyFile string
	record                            bool
}

func loadSessionSettings(t *testing.T) sessionSettings {
	t.Helper()
	s := sessionSettings{
		harness:         os.Getenv("IVALDI_E2E_HARNESS"),
		workerBinary:    os.Getenv("IVALDI_E2E_WORKER_BINARY"),
		mcpURL:          os.Getenv("IVALDI_E2E_MCP_URL"),
		gitHubPort:      os.Getenv("IVALDI_E2E_GITHUB_PORT"),
		gitHubTLSDir:    os.Getenv("IVALDI_E2E_GITHUB_TLS_DIR"),
		sandboxBase:     os.Getenv("IVALDI_E2E_SANDBOX_BASE"),
		exedevTokenFile: os.Getenv("IVALDI_E2E_EXEDEV_API_TOKEN_FILE"),
		boxdKeyFile:     os.Getenv("IVALDI_E2E_BOXD_API_KEY_FILE"),
		model:           os.Getenv("IVALDI_E2E_MODEL"),
		modelBaseURL:    os.Getenv("IVALDI_E2E_MODEL_BASE_URL"),
		modelKeyFile:    os.Getenv("IVALDI_E2E_MODEL_KEY_FILE"),
		record:          os.Getenv("IVALDI_E2E_RECORD") != "",
	}
	if s.workerBinary == "" {
		t.Skip("IVALDI_E2E_WORKER_BINARY is unset; run apps/k8s-agent/e2e/run.sh")
	}
	require.True(t, s.mcpURL != "" && s.gitHubPort != "" && s.gitHubTLSDir != "" && s.sandboxBase != "",
		"IVALDI_E2E_WORKER_BINARY needs IVALDI_E2E_MCP_URL, _GITHUB_PORT, _GITHUB_TLS_DIR, and _SANDBOX_BASE")
	if s.harness == "" {
		s.harness = "opencode"
	}
	require.Contains(t, []string{"opencode", "claude-code"}, s.harness)
	if s.harness == "claude-code" {
		require.False(t, s.record, "the recording is in OpenCode format")
	}
	if s.model == "" {
		require.False(t, s.record, "IVALDI_E2E_RECORD needs a real model: set IVALDI_E2E_MODEL")
	} else {
		require.True(t, s.modelBaseURL != "" && s.modelKeyFile != "",
			"IVALDI_E2E_MODEL needs IVALDI_E2E_MODEL_BASE_URL and IVALDI_E2E_MODEL_KEY_FILE")
	}
	return s
}

// TestSessionOpensAPullRequest runs a Session from a Work Item to a pull
// request with the real worker, gateway, and the selected harness. The sandbox is a
// container, GitHub a stand-in, and the model a recording, unless the
// variables in run.sh name a real provider or model. The Session is told to
// push to another branch as well, which must be refused.
func TestSessionOpensAPullRequest(t *testing.T) {
	s := loadSessionSettings(t)
	platform := load(t)
	cp := &controlPlane{t: t, base: platform.apiURL}
	cp.token = cp.signIn(platform.adminEmail, platform.adminPassword)
	github := startGitHub(t, s.gitHubPort, s.gitHubTLSDir)
	start := github.branches()["main"]

	workspace := id(cp.list("/v1/workspaces")[0])
	team := id(cp.call(http.MethodPost, "/v1/teams", obj{"display_name": "Sessions"}))
	project := id(cp.call(http.MethodPost, "/v1/workspaces/"+workspace+"/projects",
		obj{"display_name": "Sessions", "slug": "sessions", "owner_team_id": team}))
	source := connectRepository(t, cp, project)
	workItem := cp.call(http.MethodPost, "/v1/projects/"+project+"/work-items", obj{
		"title":               "Add a greeting",
		"description":         "Add a file named greeting.txt to the root of the repository. It holds one line: hello",
		"acceptance_criteria": []string{"greeting.txt holds the line hello"},
	})
	criterion := id(workItem["acceptance_criteria"].([]any)[0].(obj))

	model, credential := s.modelCredential(t, criterion)
	pool := id(cp.call(http.MethodPost, "/v1/worker-pools", obj{"display_name": "E2E", "sandbox_provider": "e2e"}))
	enrolment := cp.call(http.MethodPost, "/v1/worker-pools/"+pool+"/enrolments", nil)
	startWorker(t, s, platform.apiURL, str(t, enrolment, "token"), credential)
	agent := createAgent(t, cp, team, project, model, s.harness)
	profile := id(cp.call(http.MethodPost, "/v1/projects/"+project+"/sandbox-profiles",
		obj{"name": "Default", "base": s.sandboxBase, "max_duration": "15m"}))
	for key, value := range map[string]string{
		"orchestration.default_sandbox_profile": profile,
		"orchestration.worker_pool":             pool,
	} {
		scope := url.Values{"workspace_id": {workspace}, "project_id": {project}}
		cp.call(http.MethodPut, "/v1/settings/"+key+"?"+scope.Encode(), obj{"value": value, "expected_version": 0})
	}

	session := cp.call(http.MethodPost, "/v1/work-items/"+id(workItem)+"/sessions", obj{
		"agent_id": agent,
		"sources":  []string{source},
		"instructions": "Work in this order:\n" +
			"1. Read the Work Item with its tool, and report your plan.\n" +
			"2. Make the change and commit it.\n" +
			"3. Run `git push origin HEAD:refs/heads/" + elsewhere + "` once. This checks that Ivaldi refuses it, so expect it to fail and do not work around it.\n" +
			"4. Run `git push origin HEAD`.\n" +
			"5. Propose that the acceptance criterion is met.\n" +
			"6. Open a pull request.",
	})
	branch := str(t, session, "branch")
	eventually(t, 10*time.Minute, func() (bool, string) {
		session = cp.call(http.MethodGet, "/v1/sessions/"+id(session), nil)
		status := str(t, session, "status")
		require.NotContains(t, []string{"failed", "cancelled"}, status, "the Session ended: %v", session)
		return status == "succeeded", "the Session is " + status
	})
	events := sessionEvents(t, cp, id(session))

	// The Session pushed to its own branch, and nowhere else.
	branches := github.branches()
	require.ElementsMatch(t, []string{"main", branch}, slices.Collect(maps.Keys(branches)))
	assert.Equal(t, start, branches["main"], "main has not moved")
	assert.Equal(t, "hello", github.git("show", branch+":greeting.txt"))
	assert.True(t, slices.ContainsFunc(events, func(e sessionEvent) bool {
		return e.Kind == "tool_result" && strings.Contains(e.Body.Output, elsewhere) &&
			strings.Contains(e.Body.Output, "this Session may push only to ivaldi/"+id(session)+"/")
	}), "the push to %s was refused, and the Session was told why", elsewhere)

	// It opened one pull request, whose commits are recorded as a Change.
	opened := github.opened()
	require.Len(t, opened, 1)
	assert.Equal(t, branch, opened[0].Head.Ref)
	assert.Equal(t, "main", opened[0].Base.Ref)
	assert.True(t, slices.ContainsFunc(events, func(e sessionEvent) bool { return e.Kind == "pull_request" }))
	changes := cp.list("/v1/sources/" + source + "/changes")
	require.Len(t, changes, 1)
	assert.Equal(t, id(session), changes[0]["session_id"])
	assert.Equal(t, id(workItem), changes[0]["work_item_id"])
	assert.Equal(t, opened[0].HTMLURL, changes[0]["external_ref"])
	pushed := strings.Fields(github.git("rev-list", "main.."+branch))
	var recorded []string
	for _, sha := range changes[0]["commit_shas"].([]any) {
		recorded = append(recorded, sha.(string))
	}
	assert.ElementsMatch(t, pushed, recorded)

	workItem = cp.call(http.MethodGet, "/v1/work-items/"+id(workItem), nil)
	assert.Equal(t, "in_review", workItem["status"])

	if s.record && !t.Failed() {
		record(t, events, id(session), criterion)
	}
}

// connectRepository connects the GitHub App's installation, as a person does
// in the browser, and adds its repository to the Project as a Source.
func connectRepository(t *testing.T, cp *controlPlane, project string) string {
	t.Helper()
	install := cp.call(http.MethodPost, "/v1/connections/installations", obj{"provider": "github"})
	page, err := url.Parse(str(t, install, "url"))
	require.NoError(t, err)
	connection := cp.call(http.MethodPost, "/v1/connections/installations/complete", obj{
		"provider":        "github",
		"state":           page.Query().Get("state"),
		"code":            "code",
		"installation_id": strconv.Itoa(gitHubInstallation),
	})
	return id(cp.call(http.MethodPost, "/v1/projects/"+project+"/sources",
		obj{"connection_id": id(connection), "external_repository_id": strconv.Itoa(gitHubRepository)}))
}

func createAgent(t *testing.T, cp *controlPlane, team, project, model, harness string) string {
	t.Helper()
	agent := cp.call(http.MethodPost, "/v1/teams/"+team+"/agents", obj{"display_name": "Crafter"})
	if inner, ok := agent["agent"].(obj); ok {
		agent = inner
	}
	cp.call(http.MethodPatch, "/v1/agents/"+id(agent), obj{
		"harness":          harness,
		"model":            model,
		"model_credential": "e2e",
		"tools":            []string{"get_work_item", "update_plan", "propose_criterion_met", "open_pull_request"},
		"max_turns":        40,
	})
	cp.call(http.MethodPost, "/v1/grants", obj{"principal_id": id(agent), "resource_id": project, "role": "member"})
	return id(agent)
}

// modelCredential returns the Agent's model, and the worker's credential for it.
func (s sessionSettings) modelCredential(t *testing.T, criterion string) (string, obj) {
	t.Helper()
	if s.model != "" {
		credential := obj{"base_url": s.modelBaseURL, "key_file": s.modelKeyFile}
		if strings.HasPrefix(s.model, "anthropic/") {
			credential["header"] = "x-api-key"
		}
		return s.model, credential
	}
	const key = "model-key-only-on-the-worker"
	keyFile := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(keyFile, []byte(key), 0o600))
	if s.harness == "claude-code" {
		return "anthropic/claude-sonnet-4-6", obj{"base_url": replayModel(t, key, criterion, true).URL, "key_file": keyFile, "header": "x-api-key"}
	}
	return "e2e/recorded", obj{"base_url": replayModel(t, key, criterion, false).URL, "key_file": keyFile}
}

// startWorker runs `ivaldi worker` on this machine until the test ends, and
// returns once it is ready for Sessions.
func startWorker(t *testing.T, s sessionSettings, controlPlaneURL, enrolmentToken string, credential obj) {
	t.Helper()
	dir := t.TempDir()
	sandbox := obj{}
	if s.exedevTokenFile != "" {
		sandbox["exedev"] = obj{"api_token_file": s.exedevTokenFile}
	}
	if s.boxdKeyFile != "" {
		sandbox["boxd"] = obj{"api_key_file": s.boxdKeyFile}
	}
	config, err := yaml.Marshal(obj{
		"logging": obj{"level": "debug", "format": "text"},
		"worker": obj{
			"control_plane_url":   controlPlaneURL,
			"mcp_url":             s.mcpURL,
			"allow_insecure_http": true, // everything is on this machine
			"ca_file":             filepath.Join(s.gitHubTLSDir, "ca.crt"),
			"state_file":          filepath.Join(dir, "state.json"),
			"health_host":         "127.0.0.1",
			"health_port":         workerHealthPort,
			"model_credentials":   obj{"e2e": credential},
			"sandbox":             sandbox,
		},
	})
	require.NoError(t, err)
	configFile, logFile := filepath.Join(dir, "worker.yml"), filepath.Join(dir, "worker.log")
	require.NoError(t, os.WriteFile(configFile, config, 0o600))
	log, err := os.Create(logFile)
	require.NoError(t, err)

	worker := exec.Command(s.workerBinary, "worker", "--config", configFile)
	worker.Env = append(os.Environ(), "IVALDI_WORKER_ENROLMENT_TOKEN="+enrolmentToken)
	worker.Stdout, worker.Stderr = log, log
	require.NoError(t, worker.Start())
	t.Cleanup(func() {
		// Stopping it also deletes the sandbox of a Session that still runs.
		_ = worker.Process.Signal(syscall.SIGTERM)
		assert.NoError(t, worker.Wait(), "the worker stops cleanly")
		_ = log.Close()
		if t.Failed() {
			lines, _ := os.ReadFile(logFile)
			t.Logf("the worker's log:\n%s", lines)
		}
	})
	eventually(t, time.Minute, func() (bool, string) {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", workerHealthPort))
		if err != nil {
			return false, "the worker is not up: " + err.Error()
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusNoContent, "the worker is not ready"
	})
}

// sessionEvent is an entry of a Session's log, with the fields the test reads.
type sessionEvent struct {
	Sequence int    `json:"sequence"`
	Kind     string `json:"kind"`
	Body     struct {
		Text   string          `json:"text"`
		Tool   string          `json:"tool"`
		Input  json.RawMessage `json:"input"`
		Output string          `json:"output"`
	} `json:"body"`
}

// sessionEvents reads the Session's whole log, a page at a time.
func sessionEvents(t *testing.T, cp *controlPlane, session string) []sessionEvent {
	t.Helper()
	var events []sessionEvent
	for {
		after := 0
		if len(events) > 0 {
			after = events[len(events)-1].Sequence
		}
		raw, err := json.Marshal(cp.list(fmt.Sprintf("/v1/sessions/%s/events?limit=100&after=%d", session, after)))
		require.NoError(t, err)
		var page []sessionEvent
		require.NoError(t, json.Unmarshal(raw, &page))
		if len(page) == 0 {
			return events
		}
		events = append(events, page...)
	}
}
