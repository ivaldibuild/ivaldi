package logging

// With returns a Logger that adds fields to every line it writes through l,
// before the line's own.
func With(l Logger, fields ...Field) Logger {
	if len(fields) == 0 {
		return l
	}
	if w, ok := l.(*withLogger); ok {
		return &withLogger{inner: w.inner, fields: append(append([]Field{}, w.fields...), fields...)}
	}
	return &withLogger{inner: SkipCallers(l, 1), fields: append([]Field{}, fields...)}
}

type withLogger struct {
	inner  Logger
	fields []Field
}

func (w *withLogger) Debug(msg string, fields ...Field) { w.inner.Debug(msg, w.join(fields)...) }
func (w *withLogger) Info(msg string, fields ...Field)  { w.inner.Info(msg, w.join(fields)...) }
func (w *withLogger) Warn(msg string, fields ...Field)  { w.inner.Warn(msg, w.join(fields)...) }
func (w *withLogger) Error(msg string, fields ...Field) { w.inner.Error(msg, w.join(fields)...) }
func (w *withLogger) Fatal(msg string, fields ...Field) { w.inner.Fatal(msg, w.join(fields)...) }
func (w *withLogger) Sync() error                       { return w.inner.Sync() }

func (w *withLogger) WithCallerSkip(n int) Logger {
	return &withLogger{inner: SkipCallers(w.inner, n), fields: w.fields}
}

func (w *withLogger) join(fields []Field) []Field {
	return append(append(make([]Field, 0, len(w.fields)+len(fields)), w.fields...), fields...)
}
