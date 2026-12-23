// Package loggingtest records what code under test logs, so a test can
// check the lines rather than mock each call.
package loggingtest

import (
	"fmt"
	"strings"
	"sync"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// Entry is one logged line.
type Entry struct {
	Level   string
	Message string
	Fields  []logging.Field
}

// Field returns the value of the entry's field named key, and whether it
// has one.
func (e Entry) Field(key string) (any, bool) {
	for _, f := range e.Fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// String renders the entry as one line, for asserting on its text.
func (e Entry) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", e.Level, e.Message)
	for _, f := range e.Fields {
		fmt.Fprintf(&b, " %s=%v", f.Key, f.Value)
	}
	return b.String()
}

// Recorder is a logging.Logger that keeps every line at every level. It is
// safe for concurrent use.
type Recorder struct {
	mu      sync.Mutex
	entries []Entry
}

// NewRecorder returns an empty Recorder.
func NewRecorder() *Recorder { return &Recorder{} }

func (r *Recorder) Debug(msg string, fields ...logging.Field) { r.add("debug", msg, fields) }
func (r *Recorder) Info(msg string, fields ...logging.Field)  { r.add("info", msg, fields) }
func (r *Recorder) Warn(msg string, fields ...logging.Field)  { r.add("warn", msg, fields) }
func (r *Recorder) Error(msg string, fields ...logging.Field) { r.add("error", msg, fields) }
func (r *Recorder) Fatal(msg string, fields ...logging.Field) { r.add("fatal", msg, fields) }
func (r *Recorder) Sync() error                               { return nil }

// Entries returns the lines logged so far, in order.
func (r *Recorder) Entries() []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Entry{}, r.entries...)
}

// String renders every line, one per line.
func (r *Recorder) String() string {
	var b strings.Builder
	for _, e := range r.Entries() {
		b.WriteString(e.String())
		b.WriteByte('\n')
	}
	return b.String()
}

func (r *Recorder) add(level, msg string, fields []logging.Field) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, Entry{Level: level, Message: msg, Fields: append([]logging.Field{}, fields...)})
}
