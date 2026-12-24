package exedev

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// TestAccount starts a VM in a real exe.dev account and deletes it again.
//
//	IVALDI_TEST_EXEDEV_TOKEN=… go test -v -timeout 20m -run TestAccount ./apps/control-plane/internal/worker/sandbox/exedev
//
// The network must allow direct SSH to vm.exe.xyz.
func TestAccount(t *testing.T) {
	token := os.Getenv("IVALDI_TEST_EXEDEV_TOKEN")
	if token == "" {
		t.Skip("IVALDI_TEST_EXEDEV_TOKEN is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	p, err := New(Config{Token: func() (string, error) { return token, nil }})
	require.NoError(t, err)
	session := fmt.Sprintf("test-%d", time.Now().Unix())
	base := cmp.Or(os.Getenv("IVALDI_TEST_SANDBOX_IMAGE"), "ghcr.io/ivaldibuild/ivaldi-sandbox-opencode:2.6.7")

	proxy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, session) })
	started := time.Now()
	machine, err := sandbox.Config{Provider: p}.Open(ctx, sandbox.Spec{
		SessionID: session,
		Profile:   workerapi.WorkerProfile{Base: base, CPUMillis: 1000, MemoryMiB: 2048},
	}, proxy)
	require.NoError(t, err)
	t.Logf("connected after %s", time.Since(started).Round(100*time.Millisecond))
	defer func() {
		require.NoError(t, machine.Close())
		vms, err := p.list(ctx)
		require.NoError(t, err)
		for _, v := range vms {
			require.NotEqual(t, session, v.session(), "the VM is still there")
		}
		var keys struct {
			Keys []struct {
				Name string `json:"name"`
			} `json:"ssh_keys"`
		}
		require.NoError(t, p.api.run(ctx, &keys, "ssh-key", "list"))
		for _, key := range keys.Keys {
			require.NotEqual(t, namePrefix+session, key.Name, "the SSH key is still there")
		}
	}()
	instances, err := p.List(ctx)
	require.NoError(t, err)
	require.Contains(t, instances, sandbox.Instance{ID: namePrefix + session, SessionID: session})

	shell := func(script string) string {
		t.Helper()
		result, err := machine.Exec(ctx, sandbox.Command{Args: []string{"bash", "-c", script}})
		require.NoError(t, err)
		return strings.TrimSpace(string(result.Stdout))
	}
	require.Equal(t, "sandbox", shell("id -un"))
	require.Equal(t, session, shell("curl -sS --noproxy '*' http://"+machine.ProxyAddr()))
	for _, direct := range []string{
		"curl -ksS --noproxy '*' -m 5 https://example.com",
		"curl -ksS --noproxy '*' -m 5 https://1.1.1.1",
		"timeout 5 bash -c '</dev/tcp/github.com/22'",
		"timeout 5 bash -c '</dev/tcp/140.82.121.4/22'",
	} {
		require.Equal(t, "blocked", shell("if "+direct+" >/dev/null 2>&1; then echo reached; else echo blocked; fi"), direct)
	}
}
