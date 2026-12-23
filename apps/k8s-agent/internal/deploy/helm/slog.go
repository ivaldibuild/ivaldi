package helm

import (
	"context"
	"log/slog"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// newSlogHandler adapts log to the slog.Handler the Helm SDK logs through,
// so Helm's output reaches the runtime agent's logs, and the apply's, like
// any other line. Groups become dotted field names. It passes every level
// on: log decides what it keeps, and an apply's log keeps Helm's Debug lines.
func newSlogHandler(log logging.Logger) slog.Handler {
	return &slogHandler{log: log}
}

type slogHandler struct {
	log    logging.Logger
	fields []logging.Field
	prefix string
}

func (h *slogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *slogHandler) Handle(_ context.Context, r slog.Record) error {
	fields := append(make([]logging.Field, 0, len(h.fields)+r.NumAttrs()), h.fields...)
	r.Attrs(func(a slog.Attr) bool {
		fields = appendAttr(fields, h.prefix, a)
		return true
	})
	switch {
	case r.Level < slog.LevelInfo:
		h.log.Debug(r.Message, fields...)
	case r.Level < slog.LevelWarn:
		h.log.Info(r.Message, fields...)
	case r.Level < slog.LevelError:
		h.log.Warn(r.Message, fields...)
	default:
		h.log.Error(r.Message, fields...)
	}
	return nil
}

func (h *slogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	fields := append([]logging.Field{}, h.fields...)
	for _, a := range attrs {
		fields = appendAttr(fields, h.prefix, a)
	}
	return &slogHandler{log: h.log, fields: fields, prefix: h.prefix}
}

func (h *slogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &slogHandler{log: h.log, fields: h.fields, prefix: h.prefix + name + "."}
}

// appendAttr appends a to fields, flattening groups into dotted names.
func appendAttr(fields []logging.Field, prefix string, a slog.Attr) []logging.Field {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		if a.Key != "" {
			prefix += a.Key + "."
		}
		for _, g := range v.Group() {
			fields = appendAttr(fields, prefix, g)
		}
		return fields
	}
	if a.Key == "" {
		return fields
	}
	return append(fields, logging.F(prefix+a.Key, v.Any()))
}
