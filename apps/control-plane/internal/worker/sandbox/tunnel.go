package sandbox

import (
	"io"
	"net"
	"time"
)

// deadlineListener gives the connections of an SSH remote forward read
// deadlines, which SSH channels lack. net/http needs them to take over a
// connection: without them Hijack blocks until the client sends more, and a
// client waiting for the answer to its CONNECT never does.
type deadlineListener struct{ net.Listener }

func (l deadlineListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	in, pump := net.Pipe()
	go func() {
		_, _ = io.Copy(pump, conn)
		_ = pump.Close()
	}()
	return &tunnelConn{Conn: conn, in: in}, nil
}

// tunnelConn writes to the SSH channel and reads from a pipe fed by it.
type tunnelConn struct {
	net.Conn
	in net.Conn
}

func (c *tunnelConn) Read(p []byte) (int, error)        { return c.in.Read(p) }
func (c *tunnelConn) SetReadDeadline(t time.Time) error { return c.in.SetReadDeadline(t) }

// CloseWrite tells the client that no more data follows; it can still send.
func (c *tunnelConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Close()
}

func (c *tunnelConn) Close() error {
	_ = c.in.Close()
	return c.Conn.Close()
}
