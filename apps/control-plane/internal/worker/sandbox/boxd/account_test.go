package boxd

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
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/boxd/boxdapi"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// probe is left running in the machine that a snapshot is made of, where
// outbound traffic is open. It carries on in every machine started from the
// snapshot, noting each second whether it reached the internet.
const probe = `while :; do
if curl -ksS --noproxy '*' -m 2 -o /dev/null https://1.1.1.1 2>/dev/null; then r=reached; else r=blocked; fi
echo "$(hostname) $(date +%s.%N) $r" >>/tmp/probe.log; sleep 0.2; done`

// TestAccount starts machines in a real boxd account and deletes them again,
// with an image and with a snapshot of it. It takes a few minutes.
//
//	IVALDI_TEST_BOXD_API_KEY=… go test -v -timeout 20m -run TestAccount ./apps/control-plane/internal/worker/sandbox/boxd
//
// The network must allow direct TCP connections to boxd.
func TestAccount(t *testing.T) {
	key := os.Getenv("IVALDI_TEST_BOXD_API_KEY")
	if key == "" {
		t.Skip("IVALDI_TEST_BOXD_API_KEY is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	provider, err := New(Config{
		APIURL: os.Getenv("IVALDI_TEST_BOXD_API_URL"),
		Key:    func() (string, error) { return key, nil },
	})
	require.NoError(t, err)
	defer provider.Close()
	image := cmp.Or(os.Getenv("IVALDI_TEST_SANDBOX_IMAGE"), "ghcr.io/ivaldibuild/ivaldi-sandbox-opencode:2.6.7")
	run := fmt.Sprintf("test-%d", time.Now().Unix())

	t.Run("image", func(t *testing.T) { checkSandbox(ctx, t, provider, run+"-image", image) })
	t.Run("snapshot", func(t *testing.T) {
		snapshot := makeSnapshot(ctx, t, provider, run, image)
		checkSandbox(ctx, t, provider, run+"-snapshot", "snapshot:"+snapshot)
	})
}

// makeSnapshot saves a machine that has the image and an open network, as an
// operator would make one.
func makeSnapshot(ctx context.Context, t *testing.T, p *Provider, run, image string) string {
	t.Helper()
	name := "ivaldi-" + run
	deleteAfter := uint64(time.Hour.Seconds())
	created, err := p.api.CreateVm(ctx, &boxdapi.CreateVmRequest{
		Name: name, ImageRef: image, Isolated: true, RestartPolicy: "always", DeleteAfterSecs: &deleteAfter,
	})
	require.NoError(t, err)
	vm := created.GetVmId()
	t.Cleanup(func() {
		_, err := p.api.DestroyVm(context.WithoutCancel(ctx), &boxdapi.DestroyVmRequest{VmId: vm})
		require.NoError(t, err)
	})
	_, err = p.waitRunning(ctx, vm)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		_, err := p.exec(ctx, vm, "nohup setsid sh -c "+quote(probe)+" >/dev/null 2>&1 </dev/null &")
		return err == nil
	}, time.Minute, time.Second)
	require.Eventually(t, func() bool {
		log, err := p.exec(ctx, vm, "cat /tmp/probe.log")
		return err == nil && strings.Contains(log, "reached")
	}, time.Minute, time.Second, "the probe must reach the internet before the snapshot is made")

	_, err = p.api.CreateSnapshot(ctx, &boxdapi.CreateSnapshotRequest{Vm: vm, Name: name})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := p.api.DeleteSnapshot(context.WithoutCancel(ctx), &boxdapi.DeleteSnapshotRequest{Name: name})
		require.NoError(t, err)
	})
	require.Eventually(t, func() bool {
		result, err := p.api.GetSnapshot(ctx, &boxdapi.GetSnapshotRequest{Name: name})
		require.NotEqual(t, "failed", result.GetSnapshot().GetStatus(), result.GetSnapshot().GetFailureReason())
		return err == nil && result.GetSnapshot().GetStatus() == "ready"
	}, 5*time.Minute, time.Second)
	return name
}

func checkSandbox(ctx context.Context, t *testing.T, p *Provider, session, base string) {
	proxy := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, session) })
	started := time.Now()
	machine, err := sandbox.Config{Provider: p}.Open(ctx, sandbox.Spec{
		SessionID: session,
		Profile:   workerapi.WorkerProfile{Base: base, MaxDuration: "30m"},
	}, proxy)
	require.NoError(t, err)
	t.Logf("connected after %s", time.Since(started).Round(100*time.Millisecond))
	defer func() {
		require.NoError(t, machine.Close())
		instances, err := p.list(ctx, sessionLabel+"="+session)
		require.NoError(t, err)
		for _, instance := range instances {
			require.NotEqual(t, session, instance.SessionID, "the machine is still there")
		}
	}()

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
		"curl -sS --noproxy '*' -m 5 http://169.254.169.254/",
		// boxd's own way in, and what would reopen it.
		"timeout 5 bash -c '</dev/tcp/127.0.0.1/57073'",
		"sudo -n true",
		"printenv BOXD_IDENTITY",
	} {
		require.Equal(t, "blocked", shell("if "+direct+" >/dev/null 2>&1; then echo reached; else echo blocked; fi"), direct)
	}

	if log := shell("cat /tmp/probe.log 2>/dev/null"); log != "" {
		t.Logf("the probe's log, across the snapshot:\n%s", log)
	}
	// The SSH server must outlive the call that started it.
	time.Sleep(20 * time.Second)
	require.Equal(t, session, shell("curl -sS --noproxy '*' http://"+machine.ProxyAddr()))
}
