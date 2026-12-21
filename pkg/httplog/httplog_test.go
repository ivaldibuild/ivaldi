package httplog

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type line struct {
	level  string
	fields map[string]any
}

// recordingLogger keeps what is logged.
type recordingLogger struct {
	mu    sync.Mutex
	lines []line
}

func (l *recordingLogger) log(level string, fields []logging.Field) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := map[string]any{}
	for _, f := range fields {
		m[f.Key] = f.Value
	}
	l.lines = append(l.lines, line{level: level, fields: m})
}
func (l *recordingLogger) Debug(_ string, f ...logging.Field) { l.log("debug", f) }
func (l *recordingLogger) Info(_ string, f ...logging.Field)  { l.log("info", f) }
func (l *recordingLogger) Warn(_ string, f ...logging.Field)  { l.log("warn", f) }
func (l *recordingLogger) Error(_ string, f ...logging.Field) { l.log("error", f) }
func (l *recordingLogger) Fatal(_ string, f ...logging.Field) { l.log("fatal", f) }
func (l *recordingLogger) Sync() error                        { return nil }

func serve(t *testing.T, h http.Handler, req *http.Request, opts ...Option) (*recordingLogger, *httptest.ResponseRecorder) {
	t.Helper()
	logger := &recordingLogger{}
	rec := httptest.NewRecorder()
	Middleware(logger, opts...)(h).ServeHTTP(rec, req)
	return logger, rec
}

func TestMiddlewareLogsTheRequest(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Annotate(r.Context(), logging.F("operation_id", "get-deployment"))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	})
	req := httptest.NewRequest(http.MethodGet, "/oauth/callback?code=secret-code&state=s", nil)
	logger, rec := serve(t, h, req)

	require.Len(t, logger.lines, 1)
	got := logger.lines[0]
	assert.Equal(t, "info", got.level)
	assert.Equal(t, "/oauth/callback", got.fields["path"], "the query, which can hold credentials, is not logged")
	assert.Equal(t, http.StatusCreated, got.fields["status"])
	assert.Equal(t, int64(5), got.fields["bytes"])
	assert.Equal(t, "get-deployment", got.fields["operation_id"])
	assert.Equal(t, rec.Header().Get(RequestIDHeader), got.fields["request_id"])
	assert.Len(t, got.fields["request_id"], 32)
}

func TestMiddlewareLevelsAndRequestIDs(t *testing.T) {
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/things", nil)
	req.Header.Set(RequestIDHeader, "edge-1234")
	logger, _ := serve(t, failing, req)
	assert.Equal(t, "error", logger.lines[0].level)
	assert.Equal(t, "edge-1234", logger.lines[0].fields["request_id"], "a proxy's ID is kept")

	req = httptest.NewRequest(http.MethodPost, "/v1/things", nil)
	req.Header.Set(RequestIDHeader, "bad id\nwith a newline")
	logger, _ = serve(t, failing, req)
	assert.NotContains(t, logger.lines[0].fields["request_id"], "\n", "an ID that is not well formed is replaced")

	req = httptest.NewRequest(http.MethodGet, "/v1/things", nil)
	req.Header.Set(RequestIDHeader, strings.Repeat("a", maxRequestID+1))
	logger, _ = serve(t, http.NotFoundHandler(), req)
	assert.Len(t, logger.lines[0].fields["request_id"], 32)
}

func TestMiddlewareSkipsHealthAndQuietRequests(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	logger, rec := serve(t, ok, httptest.NewRequest(http.MethodGet, "/healthz", nil), SkipPaths("/healthz"))
	assert.Empty(t, logger.lines)
	assert.Empty(t, rec.Header().Get(RequestIDHeader))

	quiet := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Quiet(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	logger, _ = serve(t, quiet, httptest.NewRequest(http.MethodPost, "/v1/runtime-agent/heartbeat", nil))
	assert.Empty(t, logger.lines)
}

func TestRecorderStillFlushes(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("event: x\n\n"))
		require.NoError(t, http.NewResponseController(w).Flush())
	})
	_, rec := serve(t, h, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	assert.True(t, rec.Flushed)
}
