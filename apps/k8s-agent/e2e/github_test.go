//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	gitHubInstallation = 11
	gitHubRepository   = 99
	repositoryName     = "acme/app"

	// installationToken is what the control plane calls the API with, and
	// sessionToken what a Session's Git requests carry. Each opens only that.
	installationToken = "ghs_installation"
	sessionToken      = "ghs_session"
)

// gitHub stands in for a GitHub Enterprise Server with one user, one App
// installation, and one repository. It serves what Ivaldi calls of the API,
// and Git over HTTPS. It accepts a push to any branch, so a refusal is Ivaldi's.
type gitHub struct {
	t    *testing.T
	port string
	dir  string // the bare repository

	mu           sync.Mutex
	pullRequests []pullRequest
}

type pullRequest struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Title   string `json:"title"`
	Head    ref    `json:"head"`
	Base    ref    `json:"base"`
}

type ref struct {
	Ref string `json:"ref"`
}

// startGitHub serves on every address, because the control plane reaches it
// from its container. tlsDir holds tls.crt and tls.key.
func startGitHub(t *testing.T, port, tlsDir string) *gitHub {
	t.Helper()
	g := &gitHub{t: t, port: port, dir: filepath.Join(t.TempDir(), filepath.FromSlash(repositoryName)+".git")}
	g.createRepository()

	server := &http.Server{Addr: ":" + port, Handler: g.handler()}
	served := make(chan error, 1)
	go func() {
		served <- server.ListenAndServeTLS(filepath.Join(tlsDir, "tls.crt"), filepath.Join(tlsDir, "tls.key"))
	}()
	t.Cleanup(func() {
		_ = server.Close()
		assert.ErrorIs(t, <-served, http.ErrServerClosed, "the stand-in GitHub")
	})
	return g
}

// createRepository makes a repository with one commit on main.
func (g *gitHub) createRepository() {
	g.t.Helper()
	require.NoError(g.t, os.MkdirAll(g.dir, 0o755))
	g.git("init", "--quiet", "--bare", "--initial-branch=main")
	g.git("config", "http.receivepack", "true")
	g.git("config", "uploadpack.allowFilter", "true")

	checkout := g.t.TempDir()
	require.NoError(g.t, os.WriteFile(filepath.Join(checkout, "README.md"), []byte("# App\n"), 0o644))
	g.git("--work-tree="+checkout, "add", "README.md")
	g.git("--work-tree="+checkout, "-c", "user.name=Ada", "-c", "user.email=ada@example.com", "commit", "--quiet", "--message=Start")
}

// git runs a command in the repository and returns its output.
func (g *gitHub) git(args ...string) string {
	g.t.Helper()
	out, err := g.tryGit(args...)
	require.NoError(g.t, err, "git %v: %s", args, out)
	return out
}

func (g *gitHub) tryGit(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"--git-dir=" + g.dir}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// branches maps each branch to its commit.
func (g *gitHub) branches() map[string]string {
	g.t.Helper()
	found := map[string]string{}
	for line := range strings.Lines(g.git("for-each-ref", "--format=%(refname) %(objectname)")) {
		name, commit, _ := strings.Cut(strings.TrimSpace(line), " ")
		found[strings.TrimPrefix(name, "refs/heads/")] = commit
	}
	return found
}

// opened returns the pull requests opened so far.
func (g *gitHub) opened() []pullRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.pullRequests)
}

