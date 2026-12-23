package sandbox

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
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

func TestPinnedKeyOnReconnect(t *testing.T) {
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
	// Emulate just the forwarding request. The second connection presents
	// another host key and must fail before attempting user authentication.
	accept := func(host ssh.Signer) (*ssh.ServerConn, <-chan *ssh.Request, error) {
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
		server.AddHostKey(host)
		conn, _, requests, err := ssh.NewServerConn(raw, server)
		return conn, requests, err
	}
	require.NoError(t, listener.(*net.TCPListener).SetDeadline(time.Now().Add(4*time.Second)))
	conn, requests, err := accept(pin)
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
	require.NoError(t, conn.Close())
	_, _, err = accept(changed)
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
