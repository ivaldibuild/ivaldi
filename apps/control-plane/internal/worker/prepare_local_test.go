//go:build local

package worker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cgi"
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

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/proxy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	testLease = 3 * time.Second
	gitSecret = "git-token-secret"
)

// sessionPlane is the control plane's half of one Session, with a lease, and
// the Git server its Sources are on.
type sessionPlane struct {
	*httptest.Server
	controlplane.Client // only Heartbeat is called
	repositories        string
	continued           string // the branch of app that the Session continues, if any
	maxDuration         string // of the Session, 5 minutes when empty

	mu       sync.Mutex
	renewed  time.Time
	lapsed   bool
	events   []w.WorkerEvent
	finished []w.FinishSession
	arrived  chan struct{}
}

func (p *sessionPlane) renew() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lapsed = p.lapsed || time.Since(p.renewed) > testLease
	p.renewed = time.Now()
}

func (p *sessionPlane) Heartbeat(_ context.Context, beat w.Heartbeat) (w.RunnerIntervals, error) {
	for _, id := range *beat.ActiveSessionIDs {
		if id == "ses_1" {
			p.renew()
		}
	}
	return w.RunnerIntervals{HeartbeatIntervalSeconds: 1}, nil
}

func hostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func newSessionPlane(t *testing.T) *sessionPlane {
	t.Helper()
	p := &sessionPlane{repositories: t.TempDir(), renewed: time.Now(), arrived: make(chan struct{}, 100)}
	for _, name := range []string{"app", "lib"} {
		seed := t.TempDir()
		hostGit(t, seed, "init", "-q", "-b", "main")
		require.NoError(t, os.WriteFile(filepath.Join(seed, "file"), []byte(name+" main\n"), 0o600))
		hostGit(t, seed, "add", ".")
		hostGit(t, seed, "commit", "-qm", "first")
		if name == "app" {
			hostGit(t, seed, "checkout", "-qb", "release/1")
			require.NoError(t, os.WriteFile(filepath.Join(seed, "file"), []byte("app release\n"), 0o600))
			hostGit(t, seed, "commit", "-qam", "release")
			hostGit(t, seed, "checkout", "-q", "main")
		}
		bare := filepath.Join(p.repositories, name+".git")
		hostGit(t, seed, "clone", "-q", "--bare", seed, bare)
		hostGit(t, bare, "config", "http.receivepack", "true")
		hostGit(t, bare, "config", "uploadpack.allowFilter", "true")
	}
	backend := &cgi.Handler{
		Path: filepath.Join(hostGit(t, p.repositories, "--exec-path"), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + p.repositories, "GIT_HTTP_EXPORT_ALL=1"},
	}
	answer := func(rw http.ResponseWriter, data any) {
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": data})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/worker/sessions/ses_1/credentials", func(rw http.ResponseWriter, _ *http.Request) {
		expiry := time.Now().Add(time.Hour)
		answer(rw, w.SessionCredentials{Token: "session-secret", ExpiresAt: expiry,
			Git: []w.GitCredential{{Sources: []string{"src_app", "src_lib"}, Token: gitSecret, ExpiresAt: expiry}}})
	})
	mux.HandleFunc("/v1/worker/sessions/ses_1/events", func(rw http.ResponseWriter, r *http.Request) {
		var batch w.EventBatch
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&batch))
		p.renew()
		p.mu.Lock()
		p.events = append(p.events, batch.Events...)
		p.mu.Unlock()
		p.arrived <- struct{}{}
		answer(rw, w.WorkerStatus{})
	})
	mux.HandleFunc("/v1/worker/sessions/ses_1/finish", func(rw http.ResponseWriter, r *http.Request) {
		var finish w.FinishSession
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&finish))
		p.renew()
		p.mu.Lock()
		p.finished = append(p.finished, finish)
		p.mu.Unlock()
		answer(rw, w.WorkerStatus{})
	})
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		if _, password, _ := r.BasicAuth(); password != gitSecret {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		// net/http/cgi refuses chunked bodies, which Git servers accept.
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		backend.ServeHTTP(rw, r)
	})
	p.Server = httptest.NewTLSServer(mux)
	t.Cleanup(p.Close)
	return p
}

