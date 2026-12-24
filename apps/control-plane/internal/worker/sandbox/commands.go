package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func (c Command) script() (string, error) {
	if len(c.Args) == 0 || c.Args[0] == "" {
		return "", errors.New("sandbox command needs a program")
	}
	var b strings.Builder
	if c.Dir != "" {
		b.WriteString("cd -- " + quote(c.Dir) + " && ")
	}
	b.WriteString("exec")
	for _, arg := range c.Args {
		b.WriteString(" " + quote(arg))
	}
	if strings.ContainsRune(b.String(), 0) {
		return "", errors.New("sandbox commands cannot contain NUL")
	}
	return b.String(), nil
}

// Exec returns the process exit code in Result. Transport failures are
// errors and are never retried, since the program may already have run.
func (m *Machine) Exec(ctx context.Context, cmd Command) (Result, error) {
	script, err := cmd.script()
	if err != nil {
		return Result{}, err
	}
	return m.run(ctx, script, nil)
}

// NewSession has no context parameter. Hand the result off on an
// unbuffered channel so cancellation leaves ownership of a late session
// with the opener, which closes only that session.
func openSession(ctx context.Context, client *sshConn) (*ssh.Session, error) {
	ctx, cancel := client.until(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		session *ssh.Session
		err     error
	}
	opened := make(chan result)
	go func() {
		session, err := client.NewSession()
		select {
		case opened <- result{session, err}:
		case <-ctx.Done():
			if session != nil {
				_ = session.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case r := <-opened:
		if err := context.Cause(ctx); err != nil {
			if r.session != nil {
				_ = r.session.Close()
			}
			return nil, err
		}
		return r.session, r.err
	}
}

func (m *Machine) run(ctx context.Context, script string, input []byte) (Result, error) {
	client, err := m.connection(ctx)
	if err != nil {
		return Result{}, err
	}
	session, err := openSession(ctx, client)
	if err != nil {
		return Result{}, err
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	session.Stdin = bytes.NewReader(input)
	done := make(chan error, 1)
	go func() { done <- session.Run(script) }()
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case err = <-done:
	}
	result := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		result.ExitCode = exit.ExitStatus()
		return result, nil
	}
	return result, err
}

// Dial can reach only the sandbox's loopback interface.
func (m *Machine) Dial(ctx context.Context, port int) (net.Conn, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid sandbox port")
	}
	client, err := m.connection(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := client.until(ctx)
	defer cancel()
	conn, err := client.DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil && ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return conn, err
}

func (m *Machine) WriteFile(ctx context.Context, path string, data []byte) error {
	if path == "" || strings.ContainsRune(path, 0) {
		return errors.New("invalid sandbox file path")
	}
	result, err := m.run(ctx, "umask 077; cat > "+quote(path), data)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("write sandbox file: exit %d", result.ExitCode)
	}
	return nil
}

func (m *Machine) ReadFile(ctx context.Context, path string) ([]byte, error) {
	result, err := m.Exec(ctx, Command{Args: []string{"cat", "--", path}})
	if err != nil {
		return nil, err
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("read sandbox file: exit %d", result.ExitCode)
	}
	return result.Stdout, nil
}
