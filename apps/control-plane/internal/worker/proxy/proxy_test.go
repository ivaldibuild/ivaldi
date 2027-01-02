package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	modelKey  = "model-key-secret"
	sessionID = "ses_1"
)

// fixture is a Session's proxy in front of a fake model API and gateway, a
// real Git server, and an egress host, all served by one TLS server.
type fixture struct {
	proxy   *proxy
	handler http.Handler
	logs    *loggingtest.Recorder
	release context.Context // ends when the model may finish its stream
	finish  context.CancelFunc
	tokens  atomic.Int32 // the generation of the Session's credentials
	git     string       // the Git server's repositories

	planning atomic.Bool // the Session's plan is not approved
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{logs: loggingtest.NewRecorder(), git: t.TempDir()}
	f.release, f.finish = context.WithCancel(t.Context())
	git(t, f.git, "init", "-q", "--bare", "app.git")
	git(t, filepath.Join(f.git, "app.git"), "config", "http.receivepack", "true")
	execPath, err := exec.Command("git", "--exec-path").Output()
	require.NoError(t, err)
	backend := &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + f.git, "GIT_HTTP_EXPORT_ALL=1"},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/llm/v1/messages", func(rw http.ResponseWriter, r *http.Request) {
		// Like a provider that answers before it has read the whole request.
		assert.NoError(t, http.NewResponseController(rw).EnableFullDuplex())
		rw.Header().Set("Content-Type", "text/event-stream")
		rw.Header().Set("Set-Cookie", "a=b")
		_, _ = fmt.Fprintf(rw, "key=%s auth=%q cookie=%q query=%s\n", r.Header.Get("X-Api-Key"), r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.URL.RawQuery)
		_ = http.NewResponseController(rw).Flush()
		<-f.release.Done()
		rest, _ := io.ReadAll(r.Body)
		_, _ = rw.Write(rest)
	})
	mux.HandleFunc("/mcp", func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(rw, r.Header.Get("Authorization"))
	})
	mux.HandleFunc("/app.git/", func(rw http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if user != "x-access-token" || password != fmt.Sprintf("git-secret-%d", f.tokens.Load()) {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		// net/http/cgi refuses chunked bodies, which Git servers accept.
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		backend.ServeHTTP(rw, r)
	})
	mux.HandleFunc("/package", func(rw http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(rw, "package for "+r.Host) })
	upstream := httptest.NewTLSServer(mux)
	t.Cleanup(upstream.Close)

	keyFile := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(keyFile, []byte(modelKey+"\n"), 0o600))
	cfg := config.Worker{
		ControlPlaneURL: upstream.URL,
		ModelCredentials: map[string]config.ModelCredential{
			"main": {BaseURL: upstream.URL + "/llm", Header: "x-api-key", KeyFile: keyFile},
		},
	}
	p := New(cfg, keys.New(keys.Options{Config: cfg}), upstream.Client().Transport).(*proxy)
	p.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		assert.Equal(t, "example.com.:443", address)
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	f.proxy = p
	masker := redact.NewMasker()
	f.handler, err = p.Session(Session{
		Spec: w.ClaimedSession{
			ID: sessionID, ModelCredential: "main",
			Sources: []w.CloneSource{{ID: "src_1", CloneURL: upstream.URL + "/app.git"}},
			Profile: w.WorkerProfile{Egress: []string{"Example.com"}},
		},
		MayPush: func() bool { return !f.planning.Load() },
		Credentials: func() w.SessionCredentials {
			n := f.tokens.Load()
			return w.SessionCredentials{
				Token: fmt.Sprintf("session-secret-%d", n),
				Git:   []w.GitCredential{{Sources: []string{"src_1"}, Token: fmt.Sprintf("git-secret-%d", n)}},
			}
		},
		Mask:   masker.Add,
		Logger: redact.NewMaskingLogger(f.logs, masker),
	})
	require.NoError(t, err)
	require.Equal(t, "****", masker.Mask(modelKey))
	return f
}

