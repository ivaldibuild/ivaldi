// Package applylog keeps the log of one apply and ships it to the control
// plane, so people can read on the Deployment's page what the runtime agent
// did. Its Handler takes every record from Debug up, whatever the runtime
// agent's own log level, because Helm says most of what it does at Debug.
//
// Lines must be masked before they reach the Handler: the executor wraps it
// in the secrets masking handler, as it does every log line.
package applylog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/apiclient"
)

// The limits the control plane sets on a batch.
const (
	maxBatch   = 500
	maxMessage = 8192
	maxAttrs   = 16384
)

const (
	// flushEvery is how often queued lines are sent.
	flushEvery = 2 * time.Second
	// flushAt sends without waiting once this many lines are queued.
	flushAt = 200
	// maxQueued bounds the lines kept while the control plane cannot be
	// reached; later ones are counted and dropped.
	maxQueued = 5000
)

// Sender sends a batch of a Deployment's log. apiclient.ControlPlane does.
type Sender interface {
	AppendDeploymentLog(ctx context.Context, deploymentID string, body apiclient.AppendDeploymentLogRequestBody) error
}

// Shipper queues one apply's log lines and sends them in order. Start it,
// log through Handler, and Close it when the apply ends.
type Shipper struct {
	sender       Sender
	deploymentID string
	attempt      string
	// log reports the shipper's own trouble; it must not lead back to the
	// shipper.
	log       *slog.Logger
	now       func() time.Time
	retryBase time.Duration
	every     time.Duration

	mu      sync.Mutex
	queued  []apiclient.AppendDeploymentLogLine
	next    int64
	dropped int
	stopped bool // the control plane refused the log; ship no more

	wake chan struct{}
	stop chan struct{}
	done chan struct{}
}

// New returns a Shipper for one attempt at applying the Deployment. log
// reports what goes wrong with shipping.
func New(sender Sender, deploymentID string, log *slog.Logger) *Shipper {
	return &Shipper{
		sender: sender, deploymentID: deploymentID, attempt: newAttempt(), log: log,
		now: time.Now, retryBase: time.Second, every: flushEvery,
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
	}
}

// newAttempt names one run of an apply. A runtime agent that restarts and
// resumes the apply starts another, so its lines never collide.
func newAttempt() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Start sends queued lines in the background until Close. ctx bounds each
// send.
func (s *Shipper) Start(ctx context.Context) {
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(s.every)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-s.wake:
			}
			s.flush(ctx, false)
		}
	}()
}

// Close stops the background sends and sends what is left, until ctx ends.
// It must follow Start.
func (s *Shipper) Close(ctx context.Context) {
	close(s.stop)
	<-s.done
	s.flush(ctx, true)
}

// Handler returns the slog.Handler that queues records.
func (s *Shipper) Handler() slog.Handler { return &handler{shipper: s} }

