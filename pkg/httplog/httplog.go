// Package httplog logs one line for each HTTP request a server answers: its
// method, path, status, size, duration, and request ID, plus fields the
// handlers add while serving it, such as the operation and the caller.
//
// It logs the path without its query string, because a query can carry
// credentials, such as an OAuth authorization code. Requests a server does
// not want logged, such as health probes and telemetry that arrives every few
// seconds, are skipped by path or marked Quiet by the handler that serves
// them.
package httplog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// RequestIDHeader carries a request's ID. A well-formed ID a client or proxy
// sends is kept, so a request can be followed across them; otherwise one is
// made. The response carries it back.
const RequestIDHeader = "X-Request-Id"

// maxRequestID bounds an ID taken from a request.
const maxRequestID = 128

// Option configures Middleware.
type Option func(*options)

type options struct {
	skipPaths []string
	now       func() time.Time
}

// SkipPaths leaves requests for these exact paths out of the log, such as
// health probes.
func SkipPaths(paths ...string) Option {
	return func(o *options) { o.skipPaths = append(o.skipPaths, paths...) }
}

// Middleware returns a middleware that logs each request with logger once it
// has been answered: at Error for a 5xx status and at Info otherwise.
func Middleware(logger logging.Logger, opts ...Option) func(http.Handler) http.Handler {
	o := options{now: time.Now}
	for _, opt := range opts {
		opt(&o)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if slices.Contains(o.skipPaths, r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			e := &entry{id: requestID(r.Header.Get(RequestIDHeader))}
			w.Header().Set(RequestIDHeader, e.id)
			rec := &recorder{ResponseWriter: w}
			start := o.now()
			defer func() {
				if e.isQuiet() {
					return
				}
				status := rec.status
				if status == 0 {
					// Nothing was written: net/http answers 200.
					status = http.StatusOK
				}
				fields := append([]logging.Field{
					logging.F("method", r.Method),
					logging.F("path", r.URL.Path),
					logging.F("status", status),
					logging.F("bytes", rec.bytes),
					logging.F("duration_ms", float64(o.now().Sub(start).Microseconds())/1000),
					logging.F("request_id", e.id),
					logging.F("remote_addr", r.RemoteAddr),
				}, e.added()...)
				if status >= 500 {
					logger.Error("http request", fields...)
				} else {
					logger.Info("http request", fields...)
				}
			}()
			next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), entryKey{}, e)))
		})
	}
}

// Annotate adds fields to the log line of the request ctx belongs to. It does
// nothing outside Middleware.
func Annotate(ctx context.Context, fields ...logging.Field) {
	if e, ok := ctx.Value(entryKey{}).(*entry); ok {
		e.mu.Lock()
		e.fields = append(e.fields, fields...)
		e.mu.Unlock()
	}
}

// Quiet leaves the request ctx belongs to out of the log, such as telemetry
// a client sends every few seconds. It does nothing outside Middleware.
func Quiet(ctx context.Context) {
	if e, ok := ctx.Value(entryKey{}).(*entry); ok {
		e.mu.Lock()
		e.quiet = true
		e.mu.Unlock()
	}
}

// RequestID returns the ID of the request ctx belongs to, or "" outside
// Middleware, so other log lines about the request can name it.
func RequestID(ctx context.Context) string {
	if e, ok := ctx.Value(entryKey{}).(*entry); ok {
		return e.id
	}
	return ""
}

type entryKey struct{}

// entry is what handlers add to a request's log line.
type entry struct {
	id     string
	mu     sync.Mutex
	fields []logging.Field
	quiet  bool
}

func (e *entry) added() []logging.Field {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.fields)
}

func (e *entry) isQuiet() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.quiet
}

// requestID returns the ID a request sent when it is well formed, and a new
// one otherwise, so a client cannot write arbitrary text into the log.
func requestID(sent string) string {
	if sent != "" && len(sent) <= maxRequestID && wellFormed(sent) {
		return sent
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func wellFormed(id string) bool {
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}

// recorder notes the status and size of a response. It unwraps to the
// writer it wraps, so http.ResponseController still reaches flushing,
// hijacking, and deadlines, and it flushes for handlers that stream.
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *recorder) WriteHeader(status int) {
	// An informational status, such as 103, precedes the real one.
	if r.status == 0 && status >= 200 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (r *recorder) Flush() {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	_ = http.NewResponseController(r.ResponseWriter).Flush()
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