// command runs Git with none of the machine's configuration or proxies.
func command(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	}
	return cmd
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := command(dir, args...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func TestProxy(t *testing.T) {
	f := newFixture(t)
	server := httptest.NewServer(f.handler)
	defer server.Close()
	f.exercise(t, server.URL)
}

// exercise uses the proxy at base the way a sandbox does.
func (f *fixture) exercise(t *testing.T, base string) {
	direct := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{}}
	defer direct.CloseIdleConnections()
	get := func(path string) (int, string) {
		t.Helper()
		resp, err := direct.Get(base + path)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}

	t.Run("the model gets the worker's key and its answer streams", func(t *testing.T) {
		defer f.finish()
		prompt, sender := io.Pipe()
		defer sender.Close()
		req, err := http.NewRequest(http.MethodPost, base+"/model/v1/messages?beta=true", prompt)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer placeholder")
		req.Header.Set("X-Api-Key", "placeholder")
		req.Header.Set("Cookie", "c=d")
		resp, err := direct.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body := bufio.NewReader(resp.Body)
		first, err := body.ReadString('\n')
		require.NoError(t, err)
		assert.Equal(t, "key="+modelKey+` auth="" cookie="" query=beta=true`+"\n", first)
		assert.Empty(t, resp.Header.Get("Set-Cookie"))
		f.finish()
		_, err = io.WriteString(sender, "done")
		require.NoError(t, err)
		require.NoError(t, sender.Close())
		rest, err := io.ReadAll(body)
		require.NoError(t, err)
		assert.Equal(t, "done", string(rest))
	})

	t.Run("other paths are refused", func(t *testing.T) {
		for path, want := range map[string]int{
			"/": 404, "/other": 404, "/ivaldi/mcp/x": 404, "/model/%2e%2e/mcp": 400, "/model/a%2F..%2F..%2Fmcp": 400,
			"/git/src_2/info/refs?service=git-upload-pack": 404, "/git/src_1/HEAD": 403, "/git/src_1/info/refs": 403,
		} {
			status, _ := get(path)
			assert.Equal(t, want, status, path)
		}
	})

	t.Run("TRACE cannot reflect a credential", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodTrace, base+"/ivaldi/mcp", nil)
		require.NoError(t, err)
		resp, err := direct.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
	})

	t.Run("credentials follow their rotation", func(t *testing.T) {
		_, body := get("/ivaldi/mcp")
		assert.Equal(t, "Bearer session-secret-0", body)
		f.tokens.Add(1)
		_, body = get("/ivaldi/mcp")
		assert.Equal(t, "Bearer session-secret-1", body)
	})

	t.Run("Git pushes only to the Session's branches", func(t *testing.T) {
		dir := t.TempDir()
		git(t, dir, "init", "-q", "-b", "work", "repo")
		repo := filepath.Join(dir, "repo")
		// Larger than http.postBuffer, so that Git probes first and then
		// sends the pack in chunks.
		pack := make([]byte, 3<<20)
		random, err := os.Open("/dev/urandom")
		require.NoError(t, err)
		defer random.Close()
		_, err = io.ReadFull(random, pack)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(repo, "file"), pack, 0o600))
		git(t, repo, "add", ".")
		git(t, repo, "commit", "-qm", "change")
		git(t, repo, "remote", "add", "origin", base+"/git/src_1/")

		mine := "refs/heads/ivaldi/" + sessionID + "/work"
		for _, refs := range [][]string{{"HEAD:refs/heads/main"}, {"HEAD:refs/tags/v1"}, {"HEAD:" + mine, "HEAD:refs/heads/ivaldi/ses_10/work"}} {
			out, err := command(repo, append([]string{"push", "origin"}, refs...)...).CombinedOutput()
			require.Error(t, err)
			assert.Contains(t, string(out), "this Session may push only to ivaldi/ses_1/")
		}
		upstream := filepath.Join(f.git, "app.git")
		require.Empty(t, git(t, upstream, "for-each-ref"), "one refused ref refuses the whole push")

		f.planning.Store(true)
		out, err := command(repo, "push", "origin", "HEAD:"+mine).CombinedOutput()
		require.Error(t, err)
		assert.Contains(t, string(out), "before a person approves its plan")
		require.Empty(t, git(t, upstream, "for-each-ref"))
		f.planning.Store(false)

		git(t, repo, "push", "-q", "origin", "HEAD:"+mine)
		assert.Equal(t, git(t, repo, "rev-parse", "HEAD"), git(t, upstream, "rev-parse", mine))
		git(t, dir, "clone", "-q", "-b", strings.TrimPrefix(mine, "refs/heads/"), base+"/git/src_1/", "again")
		git(t, repo, "push", "-q", "origin", ":"+mine)
		assert.Empty(t, git(t, upstream, "for-each-ref"))
	})

	t.Run("CONNECT reaches only egress hosts", func(t *testing.T) {
		proxyURL, err := url.Parse(base)
		require.NoError(t, err)
		// httptest's certificate names example.com but has no public CA.
		transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
		resp, err := client.Get("https://example.com/package")
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, "package for example.com", string(body))
		for _, target := range []string{"https://example.org/", "https://sub.example.com/", "https://example.com:8443/", "https://127.0.0.1/"} {
			_, err := client.Get(target)
			assert.ErrorContains(t, err, "Forbidden", target)
		}
		resp, err = client.Get("http://example.com/package")
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "plain HTTP is not proxied")
	})

	logs := f.logs.String()
	assert.Contains(t, logs, sessionID)
	assert.Contains(t, logs, "example.org:443")
	assert.Contains(t, logs, "refs/heads/main")
	assert.NotContains(t, logs, "secret")
}

