package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

var errLocalAddress = errors.New("the host resolves to a loopback or link-local address")

// dialPublic refuses addresses that lead back to the worker's own machine or
// to a cloud metadata service. It checks the address being dialed, so a
// host's DNS cannot change in between. Private networks are allowed, since an
// operator may list an internal registry.
func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		return checkAddress(address)
	}}
	return dialer.DialContext(ctx, network, address)
}

func checkAddress(address string) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := at.Addr().Unmap()
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
		return errLocalAddress
	}
	return nil
}

func normalHost(host string) string { return strings.ToLower(strings.TrimSuffix(host, ".")) }

// fullName is what to dial for a normalized host. The trailing dot keeps the
// worker's DNS search domains from leading to a host that is not listed, which
// Kubernetes would otherwise try first.
func fullName(host string) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	return host + "."
}

// connect joins the sandbox to an egress host. TLS stays between the two.
func (s *session) connect(rw http.ResponseWriter, r *http.Request) {
	httplog.Annotate(r.Context(), logging.F("host", r.Host))
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" || !s.egress[normalHost(host)] {
		http.Error(rw, "the Sandbox Profile's egress list does not allow "+r.Host+" (only port 443 of a listed host)", http.StatusForbidden)
		return
	}
	upstream, err := s.dial(r.Context(), "tcp", net.JoinHostPort(fullName(normalHost(host)), port))
	if err != nil {
		httplog.Annotate(r.Context(), logging.F("error", err))
		http.Error(rw, "the worker's proxy could not reach "+r.Host, http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	client, buffered, err := http.NewResponseController(rw).Hijack()
	if err != nil {
		httplog.Annotate(r.Context(), logging.F("error", err))
		http.Error(rw, "the connection cannot be tunnelled", http.StatusInternalServerError)
		return
	}
	defer client.Close()
	closeBoth := func() { _ = client.Close(); _ = upstream.Close() }
	defer context.AfterFunc(r.Context(), closeBoth)()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	var copies sync.WaitGroup
	copies.Go(func() { relay(upstream, buffered, closeBoth) })
	copies.Go(func() { relay(client, upstream, closeBoth) })
	copies.Wait()
}

// relay copies until src ends, then ends dst's side too, leaving the other
// direction open. On an error neither side is of use.
func relay(dst net.Conn, src io.Reader, abort func()) {
	_, err := io.Copy(dst, src)
	if half, ok := dst.(interface{ CloseWrite() error }); err == nil && ok {
		err = half.CloseWrite()
	}
	if err != nil {
		abort()
	}
}
