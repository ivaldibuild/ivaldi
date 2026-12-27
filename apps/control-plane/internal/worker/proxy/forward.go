package proxy

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// sandboxCredentials are headers a harness may fill with a placeholder. They
// are dropped, so only the proxy's credential goes on.
var sandboxCredentials = []string{"Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "Api-Key", "X-Goog-Api-Key"}

func dropCredentials(h http.Header) {
	for _, name := range sandboxCredentials {
		h.Del(name)
	}
}

// forward sends the request to target with the credential authorize adds,
// streaming both ways. Redirects go back to the sandbox: following one here
// could hand the credential to another host.
func (s *session) forward(rw http.ResponseWriter, r *http.Request, target *url.URL, authorize func(http.Header), transport http.RoundTripper) {
	// Otherwise net/http closes the request's body once the answer starts. When
	// the upstream answers early, that breaks the connection to it mid-answer.
	if err := http.NewResponseController(rw).EnableFullDuplex(); err != nil {
		httplog.Annotate(r.Context(), logging.F("error", err))
		http.Error(rw, "the connection cannot stream", http.StatusInternalServerError)
		return
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = target
			pr.Out.Host = ""
			dropCredentials(pr.Out.Header)
			authorize(pr.Out.Header)
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, r *http.Request, err error) {
			httplog.Annotate(r.Context(), logging.F("error", err))
			http.Error(rw, "the worker's proxy could not reach "+target.Host, http.StatusBadGateway)
		},
		ErrorLog: log.New(logWriter{s.Logger}, "", 0),
	}
	proxy.ServeHTTP(rw, r)
}

// logWriter sends what net/http logs through the Session's masking logger.
type logWriter struct{ logger logging.Logger }

func (l logWriter) Write(line []byte) (int, error) {
	l.logger.Debug(strings.TrimSpace(string(line)))
	return len(line), nil
}