// A provider's base URL may have no path, as https://api.openai.com has none.
func TestModelBaseURLWithoutAPath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(rw, r.RequestURI)
	}))
	defer upstream.Close()
	keyFile := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(keyFile, []byte(modelKey), 0o600))
	cfg := config.Worker{
		ControlPlaneURL: upstream.URL,
		ModelCredentials: map[string]config.ModelCredential{
			"main": {BaseURL: upstream.URL, KeyFile: keyFile},
		},
	}
	p := New(cfg, keys.New(keys.Options{Config: cfg}), &http.Transport{})
	handler, err := p.Session(Session{
		Spec:   w.ClaimedSession{ID: sessionID, ModelCredential: "main"},
		Mask:   func(...string) {},
		Logger: loggingtest.NewRecorder(),
	})
	require.NoError(t, err)

	server := httptest.NewServer(handler)
	defer server.Close()
	resp, err := http.Post(server.URL+"/model/v1/messages?beta=true", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "/v1/messages?beta=true", string(body))
}

// replacedKeys hands out a new key once the first one is refused.
type replacedKeys struct {
	url     string
	refused atomic.Int32
}

func (k *replacedKeys) Model(string) (config.ModelCredential, string, error) {
	return config.ModelCredential{BaseURL: k.url}, fmt.Sprintf("model-key-%d", k.refused.Load()), nil
}
func (k *replacedKeys) Refused() <-chan struct{} {
	k.refused.CompareAndSwap(0, 1)
	done := make(chan struct{})
	close(done)
	return done
}

func TestARunningSessionUsesAReplacedModelKey(t *testing.T) {
	var got []string
	accepted := "Bearer model-key-1"
	upstream := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Header.Get("Authorization")+" "+string(body))
		if r.Header.Get("Authorization") != accepted {
			rw.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()
	var masked []string
	handler, err := New(config.Worker{ControlPlaneURL: upstream.URL}, &replacedKeys{url: upstream.URL}, &http.Transport{}).Session(Session{
		Spec:   w.ClaimedSession{ID: sessionID, ModelCredential: "main"},
		Mask:   func(secrets ...string) { masked = append(masked, secrets...) },
		Logger: loggingtest.NewRecorder(),
	})
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	defer server.Close()
	ask := func() int {
		resp, err := http.Post(server.URL+"/model/v1/messages", "application/json", strings.NewReader("{}"))
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, ask(), "the harness never sees that the old key was refused")
	assert.Equal(t, []string{"Bearer model-key-0 {}", "Bearer model-key-1 {}"}, got)
	assert.Equal(t, []string{"model-key-0", "model-key-1"}, masked)

	accepted, got = "another", nil
	assert.Equal(t, http.StatusUnauthorized, ask())
	assert.Len(t, got, 1, "the same key is not sent twice")
}

func TestRefusedPushIsLimited(t *testing.T) {
	f := newFixture(t)
	f.proxy.refusedBytes, f.proxy.refusedTime = 1<<10, 200*time.Millisecond
	server := httptest.NewServer(f.handler)
	defer server.Close()
	oid := strings.Repeat("a", 40)
	head := string(appendPacket(nil, oid+" "+oid+" refs/heads/main\x00report-status")) + "0000"
	// It announces more than it sends, as a stalled upload does.
	push := func(pack string, missing int) string {
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		require.NoError(t, err)
		defer conn.Close()
		require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
		_, err = fmt.Fprintf(conn, "POST /git/src_1/git-receive-pack HTTP/1.1\r\nHost: proxy\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s%s",
			len(head+pack)+missing, head, pack)
		require.NoError(t, err)
		answer, err := io.ReadAll(conn)
		assert.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the proxy must end the connection itself")
		return string(answer)
	}

	assert.Contains(t, push("PACK", 0), "ng refs/heads/main this Session may push only to")
	assert.Empty(t, push(strings.Repeat("x", 2<<10), 1), "too large")
	assert.Empty(t, push("PACK", 1), "too slow")
}

