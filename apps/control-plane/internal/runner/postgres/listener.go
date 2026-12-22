package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type Waiters interface {
	Wake(principal string)
	WakeAll()
}

// Listen owns one dedicated PostgreSQL session per replica. A broken
// connection only delays delivery: polls also read the table on timeout.
func Listen(ctx context.Context, dsn string, waiters Waiters, logger logging.Logger) error {
	const initial = time.Second
	backoff := initial
	for ctx.Err() == nil {
		conn, err := pgx.Connect(ctx, dsn)
		if err == nil {
			_, err = conn.Exec(ctx, "LISTEN runner_inbox")
			if err == nil {
				backoff = initial
				err = receiveNotifications(ctx, conn, waiters)
			}
			_ = conn.Close(ctx)
		}
		if ctx.Err() != nil {
			break
		}
		logger.Warn("runner inbox listener disconnected", logging.F("error", err), logging.F("retry_in", backoff))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
			backoff = min(2*backoff, 30*time.Second)
		}
	}
	return nil
}

func receiveNotifications(ctx context.Context, conn *pgx.Conn, waiters Waiters) error {
	// A message may have committed before LISTEN, including during a reconnect.
	waiters.WakeAll()
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		waiters.Wake(n.Payload)
	}
}
