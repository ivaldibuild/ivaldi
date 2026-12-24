package sandbox

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type testProvider struct {
	endpoint Endpoint
	keys     []ssh.PublicKey
	ready    chan struct{}
	deleted  []string
}

func (p *testProvider) Create(_ context.Context, spec Spec, key ssh.PublicKey) (Endpoint, error) {
	p.keys = append(p.keys, key)
	if p.ready != nil {
		close(p.ready)
	}
	p.endpoint.SessionID = spec.SessionID
	p.endpoint.ID = spec.SessionID + "-vm"
	return p.endpoint, nil
}
func (p *testProvider) Delete(_ context.Context, id string) error {
	p.deleted = append(p.deleted, id)
	return nil
}
func (p *testProvider) List(context.Context) ([]Instance, error) { return nil, nil }
func (p *testProvider) Outbound() string                         { return workerapi.OutboundBlocked }

func TestMissingPinAndUniqueKeys(t *testing.T) {
	provider := &testProvider{}
	cfg := Config{Provider: provider}
	for _, session := range []string{"first", "second"} {
		_, err := cfg.Open(t.Context(), Spec{SessionID: session}, http.NotFoundHandler())
		require.ErrorIs(t, err, ErrHostKey)
	}
	require.Equal(t, []string{"first-vm", "second-vm"}, provider.deleted)
	require.Len(t, provider.keys, 2)
	for _, key := range provider.keys {
		require.Equal(t, ssh.KeyAlgoED25519, key.Type())
		require.NotImplements(t, (*ssh.Signer)(nil), key)
	}
	require.NotEqual(t, provider.keys[0].Marshal(), provider.keys[1].Marshal())
}

func hostSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	return signer
}

// certificate is one that a server can offer besides its plain host key.
func certificate(t *testing.T, key ssh.Signer) ssh.Signer {
	t.Helper()
	cert := &ssh.Certificate{Key: key.PublicKey(), CertType: ssh.HostCert, ValidBefore: ssh.CertTimeInfinity}
	require.NoError(t, cert.SignCert(rand.Reader, key))
	signer, err := ssh.NewCertSigner(cert, key)
	require.NoError(t, err)
	return signer
}

func TestSSHConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	pin, changed := hostSigner(t), hostSigner(t)
	provider := &testProvider{ready: make(chan struct{}), endpoint: Endpoint{Address: listener.Addr().String(), User: "test", HostKey: pin.PublicKey()}}
	type opened struct {
		machine *Machine
		err     error
	}
	result := make(chan opened, 1)
	go func() {
		m, err := (Config{Provider: provider, ReconnectTimeout: time.Second}).Open(ctx, Spec{SessionID: "one"}, http.NotFoundHandler())
		result <- opened{m, err}
	}()
	<-provider.ready
	accept := func(host ssh.Signer) (*ssh.ServerConn, <-chan ssh.NewChannel, <-chan *ssh.Request, error) {
		t.Helper()
		raw, err := listener.Accept()
		require.NoError(t, err)
		t.Cleanup(func() { _ = raw.Close() })
		require.NoError(t, raw.SetDeadline(time.Now().Add(4*time.Second)))
		server := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !bytes.Equal(key.Marshal(), provider.keys[0].Marshal()) {
				return nil, errors.New("unexpected login key")
			}
			return nil, nil
		}}
		server.AddHostKey(certificate(t, host))
		server.AddHostKey(host)
		return ssh.NewServerConn(raw, server)
	}
	require.NoError(t, listener.(*net.TCPListener).SetDeadline(time.Now().Add(4*time.Second)))
	conn, channels, requests, err := accept(pin)
	require.NoError(t, err)
	request := <-requests
	require.NotNil(t, request)
	require.Equal(t, "tcpip-forward", request.Type)
	var forward struct {
		Host string
		Port uint32
	}
	require.NoError(t, ssh.Unmarshal(request.Payload, &forward))
	require.Equal(t, "127.0.0.1", forward.Host)
	require.NoError(t, request.Reply(true, ssh.Marshal(struct{ Port uint32 }{18001})))
	r := <-result
	require.NoError(t, r.err)
	defer r.machine.Close()
	require.Equal(t, "127.0.0.1:18001", r.machine.ProxyAddr())

	m := r.machine
	process := ProcessID(strings.Repeat("a", 32))
	for _, tc := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"exec", func(ctx context.Context) error { _, err := m.Exec(ctx, Command{Args: []string{"true"}}); return err }},
		{"follow", func(ctx context.Context) error { return m.follow(ctx, process, 0, io.Discard) }},
	} {
		t.Run("cancel pending "+tc.name, func(t *testing.T) {
			life, stop := context.WithCancel(ctx)
			defer stop()
			done := make(chan error, 1)
			go func() { done <- tc.run(life) }()
			pending := <-channels
			require.NotNil(t, pending)
			stop()
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(time.Second):
				t.Fatal("operation blocked on SSH channel open")
			}
			// A delayed acceptance must close cleanly without an exec request.
			ch, commands, err := pending.Accept()
			require.NoError(t, err)
			defer ch.Close()
			select {
			case _, ok := <-commands:
				require.False(t, ok, "cancelled command reached peer")
			case <-time.After(time.Second):
				t.Fatal("late SSH session left open")
			}
		})
	}
	t.Run("refused log command", func(t *testing.T) {
		stream, err := m.Follow(ctx, process, 0)
		require.NoError(t, err)
		defer stream.Close()
		pending := <-channels
		require.NotNil(t, pending)
		ch, commands, err := pending.Accept()
		require.NoError(t, err)
		defer ch.Close()
		req := <-commands
		require.Equal(t, "exec", req.Type)
		require.NoError(t, req.Reply(false, nil))
		_, err = io.ReadAll(stream)
		require.ErrorIs(t, err, errLogCommand)
	})
	// The second connection presents another host key and must fail
	// before attempting user authentication.
	require.NoError(t, conn.Close())
	_, _, _, err = accept(changed)
	require.Error(t, err)
	select {
	case <-r.machine.Done():
	case <-ctx.Done():
		t.Fatal("failed to reject changed host key")
	}
	require.ErrorIs(t, r.machine.Err(), ErrHostKey)
	require.ErrorIs(t, r.machine.Err(), ErrLost)
	require.NoError(t, r.machine.Close())
	require.Equal(t, []string{"one-vm"}, provider.deleted)
}

func TestHandshakeDeadline(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	p := &testProvider{endpoint: Endpoint{Address: l.Addr().String(), User: "test", HostKey: hostSigner(t).PublicKey()}}
	cfg := Config{Provider: p, ReconnectTimeout: 100 * time.Millisecond}
	_, err = cfg.Open(t.Context(), Spec{SessionID: "slow"}, http.NotFoundHandler())
	require.ErrorIs(t, err, ErrLost)
	require.Equal(t, []string{"slow-vm"}, p.deleted)
}
