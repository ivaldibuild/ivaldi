//go:build local

package sandbox_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
)

func TestLocalSandbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	provider := local.Provider{}
	sessionID := fmt.Sprintf("test-%d", time.Now().UnixNano())
	config := sandbox.Config{Provider: provider, ReconnectTimeout: 8 * time.Second}
	taken, ended := make(chan struct{}), make(chan struct{})
	proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				defer conn.Close()
				close(taken)
				<-r.Context().Done()
				close(ended)
			}
			return
		}
		_, _ = io.WriteString(w, sessionID+r.URL.Path)
	})
	m, err := config.Open(ctx, sandbox.Spec{SessionID: sessionID}, proxy)
	require.NoError(t, err)
	defer m.Close()
	instances, err := provider.List(ctx)
	require.NoError(t, err)
	var id string
	for _, inst := range instances {
		if inst.SessionID == sessionID {
			id = inst.ID
		}
	}
	require.NotEmpty(t, id)

	run := func(args ...string) sandbox.Result {
		t.Helper()
		result, err := m.Exec(ctx, sandbox.Command{Args: args, Dir: "/tmp"})
		require.NoError(t, err)
		return result
	}
	result := run("sh", "-c", "pwd; printf error >&2; exit 9")
	require.Equal(t, 9, result.ExitCode)
	require.Equal(t, "/tmp\n", string(result.Stdout))
	require.Equal(t, "error", string(result.Stderr))
	path := "/tmp/it's a file; $(false)"
	data := []byte{0, 1, 2, 10, 127, 255}
	require.NoError(t, m.WriteFile(ctx, path, data))
	got, err := m.ReadFile(ctx, path)
	require.NoError(t, err)
	require.Equal(t, data, got)
	_, err = m.ReadFile(ctx, "/missing")
	require.Error(t, err)

	addr := m.ProxyAddr()
	host, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	p, err := strconv.Atoi(port)
	require.NoError(t, err)
	checkForward := func() {
		t.Helper()
		conn, err := m.Dial(ctx, p)
		require.NoError(t, err)
		defer conn.Close()
		_, err = io.WriteString(conn, "GET /check HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
		require.NoError(t, err)
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		require.NoError(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, sessionID+"/check", string(body))
	}
	checkForward()

	process, err := m.Start(ctx, sandbox.Command{Args: []string{"sh", "-c", `printf 'skip:first'; while [ ! -e /tmp/continue ]; do sleep 0.1; done; printf ':second' >&2`}})
	require.NoError(t, err)
	stream, err := m.Follow(ctx, process, 5)
	require.NoError(t, err)
	defer stream.Close()
	first := make([]byte, 5)
	_, err = io.ReadFull(stream, first)
	require.NoError(t, err)
	require.Equal(t, "first", string(first))
	tunnel, err := m.Dial(ctx, p)
	require.NoError(t, err)
	defer tunnel.Close()
	_, err = io.WriteString(tunnel, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	require.NoError(t, err)
	wait := func(c <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal(what)
		}
	}
	wait(taken, "CONNECT did not take over its connection")
	m.DropTransport()
	wait(ended, "CONNECT outlived its SSH connection")
	require.Eventually(t, func() bool { return m.WriteFile(ctx, "/tmp/continue", nil) == nil }, 10*time.Second, 50*time.Millisecond)
	checkForward()
	require.Equal(t, addr, m.ProxyAddr())
	rest, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.Equal(t, ":second", string(rest))
	// A cancelled follow must release a blocked reader without stopping
	// the underlying process or taking down the shared transport.
	idle, err := m.Start(ctx, sandbox.Command{Args: []string{"sleep", "30"}})
	require.NoError(t, err)
	life, stop := context.WithCancel(ctx)
	waiting, err := m.Follow(life, idle, 0)
	require.NoError(t, err)
	stop()
	_, err = io.ReadAll(waiting)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, waiting.Close())
	checkForward()
	require.NoError(t, m.Close())
	_, err = m.Dial(ctx, p)
	require.Error(t, err)
	remaining, err := provider.List(ctx)
	require.NoError(t, err)
	require.NotContains(t, remaining, sandbox.Instance{ID: id, SessionID: sessionID})
}