func (g *gitHub) handler() http.Handler {
	mux := http.NewServeMux()

	// Connecting the installation, as the person who owns its account.
	mux.HandleFunc("POST /login/oauth/access_token", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, obj{"access_token": "ghu_person"})
	})
	mux.HandleFunc("GET /api/v3/user", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, obj{"id": 7})
	})
	mux.HandleFunc("GET /api/v3/user/installations", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, obj{"installations": []obj{
			{"id": gitHubInstallation, "app_id": 1, "account": obj{"id": 7, "login": "acme", "type": "User"}},
		}})
	})

	// A Session's token is the one limited to its repositories.
	mux.HandleFunc(fmt.Sprintf("POST /api/v3/app/installations/%d/access_tokens", gitHubInstallation), func(rw http.ResponseWriter, r *http.Request) {
		var asked struct {
			RepositoryIDs []int `json:"repository_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&asked); err != nil && err != io.EOF {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		token := installationToken
		if slices.Equal(asked.RepositoryIDs, []int{gitHubRepository}) {
			token = sessionToken
		}
		answer(rw, http.StatusCreated, obj{"token": token, "expires_at": time.Now().Add(50 * time.Minute).UTC().Format(time.RFC3339)})
	})

	repository := fmt.Sprintf("/api/v3/repositories/%d", gitHubRepository)
	mux.HandleFunc("GET "+repository, api(func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, obj{
			"id": gitHubRepository, "full_name": repositoryName, "default_branch": "main", "visibility": "private",
			// The worker, which clones it, runs on this machine.
			"clone_url": "https://127.0.0.1:" + g.port + "/" + repositoryName + ".git",
			"html_url":  "https://127.0.0.1:" + g.port + "/" + repositoryName,
		})
	}))
	mux.HandleFunc("GET "+repository+"/git/ref/heads/{branch...}", api(g.serveBranch))
	mux.HandleFunc("GET "+repository+"/compare/{range}", api(g.serveComparison))
	mux.HandleFunc("GET "+repository+"/pulls", api(func(rw http.ResponseWriter, r *http.Request) {
		_, head, _ := strings.Cut(r.URL.Query().Get("head"), ":")
		found := slices.DeleteFunc(g.opened(), func(p pullRequest) bool { return p.Head.Ref != head })
		answer(rw, http.StatusOK, append([]pullRequest{}, found...))
	}))
	mux.HandleFunc("POST "+repository+"/pulls", api(g.openPullRequest))

	mux.HandleFunc("/"+repositoryName+".git/", g.serveGit)
	return mux
}

// api requires the token that the control plane calls the API with.
func api(next http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+installationToken {
			http.Error(rw, "{}", http.StatusUnauthorized)
			return
		}
		next(rw, r)
	}
}

func (g *gitHub) serveBranch(rw http.ResponseWriter, r *http.Request) {
	commit, err := g.tryGit("rev-parse", "--verify", "--quiet", "refs/heads/"+r.PathValue("branch"))
	if err != nil {
		http.Error(rw, "{}", http.StatusNotFound)
		return
	}
	answer(rw, http.StatusOK, obj{"object": obj{"sha": commit}})
}

func (g *gitHub) serveComparison(rw http.ResponseWriter, r *http.Request) {
	base, head, _ := strings.Cut(r.PathValue("range"), "...")
	added, err := g.tryGit("rev-list", "--reverse", base+".."+head)
	if err != nil {
		http.Error(rw, "{}", http.StatusNotFound)
		return
	}
	commits := []obj{}
	for _, sha := range strings.Fields(added) {
		commits = append(commits, obj{"sha": sha})
	}
	answer(rw, http.StatusOK, obj{"behind_by": 0, "commits": commits})
}

func (g *gitHub) openPullRequest(rw http.ResponseWriter, r *http.Request) {
	var in struct{ Title, Head, Base string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	number := len(g.pullRequests) + 1
	opened := pullRequest{
		Number:  number,
		HTMLURL: fmt.Sprintf("https://127.0.0.1:%s/%s/pull/%d", g.port, repositoryName, number),
		Title:   in.Title,
		Head:    ref{in.Head},
		Base:    ref{in.Base},
	}
	g.pullRequests = append(g.pullRequests, opened)
	answer(rw, http.StatusCreated, opened)
}

// serveGit is Git's own smart HTTP server, behind a Session's token.
func (g *gitHub) serveGit(rw http.ResponseWriter, r *http.Request) {
	if _, password, _ := r.BasicAuth(); password != sessionToken {
		rw.Header().Set("WWW-Authenticate", "Basic")
		http.Error(rw, "a Session's token is required", http.StatusUnauthorized)
		return
	}
	git, err := exec.LookPath("git")
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	backend := &cgi.Handler{
		Path:   git,
		Args:   []string{"http-backend"},
		Env:    []string{"GIT_PROJECT_ROOT=" + strings.TrimSuffix(g.dir, "/"+repositoryName+".git"), "GIT_HTTP_EXPORT_ALL=1"},
		Logger: log.New(io.Discard, "", 0),
		Stderr: io.Discard,
	}
	backend.ServeHTTP(rw, r)
}

func answer(rw http.ResponseWriter, status int, body any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(body)
}
