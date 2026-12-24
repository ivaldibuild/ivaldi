package sandbox

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Machine owns one Session's SSH transport. The connection loop alone holds
// the private key. Close waits for it to forget the key and delete the VM.
type Machine struct {
	ctx       context.Context
	cancel    context.CancelCauseFunc
	done      chan struct{}
	deleteErr error

	mu        sync.Mutex
	ready     chan struct{}
	client    *sshConn
	proxyAddr string
}

// Open binds the machine to ctx. The handler is specific to this Session
// and serves only connections accepted by the remote SSH forward.
func (c Config) Open(ctx context.Context, spec Spec, proxy http.Handler) (*Machine, error) {
	if c.Provider == nil || spec.SessionID == "" || proxy == nil {
		return nil, errors.New("sandbox requires a provider, Session and proxy handler")
	}
	if c.ReconnectTimeout <= 0 {
		c.ReconnectTimeout = 10 * time.Minute
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		clear(key)
		return nil, err
	}
	endpoint, err := c.Provider.Create(ctx, spec, signer.PublicKey())
	if err != nil {
		clear(key)
		return nil, fmt.Errorf("create sandbox: %w", err)
	}
	life, cancel := context.WithCancelCause(ctx)
	m := &Machine{ctx: life, cancel: cancel, done: make(chan struct{}), ready: make(chan struct{})}
	go func() {
		err := m.serve(endpoint, signer, proxy, c.ReconnectTimeout)
		clear(key)
		cancel(err)
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		m.deleteErr = c.Provider.Delete(cleanup, endpoint.ID)
		close(m.done)
	}()
	if _, err := m.connection(ctx); err != nil {
		return nil, errors.Join(err, m.Close())
	}
	return m, nil
}

func (m *Machine) ProxyAddr() string     { return m.proxyAddr }
func (m *Machine) Done() <-chan struct{} { return m.ctx.Done() }
func (m *Machine) Err() error            { return context.Cause(m.ctx) }

func (m *Machine) Close() error {
	m.cancel(context.Canceled)
	<-m.done
	return m.deleteErr
}

// sshConn is one SSH connection. A Machine replaces it when it drops.
type sshConn struct {
	*ssh.Client
	life context.Context
}

// until returns ctx, ending it when the connection drops too. The SSH library
// never answers a channel opened just as its connection drops.
func (c *sshConn) until(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(c.life, func() { cancel(net.ErrClosed) })
	return ctx, func() { stop(); cancel(nil) }
}

// Operations wait out an outage. Only Follow can replay a command safely.
func (m *Machine) connection(ctx context.Context) (*sshConn, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := m.Err(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		client, ready := m.client, m.ready
		m.mu.Unlock()
		if client != nil {
			return client, nil
		}
		select {
		case <-ready:
		case <-m.Done():
			return nil, m.Err()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// hostKeyAlgorithms makes a server prove that it holds the pinned key, rather
// than another key or a certificate that it also offers.
func hostKeyAlgorithms(key ssh.PublicKey) []string {
	if key.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{key.Type()}
}

func (m *Machine) serve(ep Endpoint, signer ssh.Signer, proxy http.Handler, timeout time.Duration) error {
	if ep.HostKey == nil {
		return ErrHostKey
	}
	if ep.Address == "" || ep.User == "" || ep.ID == "" {
		return errors.New("incomplete sandbox SSH endpoint")
	}
	check := ssh.FixedHostKey(ep.HostKey)
	config := &ssh.ClientConfig{
		User:              ep.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyAlgorithms: hostKeyAlgorithms(ep.HostKey),
		HostKeyCallback: func(host string, addr net.Addr, key ssh.PublicKey) error {
			if check(host, addr, key) != nil {
				return ErrHostKey
			}
			return nil
		},
	}
	address := "127.0.0.1:0"
	for {
		attempt, cancel := context.WithTimeout(m.ctx, timeout)
		client, forward, err := connect(attempt, ep.Address, config, address)
		cancel()
		if err != nil {
			return err
		}
		if m.proxyAddr == "" {
			address = forward.Addr().String()
			m.proxyAddr = address
		}
		// A dropped SSH connection closes the listener. Conversely, if serving
		// the forward fails, replace the whole connection to restore the tunnel.
		// Requests end with their connection. Closing the server does not reach
		// the ones that took theirs over, as CONNECT does.
		life, dropped := context.WithCancel(m.ctx)
		server := &http.Server{Handler: proxy, BaseContext: func(net.Listener) context.Context { return life }}
		go func() {
			_ = server.Serve(deadlineListener{forward})
			_ = client.Close()
		}()
		stop := context.AfterFunc(m.ctx, func() { _ = client.Close() })
		m.mu.Lock()
		m.client = &sshConn{client, life}
		close(m.ready)
		m.mu.Unlock()
		_ = client.Wait()
		dropped()
		stop()
		m.mu.Lock()
		m.client = nil
		m.ready = make(chan struct{})
		m.mu.Unlock()
		_ = server.Close()
		if err := m.Err(); err != nil {
			return err
		}
	}
}

func connect(ctx context.Context, addr string, config *ssh.ClientConfig, forward string) (*ssh.Client, net.Listener, error) {
	for delay := 100 * time.Millisecond; ; delay = min(delay*2, 5*time.Second) {
		attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
		client, listener, err := dialSSH(attempt, addr, config, forward)
		cancel()
		if err == nil {
			return client, listener, nil
		}
		if errors.Is(err, ErrHostKey) {
			return nil, nil, fmt.Errorf("%w: %w", ErrLost, err)
		}
		select {
		case <-ctx.Done():
			return nil, nil, fmt.Errorf("%w: %w", ErrLost, err)
		case <-time.After(delay):
		}
	}
}

// Bound the whole handshake including the remote forwarding request.
func dialSSH(ctx context.Context, addr string, config *ssh.ClientConfig, forward string) (*ssh.Client, net.Listener, error) {
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	conn, channels, requests, err := ssh.NewClientConn(raw, addr, config)
	if err != nil {
		_ = raw.Close()
		return nil, nil, err
	}
	client := ssh.NewClient(conn, channels, requests)
	listener, err := client.Listen("tcp", forward)
	if err != nil {
		_ = client.Close()
		return nil, nil, fmt.Errorf("open reverse tunnel: %w", err)
	}
	return client, listener, nil
}
