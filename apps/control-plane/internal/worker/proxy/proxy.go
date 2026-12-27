// Package proxy is a Session sandbox's way out. The sandbox holds no
// credentials: it reaches the model, Git and Ivaldi through paths here, which
// add them, and the Sandbox Profile's egress hosts through CONNECT.
package proxy

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Paths the harness and Git are configured with.
const (
	ModelPath = "/model/"
	GitPath   = "/git/" // followed by a Source's ID and a slash
	MCPPath   = "/ivaldi/mcp"
)

// Proxy makes the handler for each Session's tunnel.
type Proxy interface {
	// Session's error matches config.ErrModelCredential when the worker
	// cannot use the credential that the Session's Agent names.
	Session(Session) (http.Handler, error)
}

// Session is what a handler serves. Every request on its tunnel belongs to it.
type Session struct {
	Spec w.ClaimedSession
	// Credentials returns the current ones; they rotate while it runs.
	Credentials func() w.SessionCredentials
	// Mask hides the model key in the Session's logs and events.
	Mask func(secrets ...string)
	// Logger must mask what Mask is given, and name the Session.
	Logger logging.Logger
}

// ModelKeys has the keys of model credentials, which may change while a Session
// runs.
type ModelKeys interface {
	// Model's error matches config.ErrModelCredential.
	Model(name string) (config.ModelCredential, string, error)
	// Refused says that a model's provider refused a key.
	Refused()
}

type proxy struct {
	config    config.Worker
	keys      ModelKeys
	transport http.RoundTripper
	dial      dialFunc
	// How much of a refused push is read, and for how long.
	refusedBytes int64
	refusedTime  time.Duration
}

// New returns a Proxy. The transport carries every request but CONNECT, so
// it must trust worker.ca_file for a gateway with a private certificate.
func New(cfg config.Worker, keys ModelKeys, transport http.RoundTripper) Proxy {
	return &proxy{config: cfg, keys: keys, transport: transport, dial: dialPublic,
		refusedBytes: maxRefusedBytes, refusedTime: maxRefusedTime}
}

type session struct {
	*proxy
	Session
	mcp      *url.URL
	remotes  map[string]*url.URL
	branches string // the ref prefix it may push to
	egress   map[string]bool

	mu     sync.Mutex
	masked map[string]bool // the model keys that Mask was given
}

func (p *proxy) Session(in Session) (http.Handler, error) {
	s := &session{
		proxy:    p,
		Session:  in,
		branches: "refs/heads/ivaldi/" + in.Spec.ID + "/",
		remotes:  make(map[string]*url.URL),
		egress:   make(map[string]bool),
		masked:   make(map[string]bool),
	}
	// A Session that cannot reach its model is not worth a sandbox.
	if _, _, err := s.model(); err != nil {
		return nil, err
	}
	var err error
	if s.mcp, err = url.Parse(p.config.MCPEndpoint()); err != nil {
		return nil, fmt.Errorf("MCP URL: %w", err)
	}
	for _, source := range in.Spec.Sources {
		remote, err := url.Parse(source.CloneURL)
		if err != nil || remote.Scheme != "https" || remote.Host == "" {
			return nil, fmt.Errorf("Source %s needs an https clone URL", source.ID)
		}
		remote.User, remote.RawQuery, remote.Fragment = nil, "", ""
		s.remotes[source.ID] = remote
	}
	for _, host := range in.Spec.Profile.Egress {
		s.egress[normalHost(host)] = true
	}
	return httplog.Middleware(in.Logger)(s), nil
}

// model returns where the model is and what adds its key to a request. It looks
// the key up again each time, so that a replaced key needs no new Session.
func (s *session) model() (*url.URL, func(http.Header), error) {
	credential, key, err := s.keys.Model(s.Spec.ModelCredential)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	if !s.masked[key] {
		s.Mask(key)
		s.masked[key] = true
	}
	s.mu.Unlock()
	base, err := url.Parse(credential.BaseURL)
	if err != nil {
		return nil, nil, fmt.Errorf("model base URL: %w", err)
	}
	if base.Path == "" {
		// JoinPath makes a relative path of an empty one.
		base.Path = "/"
	}
	header, value := http.CanonicalHeaderKey(credential.Header), key
	if header == "" || header == "Authorization" {
		header, value = "Authorization", "Bearer "+key
	}
	return base, func(h http.Header) { h.Set(header, value) }, nil
}

func (s *session) forwardToModel(rw http.ResponseWriter, r *http.Request, path string) {
	base, authorize, err := s.model()
	if err != nil {
		httplog.Annotate(r.Context(), logging.F("error", err))
		http.Error(rw, "this worker no longer has the model's key", http.StatusBadGateway)
		return
	}
	target := base.JoinPath(path)
	target.RawQuery = r.URL.RawQuery
	s.forward(rw, r, target, authorize, func(status int) {
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			s.keys.Refused()
		}
	})
}

func (s *session) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	// The log's own request ID must not join the upstream's in the response.
	rw.Header().Del(httplog.RequestIDHeader)
	path := r.URL.EscapedPath()
	switch {
	case r.Method == http.MethodTrace:
		// An upstream answers TRACE with the headers it got, credential included.
		http.Error(rw, "TRACE is not allowed", http.StatusMethodNotAllowed)
	case r.Method == http.MethodConnect:
		s.connect(rw, r)
	case r.URL.IsAbs():
		http.Error(rw, "use CONNECT to reach another host", http.StatusForbidden)
	case climbs(r.URL.Path):
		http.Error(rw, "the path may not contain . or .. segments", http.StatusBadRequest)
	case strings.HasPrefix(path, ModelPath):
		s.forwardToModel(rw, r, strings.TrimPrefix(path, ModelPath))
	case strings.HasPrefix(path, GitPath):
		s.git(rw, r, strings.TrimPrefix(path, GitPath))
	case path == MCPPath:
		target := *s.mcp
		target.RawQuery = r.URL.RawQuery
		s.forward(rw, r, &target, func(h http.Header) { h.Set("Authorization", "Bearer "+s.Credentials().Token) }, nil)
	default:
		http.NotFound(rw, r)
	}
}

// climbs reports whether a decoded path could leave the prefix it is under.
func climbs(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool { return part == "." || part == ".." })
}

var errNoToken = errors.New("the Session has no token for this repository")