// start runs a Session on two Sources beside the worker's heartbeats.
func (p *sessionPlane) start(t *testing.T, ctx context.Context, h Harness, baseRef string, setup ...string) (*Sessions, <-chan error) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(keyFile, []byte("model-key-secret"), 0o600))
	cfg := config.Worker{
		ControlPlaneURL:  p.URL,
		ModelCredentials: map[string]config.ModelCredential{"main": {BaseURL: p.URL, KeyFile: keyFile}},
	}
	workerKeys := keys.New(keys.Options{Config: cfg})
	proxies := proxy.New(cfg, workerKeys, p.Server.Client().Transport)
	sessions := NewSessions(SessionOptions{Client: Client{BaseURL: p.URL, HTTP: p.Server.Client()}, Logger: logging.Nop(), Max: 1})
	run := &Run{owner: sessions, stop: make(chan struct{}), seen: map[string]bool{}, spec: w.ClaimedSession{
		ID: "ses_1", AgentID: "prn_1", AgentName: "Builder", ModelCredential: "main", BaseRef: baseRef, Branch: "ivaldi/ses_1/fix",
		Sources: []w.CloneSource{
			{ID: "src_app", Path: "acme/app", CloneURL: p.URL + "/app.git", Branch: p.continued},
			{ID: "src_lib", Path: "acme/lib", CloneURL: p.URL + "/lib.git"},
		},
		Profile: w.WorkerProfile{Setup: setup, MaxDuration: cmp.Or(p.maxDuration, "5m")},
	}}
	sessions.active["ses_1"] = run
	k := New(Options{ControlPlane: p, Logger: logging.Nop(), Keys: workerKeys, Sessions: sessions}).(*worker)
	go k.heartbeats(ctx, make(chan time.Duration, 1))
	done := make(chan error, 1)
	go func() {
		done <- run.ExecuteInSandbox(ctx, h, sandbox.Config{Provider: local.Provider{}}, func(in Input) (http.Handler, error) {
			return proxies.Session(proxy.Session{Spec: in.Session, Credentials: in.Credentials, Mask: in.Mask, MayPush: in.MayPush, Logger: in.Logger})
		})
	}()
	return sessions, done
}

// bodies returns the setup events so far.
func (p *sessionPlane) bodies(t *testing.T) []map[string]any {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	var bodies []map[string]any
	for _, event := range p.events {
		require.NotContains(t, string(event.Body), "secret")
		if event.Kind != "setup" {
			continue
		}
		var body map[string]any
		require.NoError(t, json.Unmarshal(event.Body, &body))
		bodies = append(bodies, body)
	}
	return bodies
}

// sandboxScript is a harness that runs one script in the sandbox.
func sandboxScript(script string, output chan<- sandbox.Result) Harness {
	return harnessFunc(func(ctx context.Context, in Input) (string, error) {
		result, err := in.Sandbox.Exec(ctx, sandbox.Command{Args: []string{"sh", "-ec", script}, Dir: in.WorkDir})
		output <- result
		return "", err
	})
}

func TestSessionStartsInPreparedCheckouts(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	p := newSessionPlane(t)
	output := make(chan sandbox.Result, 1)
	h := sandboxScript(`
cat acme/app/file acme/lib/file setup
cd acme/app
git branch --show-current
git status --porcelain
echo changed > file
git commit -qam "fix: change it"
git push -q origin HEAD 2>&1
cd ../lib
echo unpushed > file
git commit -qam "fix: leave it to the worker"`, output)
	_, done := p.start(t, ctx, h, "release/1",
		"sleep 5", // longer than the lease
		`echo "proxy ${HTTPS_PROXY%:*}" > setup; umask >> setup`)
	require.NoError(t, <-done)
	result := <-output
	require.Zero(t, result.ExitCode, string(result.Stdout)+string(result.Stderr))
	require.Equal(t, "app release\nlib main\nproxy http://127.0.0.1\n0022\nivaldi/ses_1/fix\n", string(result.Stdout))
	require.Equal(t, []w.FinishSession{{Status: "succeeded"}}, p.finished)
	p.mu.Lock()
	lapsed := p.lapsed
	p.mu.Unlock()
	require.False(t, lapsed, "the lease lapsed during a quiet setup command")

	pushed := hostGit(t, filepath.Join(p.repositories, "app.git"), "log", "-2", "--format=%an <%ae> %s", "ivaldi/ses_1/fix")
	require.Equal(t, "Builder <prn_1@noreply.ivaldi.build> fix: change it\nt <t@example.com> release", pushed)

	saved := hostGit(t, filepath.Join(p.repositories, "lib.git"), "log", "-1", "--format=%s", "ivaldi/ses_1/fix")
	require.Equal(t, "fix: leave it to the worker", saved, "the worker pushes what the harness did not")

	bodies := p.bodies(t)
	require.Len(t, bodies, 12, "a start and an end for two clones, two checkouts and two setup commands")
	for i := range bodies {
		if i%2 == 0 {
			require.NotContains(t, bodies[i], "exit_code")
		} else {
			require.Equal(t, float64(0), bodies[i]["exit_code"])
			require.Equal(t, bodies[i-1]["command"], bodies[i]["command"])
		}
	}
	require.Equal(t, hostGit(t, filepath.Join(p.repositories, "app.git"), "rev-parse", "release/1"), bodies[5]["commit"])
	require.NotContains(t, bodies[5], "base_ref_missing")
	require.Equal(t, true, bodies[7]["base_ref_missing"])
	require.Equal(t, "HEAD", bodies[7]["base_ref"])
}