// add queues one line.
func (s *Shipper) add(line apiclient.AppendDeploymentLogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	if len(s.queued) >= maxQueued {
		s.dropped++
		return
	}
	line.Sequence = s.next
	s.next++
	s.queued = append(s.queued, line)
	if len(s.queued) >= flushAt {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// flush sends queued lines a batch at a time until the queue is empty or a
// send fails. A send in the background gives up when Close is called, which
// takes over; Close's own send retries until its ctx ends. Only one flush
// runs at a time: the background loop's, then Close's.
func (s *Shipper) flush(ctx context.Context, closing bool) {
	interrupt := s.stop
	if closing {
		interrupt = nil
	}
	for {
		s.mu.Lock()
		if s.dropped > 0 && len(s.queued) < maxQueued {
			s.queued = append(s.queued, apiclient.AppendDeploymentLogLine{
				Sequence: s.next, Level: apiclient.AppendDeploymentLogLineLevelWarn, LoggedAt: s.now().UTC(),
				Message: fmt.Sprintf("%d log lines were dropped while the control plane could not be reached", s.dropped),
			})
			s.next++
			s.dropped = 0
		}
		if s.stopped || len(s.queued) == 0 {
			s.mu.Unlock()
			return
		}
		batch := s.queued[:min(len(s.queued), maxBatch)]
		s.mu.Unlock()

		err := s.send(ctx, batch, interrupt)
		s.mu.Lock()
		switch {
		case err == nil:
			s.queued = s.queued[len(batch):]
		case !apiclient.Transient(err):
			s.log.Warn("the control plane refused the deployment's log; it is no longer sent",
				"deployment_id", s.deploymentID, "error", err)
			s.stopped, s.queued = true, nil
		}
		s.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// send sends one batch, retrying transient failures until ctx ends or
// interrupt closes.
func (s *Shipper) send(ctx context.Context, batch []apiclient.AppendDeploymentLogLine, interrupt <-chan struct{}) error {
	body := apiclient.AppendDeploymentLogRequestBody{Attempt: s.attempt, Lines: batch}
	wait := s.retryBase
	for {
		err := s.sender.AppendDeploymentLog(ctx, s.deploymentID, body)
		if err == nil || !apiclient.Transient(err) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-interrupt:
			return err
		case <-time.After(wait):
		}
		wait = min(2*wait, 30*time.Second)
	}
}

// handler turns records into log lines.
type handler struct {
	shipper *Shipper
	attrs   []slog.Attr
	groups  []string
}

func (h *handler) Enabled(context.Context, slog.Level) bool { return true }

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	fields := map[string]any{}
	for _, a := range h.attrs {
		addAttr(fields, "", a)
	}
	prefix := groupPrefix(h.groups)
	r.Attrs(func(a slog.Attr) bool {
		addAttr(fields, prefix, a)
		return true
	})
	line := apiclient.AppendDeploymentLogLine{
		Level: level(r.Level), Message: truncate(r.Message), LoggedAt: r.Time.UTC(),
	}
	if line.LoggedAt.IsZero() {
		line.LoggedAt = h.shipper.now().UTC()
	}
	if len(fields) > 0 {
		if b, err := json.Marshal(fields); err == nil && len(b) <= maxAttrs {
			line.Attributes = fields
		}
	}
	h.shipper.add(line)
	return nil
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	prefix := groupPrefix(h.groups)
	out := &handler{shipper: h.shipper, groups: h.groups, attrs: append([]slog.Attr{}, h.attrs...)}
	for _, a := range attrs {
		if prefix != "" {
			a.Key = prefix + a.Key
		}
		out.attrs = append(out.attrs, a)
	}
	return out
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &handler{shipper: h.shipper, attrs: h.attrs, groups: append(append([]string{}, h.groups...), name)}
}

func groupPrefix(groups []string) string {
	prefix := ""
	for _, g := range groups {
		prefix += g + "."
	}
	return prefix
}

// addAttr adds a to fields, flattening groups into dotted keys.
func addAttr(fields map[string]any, prefix string, a slog.Attr) {
	v := a.Value.Resolve()
	if v.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p += a.Key + "."
		}
		for _, g := range v.Group() {
			addAttr(fields, p, g)
		}
		return
	}
	if a.Key == "" {
		return
	}
	fields[prefix+a.Key] = value(v)
}

// value is v as JSON can hold it.
func value(v slog.Value) any {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	}
	switch x := v.Any().(type) {
	case error:
		return x.Error()
	case fmt.Stringer:
		return x.String()
	}
	if _, err := json.Marshal(v.Any()); err == nil {
		return v.Any()
	}
	return fmt.Sprint(v.Any())
}

func level(l slog.Level) apiclient.AppendDeploymentLogLineLevel {
	switch {
	case l < slog.LevelInfo:
		return apiclient.AppendDeploymentLogLineLevelDebug
	case l < slog.LevelWarn:
		return apiclient.AppendDeploymentLogLineLevelInfo
	case l < slog.LevelError:
		return apiclient.AppendDeploymentLogLineLevelWarn
	}
	return apiclient.AppendDeploymentLogLineLevelError
}

// truncate cuts a message to what the control plane stores.
func truncate(message string) string {
	if utf8.RuneCountInString(message) <= maxMessage {
		return message
	}
	runes := []rune(message)
	return string(runes[:maxMessage-1]) + "…"
}

// Tee returns a handler that passes each record to every handler that is
// enabled for its level.
func Tee(handlers ...slog.Handler) slog.Handler { return tee(handlers) }

type tee []slog.Handler

func (t tee) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range t {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (t tee) Handle(ctx context.Context, r slog.Record) error {
	var first error
	for _, h := range t {
		if !h.Enabled(ctx, r.Level) {
			continue
		}
		if err := h.Handle(ctx, r.Clone()); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (t tee) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make(tee, len(t))
	for i, h := range t {
		out[i] = h.WithAttrs(attrs)
	}
	return out
}

func (t tee) WithGroup(name string) slog.Handler {
	out := make(tee, len(t))
	for i, h := range t {
		out[i] = h.WithGroup(name)
	}
	return out
}
