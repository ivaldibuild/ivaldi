package redact

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// NewMaskingLogger wraps a Logger so every message and field, including
// errors, maps, and slices, has secret values masked before it is written.
// Masking in the Logger means a new log line cannot forget to.
func NewMaskingLogger(inner logging.Logger, m *Masker) logging.Logger {
	return &maskingLogger{inner: logging.SkipCallers(inner, 1), masker: m}
}

type maskingLogger struct {
	inner  logging.Logger
	masker *Masker
}

func (l *maskingLogger) Debug(msg string, fields ...logging.Field) {
	l.inner.Debug(l.masker.Mask(msg), l.fields(fields)...)
}

func (l *maskingLogger) Info(msg string, fields ...logging.Field) {
	l.inner.Info(l.masker.Mask(msg), l.fields(fields)...)
}

func (l *maskingLogger) Warn(msg string, fields ...logging.Field) {
	l.inner.Warn(l.masker.Mask(msg), l.fields(fields)...)
}

func (l *maskingLogger) Error(msg string, fields ...logging.Field) {
	l.inner.Error(l.masker.Mask(msg), l.fields(fields)...)
}

func (l *maskingLogger) Fatal(msg string, fields ...logging.Field) {
	l.inner.Fatal(l.masker.Mask(msg), l.fields(fields)...)
}

func (l *maskingLogger) Sync() error { return l.inner.Sync() }

func (l *maskingLogger) WithCallerSkip(n int) logging.Logger {
	return &maskingLogger{inner: logging.SkipCallers(l.inner, n), masker: l.masker}
}

func (l *maskingLogger) fields(fields []logging.Field) []logging.Field {
	if len(fields) == 0 {
		return nil
	}
	out := make([]logging.Field, len(fields))
	for i, f := range fields {
		out[i] = logging.F(l.masker.Mask(f.Key), l.value(f.Value))
	}
	return out
}

// value masks v. Numbers, booleans, times, and durations pass as they are;
// anything else that could hold text is masked as text.
func (l *maskingLogger) value(v any) any {
	switch t := v.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64,
		float32, float64, time.Time, time.Duration, json.Number:
		return v
	case string, error, fmt.Stringer, map[string]any, []any:
		return l.masker.MaskAny(t)
	}
	return l.masker.Mask(fmt.Sprint(v))
}
