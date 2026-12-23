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
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/apiclient"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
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
// log through Logger, and Close it when the apply ends.
type Shipper struct {
	sender       Sender
	deploymentID string
	attempt      string
	// log reports the shipper's own trouble; it must not lead back to the
	// shipper.
	log       logging.Logger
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
func New(sender Sender, deploymentID string, log logging.Logger) *Shipper {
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

// Logger returns the Logger that queues lines.
func (s *Shipper) Logger() logging.Logger { return lineLogger{shipper: s} }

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
				logging.F("deployment_id", s.deploymentID), logging.F("error", err))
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

// lineLogger turns logged lines into the Deployment's log lines.
type lineLogger struct{ shipper *Shipper }

func (l lineLogger) Debug(msg string, fields ...logging.Field) {
	l.add(apiclient.AppendDeploymentLogLineLevelDebug, msg, fields)
}

func (l lineLogger) Info(msg string, fields ...logging.Field) {
	l.add(apiclient.AppendDeploymentLogLineLevelInfo, msg, fields)
}

func (l lineLogger) Warn(msg string, fields ...logging.Field) {
	l.add(apiclient.AppendDeploymentLogLineLevelWarn, msg, fields)
}

func (l lineLogger) Error(msg string, fields ...logging.Field) {
	l.add(apiclient.AppendDeploymentLogLineLevelError, msg, fields)
}

// Fatal records the line as an error: the Deployment's log has no fatal
// level, and stopping the process is not the log's job.
func (l lineLogger) Fatal(msg string, fields ...logging.Field) {
	l.add(apiclient.AppendDeploymentLogLineLevelError, msg, fields)
}

func (l lineLogger) Sync() error { return nil }

func (l lineLogger) add(level apiclient.AppendDeploymentLogLineLevel, msg string, fields []logging.Field) {
	line := apiclient.AppendDeploymentLogLine{Level: level, Message: truncate(msg), LoggedAt: l.shipper.now().UTC()}
	if len(fields) > 0 {
		attrs := make(map[string]any, len(fields))
		for _, f := range fields {
			if f.Key != "" {
				attrs[f.Key] = value(f.Value)
			}
		}
		if b, err := json.Marshal(attrs); err == nil && len(b) <= maxAttrs {
			line.Attributes = attrs
		}
	}
	l.shipper.add(line)
}

// value is v as JSON can hold it.
func value(v any) any {
	switch x := v.(type) {
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case error:
		return x.Error()
	case fmt.Stringer:
		return x.String()
	}
	if _, err := json.Marshal(v); err == nil {
		return v
	}
	return fmt.Sprint(v)
}

// truncate cuts a message to what the control plane stores.
func truncate(message string) string {
	if utf8.RuneCountInString(message) <= maxMessage {
		return message
	}
	runes := []rune(message)
	return string(runes[:maxMessage-1]) + "…"
}

// Tee returns a Logger that writes each line through every one of loggers,
// each keeping the levels it keeps.
func Tee(loggers ...logging.Logger) logging.Logger {
	out := make(tee, len(loggers))
	for i, l := range loggers {
		out[i] = logging.SkipCallers(l, 1)
	}
	return out
}

type tee []logging.Logger

func (t tee) Debug(msg string, fields ...logging.Field) {
	for _, l := range t {
		l.Debug(msg, fields...)
	}
}

func (t tee) Info(msg string, fields ...logging.Field) {
	for _, l := range t {
		l.Info(msg, fields...)
	}
}

func (t tee) Warn(msg string, fields ...logging.Field) {
	for _, l := range t {
		l.Warn(msg, fields...)
	}
}

func (t tee) Error(msg string, fields ...logging.Field) {
	for _, l := range t {
		l.Error(msg, fields...)
	}
}

func (t tee) Fatal(msg string, fields ...logging.Field) {
	for _, l := range t {
		l.Fatal(msg, fields...)
	}
}

func (t tee) Sync() error {
	var first error
	for _, l := range t {
		if err := l.Sync(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (t tee) WithCallerSkip(n int) logging.Logger {
	out := make(tee, len(t))
	for i, l := range t {
		out[i] = logging.SkipCallers(l, n)
	}
	return out
}
