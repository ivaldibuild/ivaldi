package deploy

import (
	"context"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type loggerKey struct{}

// WithLogger returns ctx carrying the logger of one apply, which a deployer
// logs through, its tool's own output included, so the lines reach the
// Deployment's log.
func WithLogger(ctx context.Context, log logging.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, log)
}

// Logger returns the apply's logger from ctx, or fallback when it has none.
func Logger(ctx context.Context, fallback logging.Logger) logging.Logger {
	if log, ok := ctx.Value(loggerKey{}).(logging.Logger); ok {
		return log
	}
	return fallback
}
