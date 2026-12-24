package credential

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
)

// NewTransport trusts the system's CAs and those in caFile. It adds no
// credential.
func NewTransport(caFile string) (http.RoundTripper, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile == "" {
		return transport, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read the CA file: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("the CA file %s holds no PEM certificate", caFile)
	}
	transport.TLSClientConfig.RootCAs = pool
	return transport, nil
}

// newHTTPClient follows no redirect: authTransport adds the credential to
// every request it sends, so a redirect would hand it to another server.
func newHTTPClient(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// authTransport adds the credential to every request, and notices when the
// control plane no longer accepts it.
type authTransport struct {
	next    http.RoundTripper
	manager *manager
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	token := t.manager.snapshot().WorkloadToken
	if token == "" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errors.New("the worker holds no credential")
	}
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	// A request sent just before a renewal may be refused after it. Only the
	// current credential's refusal counts.
	if resp.StatusCode == http.StatusUnauthorized && controlplane.IsProblem(resp) && t.manager.snapshot().WorkloadToken == token {
		t.manager.Invalidate(fmt.Sprintf("the control plane refused it on %s %s", req.Method, req.URL.Path))
	}
	return resp, nil
}
