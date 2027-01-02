// Package proxy is a Session sandbox's way out. The sandbox holds no
// credentials: it reaches the model, Git and Ivaldi through paths here, which
// add them, and the Sandbox Profile's egress hosts through CONNECT.
package proxy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/bedrock"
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
	// MayPush says whether the Session may push now.
	MayPush func() bool
	// Logger must mask what Mask is given, and name the Session.
	Logger logging.Logger
}

// ModelKeys has the keys of model credentials, which may change while a Session
// runs.
type ModelKeys interface {
	// Model's error matches config.ErrModelCredential.
	Model(name string) (config.ModelCredential, string, error)
	// Refused says that a model's provider refused a key, and returns what is
	// closed once the key has been looked for again.
	Refused() <-chan struct{}
}

type proxy struct {
	aws       bedrock.Providers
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
	// continued are the branches of the pull requests it continues, by Source.
	continued map[string]string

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

		continued: make(map[string]string),
		masked:    make(map[string]bool),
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
		s.continued[source.ID] = source.Branch
	}
	for _, host := range in.Spec.Profile.Egress {
		s.egress[normalHost(host)] = true
	}
	return httplog.Middleware(in.Logger)(s), nil
}

type modelAuth struct {
	credential config.ModelCredential
	key        string
}

// model looks up the key for each request so rotation needs no new Session.
func (s *session) model() (*url.URL, *modelAuth, error) {
	credential, key, err := s.keys.Model(s.Spec.ModelCredential)
	if err != nil {
		return nil, nil, err
	}
	if s.Spec.ClaudeSubscription || credential.Auth == config.ClaudeSubscription {
		if !s.Spec.ClaudeSubscription || credential.Auth != config.ClaudeSubscription ||
			credential.OwnerPrincipalID == "" || s.Spec.DelegatorPrincipalID != credential.OwnerPrincipalID ||
			s.Spec.Harness != "claude-code" || !strings.HasPrefix(s.Spec.Model, "anthropic/claude-") ||
			credential.BaseURL != config.AnthropicURL || credential.Header != "" {
			return nil, nil, fmt.Errorf("%w: no personal subscription for this Session", config.ErrModelCredential)
		}
	}
	s.mu.Lock()
	if key != "" && !s.masked[key] {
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
	provider, _, _ := strings.Cut(s.Spec.Model, "/")
	if (s.Spec.Harness == "claude-code" && credential.ClaudeProvider() != provider) || (credential.BedrockRegion() != "" && s.Spec.Harness != "claude-code") {
		return nil, nil, fmt.Errorf("%w: this credential cannot serve %s on %s", config.ErrModelCredential, provider, s.Spec.Harness)
	}
	return base, &modelAuth{credential, key}, nil
}

func (s *session) forwardToModel(rw http.ResponseWriter, r *http.Request, path string) {
	base, auth, err := s.model()
	if err != nil {
		httplog.Annotate(r.Context(), logging.F("error", err))
		http.Error(rw, "this worker no longer has the model's key", http.StatusBadGateway)
		return
	}
	if s.Spec.ClaudeSubscription {
		s.forwardSubscription(rw, r, path, auth.key)
		return
	}
	model := &modelTransport{session: s, base: base, auth: auth}
	if auth.credential.BedrockRegion() != "" {
		// Never turn the tunnel into a general-purpose AWS signer. Rebuild the
		// path from the claimed model and only forward native inference requests.
		_, id, _ := strings.Cut(s.Spec.Model, "/")
		decoded, err := url.PathUnescape(path)
		prefix := "model/" + id + "/"
		if err != nil || id == "" || strings.ContainsAny(id, "/?#") || r.Method != http.MethodPost || (decoded != prefix+"invoke" && decoded != prefix+"invoke-with-response-stream") || r.URL.RawQuery != "" {
			http.Error(rw, "only inference on the Session model is allowed", http.StatusForbidden)
			return
		}
		path = "model/" + url.PathEscape(id) + "/" + strings.TrimPrefix(decoded, prefix)
		if auth.credential.Auth == config.AWSIAM && (r.ContentLength < 0 || r.ContentLength > maxRepeatedBytes) {
			http.Error(rw, "Bedrock signing needs a known body size up to 32 MiB", http.StatusRequestEntityTooLarge)
			return
		}
	}
	if 0 <= r.ContentLength && r.ContentLength <= maxRepeatedBytes {
		if model.body, err = io.ReadAll(r.Body); err != nil {
			http.Error(rw, "the request ended early", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(model.body))
	}
	target := base.JoinPath(path)
	target.RawQuery = r.URL.RawQuery
	s.forward(rw, r, target, func(h http.Header) {
		if auth.credential.BedrockRegion() != "" {
			for name := range h {
				if !strings.EqualFold(name, "Content-Type") && !strings.EqualFold(name, "Accept") {
					delete(h, name)
				}
			}
		}
		if auth.credential.Auth != config.AWSIAM {
			auth.credential.Authorize(h, auth.key)
		}
	}, model)
}

// maxRepeatedBytes is the largest model request that is kept to be sent again.
const maxRepeatedBytes = 32 << 20

// modelTransport sends a request again, once, when the model's provider
// refused the key and its store has another one. A harness does not retry a
// refused key, so replacing one would otherwise fail the running Sessions.
type modelTransport struct {
	auth *modelAuth
	*session
	base *url.URL
	body []byte // nil when the request is not kept
}

func (m *modelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if m.auth.credential.Auth == config.AWSIAM {
		if err := m.aws.Sign(r, m.auth.credential, m.body, m.Mask); err != nil {
			if r.Body != nil {
				_ = r.Body.Close()
			}
			return nil, err
		}
		return m.transport.RoundTrip(r)
	}
	resp, err := m.transport.RoundTrip(r)
	if err != nil || (resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden) {
		return resp, err
	}
	select {
	case <-m.keys.Refused():
	case <-r.Context().Done():
		return resp, nil
	}
	base, auth, err := m.model()
	if err != nil || m.body == nil || *base != *m.base {
		return resp, nil
	}
	again := r.Clone(r.Context())
	dropCredentials(again.Header)
	again.Header.Del(m.auth.credential.Header)
	auth.credential.Authorize(again.Header, auth.key)
	if maps.EqualFunc(again.Header, r.Header, slices.Equal) {
		return resp, nil // it is still the same key
	}
	_ = resp.Body.Close()
	again.Body = io.NopCloser(bytes.NewReader(m.body))
	return m.transport.RoundTrip(again)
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
		s.forward(rw, r, &target, func(h http.Header) { h.Set("Authorization", "Bearer "+s.Credentials().Token) }, s.transport)
	default:
		http.NotFound(rw, r)
	}
}

// climbs reports whether a decoded path could leave the prefix it is under.
func climbs(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool { return part == "." || part == ".." })
}

var errNoToken = errors.New("the Session has no token for this repository")
