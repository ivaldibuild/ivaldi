//go:build local

package boxd

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/boxd/boxdapi"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// TestSSHInSandboxImage runs what the provider sends to boxd in a container of
// Ivaldi's sandbox image, with a fake boxd in front of it.
func TestSSHInSandboxImage(t *testing.T) {
	image := os.Getenv(local.ImageVariable)
	if image == "" {
		t.Skip(local.ImageVariable + " is not set")
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	container := docker("run", "--detach", "--init", "--publish", "127.0.0.1::"+strconv.Itoa(sshPort), "--entrypoint", "sleep", image, "infinity")
	t.Cleanup(func() { docker("rm", "--force", container) })
	host, port, err := net.SplitHostPort(docker("port", container, strconv.Itoa(sshPort)))
	require.NoError(t, err)
	number, err := strconv.Atoi(port)
	require.NoError(t, err)

	fake := &fakeBoxd{
		port: &boxdapi.ExposePortResponse{Dns: host, PublicPort: uint32(number)},
		exec: func(command string) (string, string, int32) {
			var stdout, stderr bytes.Buffer
			cmd := exec.Command("docker", "exec", container, "sh", "-c", command)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			_ = cmd.Run()
			return stdout.String(), stderr.String(), int32(cmd.ProcessState.ExitCode())
		},
	}
	machines := sandbox.Config{Provider: fake.start(t), ReconnectTimeout: 10 * time.Second}

	// The second Session finds the first one's server, as in a snapshot.
	for _, session := range []string{"ses_1", "ses_2"} {
		func() {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			proxy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, session) })
			spec := sandbox.Spec{SessionID: session, Profile: workerapi.WorkerProfile{Base: "image"}}
			machine, err := machines.Open(ctx, spec, proxy)
			require.NoError(t, err)
			defer func() { require.NoError(t, machine.Close()) }()

			result, err := machine.Exec(ctx, sandbox.Command{Args: []string{"sh", "-c", "id -un; curl -sS http://" + machine.ProxyAddr()}})
			require.NoError(t, err)
			require.Equal(t, "sandbox\n"+session, string(result.Stdout), string(result.Stderr))
		}()
	}
}
