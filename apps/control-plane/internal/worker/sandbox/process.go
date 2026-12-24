package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

func (id ProcessID) dir() string { return "/tmp/ivaldi-" + string(id) }

// Start detaches the command and all three standard streams from SSH. Write
// the completion marker only after the process has closed its output.
func (m *Machine) Start(ctx context.Context, cmd Command) (ProcessID, error) {
	script, err := cmd.script()
	if err != nil {
		return "", err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	id := ProcessID(hex.EncodeToString(token[:]))
	dir := id.dir()
	child := "sh -c " + quote(script) + "; echo $? > " + dir + "/done"
	// Only the log directory is private: the command keeps the login's umask.
	launch := "mask=$(umask); umask 077; mkdir " + dir + " && : > " + dir + "/log || exit 1\numask $mask\n" +
		"nohup setsid sh -c " + quote(child) + " </dev/null >>" + dir + "/log 2>&1 &"
	result, err := m.run(ctx, launch, nil)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("start sandbox process: exit %d", result.ExitCode)
	}
	return id, nil
}

// ExitCode reads the completion marker. Reading it again is harmless, so a
// connection dropped meanwhile is retried once it is back.
func (m *Machine) ExitCode(ctx context.Context, id ProcessID) (int, error) {
	if !id.valid() {
		return 0, errors.New("invalid sandbox process")
	}
	for attempt := 0; ; attempt++ {
		result, err := m.run(ctx, "cat "+id.dir()+"/done", nil)
		if err == nil {
			code, err := strconv.Atoi(strings.TrimSpace(string(result.Stdout)))
			if err != nil {
				return 0, errors.New("the sandbox process has not ended")
			}
			return code, nil
		}
		if ctx.Err() != nil || attempt == 4 {
			return 0, fmt.Errorf("read a sandbox process's exit code: %w", err)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (id ProcessID) valid() bool {
	_, err := hex.DecodeString(string(id))
	return err == nil && len(id) == 32
}

// Follow starts at a zero-based byte offset. Bytes count as consumed only
// once the reader accepts them, including across an interrupted SSH channel.
func (m *Machine) Follow(ctx context.Context, id ProcessID, offset int64) (io.ReadCloser, error) {
	if !id.valid() || offset < 0 {
		return nil, errors.New("invalid sandbox process or offset")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	stop := context.AfterFunc(m.ctx, cancel)
	unblock := context.AfterFunc(life, func() { _ = writer.CloseWithError(life.Err()) })
	go func() {
		defer cancel()
		defer stop()
		defer unblock()
		_ = writer.CloseWithError(m.follow(life, id, offset, writer))
	}()
	return &logReader{reader, cancel}, nil
}

type logReader struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (r *logReader) Close() error { r.cancel(); return r.PipeReader.Close() }

func (m *Machine) follow(ctx context.Context, id ProcessID, offset int64, out io.Writer) error {
	for {
		client, err := m.connection(ctx)
		if err != nil {
			return err
		}
		// Check completion before taking the snapshot. If the process exits
		// during the read, the next snapshot collects its remaining bytes.
		dir := id.dir()
		script := "cd " + dir + " || exit 1; state=2; test ! -f done || state=0; " +
			"tail -c +" + strconv.FormatUint(uint64(offset)+1, 10) + " log || exit 1; exit $state"
		n, err := snapshot(ctx, client, script, out)
		offset += n
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return nil
		}
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			if exit.ExitStatus() != 2 {
				return fmt.Errorf("follow sandbox log: %w", err)
			}
		} else {
			// A lost transport has no exit status. An explicit channel
			// or command refusal on a live transport is final.
			var denied *ssh.OpenChannelError
			if errors.As(err, &denied) || errors.Is(err, errLogCommand) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type logWriter struct {
	io.Writer
	n int64
}

func (w *logWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.n += int64(n)
	return n, err
}

var errLogCommand = errors.New("cannot start sandbox log command")

func snapshot(ctx context.Context, client *sshConn, script string, out io.Writer) (int64, error) {
	session, err := openSession(ctx, client)
	if err != nil {
		return 0, err
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	written := &logWriter{Writer: out}
	session.Stdout = written
	if err := session.Start(script); err != nil {
		// The SSH library returns an untyped error when the peer explicitly
		// declines exec. Retry only a transport interruption at this stage.
		var network net.Error
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) || errors.As(err, &network) {
			return 0, err
		}
		return 0, fmt.Errorf("%w: %w", errLogCommand, err)
	}
	err = session.Wait()
	return written.n, err
}
