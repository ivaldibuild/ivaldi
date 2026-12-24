//go:build local

package proxy

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
)

// The clients run beside the test, and each of their connections is dialed
// from inside the sandbox to the tunnel's port there.
func TestProxyThroughASandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	f := newFixture(t)
	m, err := (sandbox.Config{Provider: local.Provider{}}).Open(ctx, sandbox.Spec{SessionID: "proxy-test"}, f.handler)
	require.NoError(t, err)
	defer func() { require.NoError(t, m.Close()) }()

	result, err := m.Exec(ctx, sandbox.Command{Args: []string{"wget", "-qO-", "http://" + m.ProxyAddr() + "/ivaldi/mcp"}})
	require.NoError(t, err)
	require.Equal(t, "Bearer session-secret-0", string(result.Stdout), string(result.Stderr))

	_, rawPort, err := net.SplitHostPort(m.ProxyAddr())
	require.NoError(t, err)
	port, err := strconv.Atoi(rawPort)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				inside, err := m.Dial(ctx, port)
				if err != nil {
					return
				}
				defer inside.Close()
				go func() { _, _ = io.Copy(inside, client); _ = inside.Close() }()
				_, _ = io.Copy(client, inside)
			}()
		}
	}()
	f.exercise(t, "http://"+listener.Addr().String())
}