func TestSessionContinuesAPullRequest(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	p := newSessionPlane(t)
	p.continued = "release/1"
	output := make(chan sandbox.Result, 1)
	_, done := p.start(t, ctx, sandboxScript(`
cat acme/app/file acme/lib/file
git -C acme/app branch --show-current
git -C acme/lib branch --show-current
cd acme/app
echo more > file
git commit -qam "fix: more"`, output), "")
	require.NoError(t, <-done)
	result := <-output
	require.Equal(t, "app release\nlib main\nrelease/1\nivaldi/ses_1/fix\n", string(result.Stdout), string(result.Stderr))
	require.Equal(t, "fix: more\nrelease", hostGit(t, filepath.Join(p.repositories, "app.git"), "log", "-2", "--format=%s", "release/1"))
}

// committingRun commits when it is interrupted, as a command that was already
// running can.
type committingRun struct {
	calledFunc
	interrupted chan struct{}
}

func (r committingRun) Start(_ context.Context, in Input) (Running, error) {
	r.in = in
	return r, nil
}

func (r committingRun) Interrupt(context.Context) error { close(r.interrupted); return nil }

func TestSessionThatRunsOutOfTimeKeepsItsCommits(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	p := newSessionPlane(t)
	p.maxDuration = "15s"
	output := make(chan sandbox.Result, 1)
	h := committingRun{interrupted: make(chan struct{})}
	h.run = func(ctx context.Context, in Input) (string, error) {
		<-h.interrupted
		commit := sandboxScript(`cd acme/app; echo late > file; git commit -qam "fix: at the last moment"`, output)
		return commit.(harnessFunc)(ctx, in)
	}
	_, done := p.start(t, ctx, h, "")
	require.ErrorContains(t, <-done, "maximum duration")
	result := <-output
	require.Zero(t, result.ExitCode, string(result.Stderr))
	require.Equal(t, []w.FinishSession{{Status: "failed", Reason: "timed_out"}}, p.finished)
	saved := hostGit(t, filepath.Join(p.repositories, "app.git"), "log", "-1", "--format=%s", "ivaldi/ses_1/fix")
	require.Equal(t, "fix: at the last moment", saved)
}

func TestSessionFailsWhenItCannotBePrepared(t *testing.T) {
	for name, test := range map[string]struct {
		baseRef   string
		continued string
		setup     []string
		reason    string
		last      map[string]any
	}{
		"setup command": {
			setup:  []string{"echo installing; echo broken >&2; exit 7", "echo never"},
			reason: "setup_failed",
			last: map[string]any{"step": "setup", "command": "echo installing; echo broken >&2; exit 7",
				"exit_code": float64(7), "output": "installing\nbroken\n"},
		},
		"a pull request's branch is gone": {
			continued: "ivaldi/ses_0/gone",
			reason:    "clone_failed",
			last: map[string]any{"step": "checkout", "source": "src_app", "base_ref": "ivaldi/ses_0/gone",
				"error": "the branch ivaldi/ses_0/gone no longer exists"},
		},
		"unknown base ref": {
			baseRef: "nowhere",
			reason:  "clone_failed",
			last: map[string]any{"step": "checkout", "base_ref": "nowhere",
				"error": "nowhere is not a branch, tag or commit in any of the Session's Sources"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			p := newSessionPlane(t)
			p.continued = test.continued
			output := make(chan sandbox.Result, 1)
			h := sandboxScript("true", output)
			_, done := p.start(t, ctx, h, test.baseRef, test.setup...)
			require.NoError(t, <-done)
			require.Empty(t, output, "the harness must not start")
			require.Equal(t, []w.FinishSession{{Status: "failed", Reason: test.reason}}, p.finished)
			bodies := p.bodies(t)
			require.Equal(t, test.last, bodies[len(bodies)-1])
		})
	}
}

func TestStopInterruptsSetup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	p := newSessionPlane(t)
	sessions, done := p.start(t, ctx, sandboxScript("true", nil), "", "sleep 600")
	for running := false; !running; {
		select {
		case <-p.arrived:
			bodies := p.bodies(t)
			running = bodies[len(bodies)-1]["command"] == "sleep 600"
		case <-ctx.Done():
			t.Fatal("setup did not start")
		}
	}
	require.NoError(t, sessions.control(w.Message{ID: "stop", Type: "stop", Body: json.RawMessage(`{"session_id":"ses_1"}`)}))
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("stopping did not interrupt the setup command")
	}
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, p.finished)
}
