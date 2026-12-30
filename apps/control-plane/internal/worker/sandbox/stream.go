package sandbox

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"sync"
)

// Stream is a detached, line-oriented program. Its input, output and
// diagnostics survive losing SSH. Only stdout goes through Follow.
type Stream struct {
	sandbox Sandbox
	dir     string
	id      ProcessID
	mu      sync.Mutex
}

func StartStream(ctx context.Context, sb Sandbox, cmd Command) (*Stream, error) {
	dir := "/tmp/ivaldi-stream-" + rand.Text()
	if err := checked(ctx, sb, "umask 077; mkdir "+dir+" && : > "+dir+"/input && mkfifo "+dir+"/pipe"); err != nil {
		return nil, err
	}
	// The writer opens the pipe concurrently with the reader. Stop it when
	// the child exits, even when it never read its input.
	const launch = `d=$1; shift
exec 2>"$d/stderr"
tail -n +1 -s 0.05 -f "$d/input" >"$d/pipe" &
writer=$!
"$@" <"$d/pipe" &
child=$!
echo "$child" >"$d/pid"
wait "$child"
status=$?
kill "$writer" 2>/dev/null
exit "$status"`
	cmd.Args = append([]string{"sh", "-c", launch, "stream", dir}, cmd.Args...)
	id, err := sb.Start(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return &Stream{sandbox: sb, dir: dir, id: id}, nil
}

func checked(ctx context.Context, sb Sandbox, script string) error {
	r, err := sb.Exec(ctx, Command{Args: []string{"sh", "-c", script}})
	if err != nil {
		return err
	}
	if r.ExitCode != 0 {
		return fmt.Errorf("sandbox stream command exited %d: %s", r.ExitCode, r.Stderr)
	}
	return nil
}

// Send stages a whole line before appending. Never retry the append: a lost
// SSH reply cannot tell us whether the program already received the prompt.
func (s *Stream) Send(ctx context.Context, line []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.sandbox.WriteFile(ctx, s.dir+"/next", append(line, '\n')); err != nil {
		return err
	}
	return checked(ctx, s.sandbox, "cd "+s.dir+" && cat next >> input")
}

func (s *Stream) Follow(ctx context.Context, offset int64) (io.ReadCloser, error) {
	return s.sandbox.Follow(ctx, s.id, offset)
}

func (s *Stream) Stop(ctx context.Context) error {
	return checked(ctx, s.sandbox, "cd "+s.dir+` && kill "$(cat pid)"`)
}

func (s *Stream) ExitError(ctx context.Context) error {
	code, err := s.sandbox.ExitCode(ctx, s.id)
	if err != nil {
		return err
	}
	r, _ := s.sandbox.Exec(ctx, Command{Args: []string{"tail", "-c", "2048", s.dir + "/stderr"}})
	return fmt.Errorf("sandbox stream exited %d before a result: %s", code, r.Stdout)
}
