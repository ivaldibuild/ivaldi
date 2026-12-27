//go:build local

// Package local runs disposable OpenSSH containers for tests only. They
// share the host kernel and must never run untrusted Session workloads.
package local

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// Gitea's image is used only because it has both sshd and git.
	defaultImage = "gitea/gitea:1.24@sha256:918955f16b1e91732af6c449bb2db3a34271748dbed1ccfbae48f8a2fb5480b8"
	label        = "build.ivaldi.sandbox.session"
)

// ImageVariable names another image to use, such as the sandbox image that
// Ivaldi publishes.
const ImageVariable = "IVALDI_TEST_SANDBOX_IMAGE"

// Start the daemon with fresh keys and a non-root login. Only the public
// login key is passed to the container. The host key stays in the container.
const boot = `set -eu
id sandbox >/dev/null 2>&1 || adduser -D sandbox
passwd -d sandbox
mkdir -m 700 /home/sandbox/.ssh
printf '%s\n' "$1" > /home/sandbox/.ssh/authorized_keys
chown -R sandbox:sandbox /home/sandbox/.ssh
mkdir -p /run/sshd
ssh-keygen -q -t ed25519 -N '' -f /etc/ssh/host_key
exec /usr/sbin/sshd -D -e -f /dev/null -h /etc/ssh/host_key \
 -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no \
 -o AllowUsers=sandbox -o PermitRootLogin=no -o AllowTcpForwarding=yes \
 -o GatewayPorts=no -o PermitOpen=127.0.0.1:*
`

type Provider struct{}

var _ sandbox.Provider = Provider{}

func docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("docker %s: %w: %s", args[0], err, exit.Stderr)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// image is the Sandbox Profile's base, when the Session has one.
func image(spec sandbox.Spec) string {
	return cmp.Or(spec.Profile.Base, os.Getenv(ImageVariable), defaultImage)
}

func (p Provider) Create(ctx context.Context, spec sandbox.Spec, key ssh.PublicKey) (sandbox.Endpoint, error) {
	if spec.SessionID == "" || strings.ContainsAny(spec.SessionID, " \t\r\n") {
		return sandbox.Endpoint{}, errors.New("invalid Session label")
	}
	id, err := docker(ctx, "run", "--detach", "--publish", "127.0.0.1::22", "--label", label+"="+spec.SessionID, "--entrypoint", "/bin/sh", image(spec), "-c", boot, "sshd", string(ssh.MarshalAuthorizedKey(key)))
	if err != nil {
		return sandbox.Endpoint{}, err
	}
	ep, err := endpoint(ctx, id, spec.SessionID)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		return sandbox.Endpoint{}, errors.Join(err, p.Delete(cleanup, id))
	}
	return ep, nil
}

func endpoint(ctx context.Context, id, session string) (sandbox.Endpoint, error) {
	addr, err := docker(ctx, "port", id, "22/tcp")
	if err != nil {
		return sandbox.Endpoint{}, err
	}
	// Fetch the pin over the Docker control channel, never from the SSH peer.
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := docker(wait, "exec", id, "sh", "-c", "until test -s /etc/ssh/host_key.pub; do sleep 0.1; done; cat /etc/ssh/host_key.pub")
	if err != nil {
		return sandbox.Endpoint{}, err
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil {
		return sandbox.Endpoint{}, err
	}
	return sandbox.Endpoint{Instance: sandbox.Instance{ID: id, SessionID: session}, Address: addr, User: "sandbox", HostKey: key}, nil
}

func (Provider) List(ctx context.Context) ([]sandbox.Instance, error) {
	lines, err := docker(ctx, "ps", "-a", "--no-trunc", "--filter", "label="+label, "--format", `{{.ID}} {{.Label "`+label+`"}}`)
	if err != nil {
		return nil, err
	}
	var result []sandbox.Instance
	for line := range strings.SplitSeq(lines, "\n") {
		id, session, ok := strings.Cut(line, " ")
		if ok && session != "" {
			result = append(result, sandbox.Instance{ID: id, SessionID: session})
		}
	}
	return result, nil
}

// Outbound is open: the containers use Docker's default network.
func (Provider) Outbound() string { return workerapi.OutboundOpen }

func (p Provider) Delete(ctx context.Context, id string) error {
	// Only remove labelled machines, even when given an unrelated ID.
	instances, err := p.List(ctx)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if instance.ID == id {
			_, err = docker(ctx, "rm", "--force", "--volumes", id)
			return err
		}
	}
	return nil
}
