# pkg/logging

Structured logging package for Ivaldi. Provides a backend-agnostic `Logger` interface with a zap implementation, file rotation via lumberjack, and a testify-based mock.

## Usage

### Console logger

```go
import "github.com/ivaldibuild/ivaldi/pkg/logging"

logger, err := logging.NewLogger(
    logging.NewLoggerOptions().
        SetLogLevel("info"),
)
if err != nil {
    log.Fatal(err)
}
defer logger.Sync()

logger.Info("server started", logging.F("port", 8080))
```

### JSON file logger

```go
logger, err := logging.NewLogger(
    logging.NewLoggerOptions().
        SetLogLevel("debug").
        SetLogOutput("file").
        SetLogFormat("json").
        SetLogFilePrefix("ivaldi").
        SetLogDirectory("/var/log/ivaldi").
        SetMaxFileSize(100). // MB
        SetMaxAge(14),       // days
)
```

### Structured fields

Use `logging.F(key, value)` to attach structured fields to log entries:

```go
logger.Info("request completed",
    logging.F("method", "GET"),
    logging.F("path", "/api/deploy"),
    logging.F("status", 200),
    logging.F("duration_ms", 42),
)
```

### Testing

```go
mock := logging.NewMockLogger()
mock.On("Info", "deploying", logging.F("app", "api")).Return()
mock.On("Sync").Return(nil)

// pass mock to code under test
svc := NewService(mock)
svc.Deploy("api")

mock.AssertExpectations(t)
```

To check the lines themselves rather than mock each call, log to a `loggingtest.Recorder`:

```go
logs := loggingtest.NewRecorder()
svc := NewService(logs)
svc.Deploy("api")

assert.Contains(t, logs.String(), "app=api")
```

### Fields on every line

`logging.With` returns a Logger that adds fields to every line:

```go
log := logging.With(logger, logging.F("deployment_id", id))
```

### Wrapping a Logger

A Logger that wraps another, such as `redact.NewMaskingLogger`, wraps
`logging.SkipCallers(inner, 1)` so the zap logger still reports the line's real
caller, and implements `CallerSkipper` by passing the skip on to its inner
Logger.

### slog

Every component logs through this package, not `log/slog`. A library that only
accepts an `slog.Handler`, such as the Helm SDK, gets a small adapter at its
boundary that writes through a `Logger` (the runtime agent's is in
`internal/deploy/helm/slog.go`).

## Options

| Option | Default | Description |
|--------|---------|-------------|
| `LogLevel` | *(required)* | `debug`, `info`, `warn`, `error`, `fatal` |
| `LogOutput` | `console` | `console` or `file` |
| `LogFormat` | `text` | `text` or `json` |
| `LogFilePrefix` | `ivaldi` | Filename prefix for log files |
| `LogDirectory` | `logs` | Directory for log files |
| `MaxFileSize` | `50` | Max size per log file in MB |
| `MaxAge` | `7` | Max age for rotated files in days |