func TestSessionNeedsItsModelCredential(t *testing.T) {
	cfg := config.Worker{ModelCredentials: map[string]config.ModelCredential{"gone": {KeyFile: filepath.Join(t.TempDir(), "gone")}}}
	p := New(cfg, keys.New(keys.Options{Config: cfg}), nil)
	for _, name := range []string{"", "other", "gone"} {
		_, err := p.Session(Session{Spec: w.ClaimedSession{ModelCredential: name}})
		assert.ErrorIs(t, err, config.ErrModelCredential, name)
	}
}

func TestReadPushRefusesWhatItCannotCheck(t *testing.T) {
	oid := strings.Repeat("a", 40)
	packet := func(line string) string { return string(appendPacket(nil, line)) }
	command := packet(oid + " " + oid + " refs/heads/a\x00 report-status side-band-64k")
	pushed, err := readPush(strings.NewReader(packet("shallow "+oid) + command + packet(oid+" "+oid+" refs/heads/b\n") + "0000PACK"))
	require.NoError(t, err)
	assert.Equal(t, []string{"refs/heads/a", "refs/heads/b"}, pushed.refs)
	assert.True(t, pushed.has("report-status"))

	for name, body := range map[string]string{
		"empty": "", "no flush": command, "cut short": command[:20], "delimiter": command + "0001", "length": "zzzz",
		"signed push":        packet("push-cert\x00report-status") + "0000",
		"unknown line":       command + packet("anything") + "0000",
		"not under refs":     packet(oid+" "+oid+" HEAD") + "0000",
		"space in the ref":   packet(oid+" "+oid+" refs/heads/a refs/heads/b") + "0000",
		"newline in the ref": packet(oid+" "+oid+" refs/heads/a\nb") + "0000",
		"too many refs":      strings.Repeat(command, maxCommands/len(command)+1) + "0000",
	} {
		_, err := readPush(strings.NewReader(body))
		assert.ErrorIs(t, err, errPush, name)
	}
}

func TestMayPush(t *testing.T) {
	s := &session{branches: "refs/heads/ivaldi/ses_1/", continued: map[string]string{"src_2": "ivaldi/ses_0/fix"}}
	for ref, want := range map[string]bool{
		"refs/heads/ivaldi/ses_1/a":         true,
		"refs/heads/ivaldi/ses_1/a/b":       true,
		"refs/heads/ivaldi/ses_1/":          false,
		"refs/heads/ivaldi/ses_1":           false,
		"refs/heads/ivaldi/ses_1/../main":   false,
		"refs/heads/ivaldi/ses_1//a":        false,
		"refs/heads/IVALDI/ses_1/a":         false,
		"refs/tags/ivaldi/ses_1/a":          false,
		"refs/heads/main":                   false,
		"refs/x/refs/heads/ivaldi/ses_1/ab": false,
	} {
		assert.Equal(t, want, s.mayPush("src_1", ref), ref)
	}
	// The branch of the pull request it continues, in that repository only.
	assert.True(t, s.mayPush("src_2", "refs/heads/ivaldi/ses_0/fix"))
	assert.False(t, s.mayPush("src_2", "refs/heads/ivaldi/ses_0/fix2"))
	assert.False(t, s.mayPush("src_1", "refs/heads/ivaldi/ses_0/fix"))
}

func TestCheckAddress(t *testing.T) {
	for address, allowed := range map[string]bool{
		"140.82.112.3:443": true, "10.0.0.5:443": true, "[2606:4700::1]:443": true,
		"127.0.0.1:443": false, "[::1]:443": false, "[::ffff:127.0.0.1]:443": false, "0.0.0.0:443": false,
		"169.254.169.254:443": false, "[fe80::1%eth0]:443": false,
	} {
		assert.Equal(t, allowed, checkAddress(address) == nil, address)
	}
}
