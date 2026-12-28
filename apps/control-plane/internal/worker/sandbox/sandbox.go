// Package sandbox manages a Session's machine and the SSH connection to it.
package sandbox

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Provider tags each new machine with the Session ID. Only the public key
// leaves the worker. List returns the provider's Ivaldi-tagged machines.
type Provider interface {
	Create(context.Context, Spec, ssh.PublicKey) (Endpoint, error)
	Delete(ctx context.Context, id string) error
	List(context.Context) ([]Instance, error)
	// Outbound is workerapi.OutboundBlocked when a sandbox reaches nothing
	// but the tunnel, and workerapi.OutboundOpen when it also has the internet.
	Outbound() string
}

type Spec struct {
	SessionID string
	Profile   workerapi.WorkerProfile
	// Waiting is how much longer than the Profile's maximum duration the
	// sandbox may be needed, while its Session waits for a person.
	Waiting time.Duration
}

type Instance struct {
	ID        string
	SessionID string
}

// Endpoint pins the host or provider proxy key obtained from the provider's
// authenticated API, independent of the network path used for SSH.
type Endpoint struct {
	Instance
	Address string // host:port
	User    string
	HostKey ssh.PublicKey
}

// Sandbox is the view given to the harness. ProxyAddr is a loopback address
// inside this sandbox and stays the same across reconnects.
type Sandbox interface {
	Exec(context.Context, Command) (Result, error)
	Start(context.Context, Command) (ProcessID, error)
	Follow(ctx context.Context, id ProcessID, offset int64) (io.ReadCloser, error)
	// ExitCode is the exit code of a process that Follow has read to its end.
	ExitCode(context.Context, ProcessID) (int, error)
	Dial(ctx context.Context, port int) (net.Conn, error)
	WriteFile(ctx context.Context, path string, data []byte) error
	ReadFile(ctx context.Context, path string) ([]byte, error)
	ProxyAddr() string
}

type Command struct {
	// Args includes the program. Use sh -c explicitly for shell syntax.
	Args []string
	Dir  string
}

type Result struct {
	Stdout, Stderr []byte
	ExitCode       int
}

// ProcessID names the detached command's private log directory.
type ProcessID string

// Config is shared by Sessions in one worker pool.
type Config struct {
	Provider         Provider
	ReconnectTimeout time.Duration // defaults to ten minutes
}

var (
	ErrLost    = errors.New("sandbox connection lost")
	ErrHostKey = errors.New("sandbox SSH host key missing or changed")
	// ErrKeyRefused is a provider that did not accept its key, or does not
	// let that key do what the worker asked.
	ErrKeyRefused = errors.New("the sandbox provider did not accept the key")
)

var _ Sandbox = (*Machine)(nil)
