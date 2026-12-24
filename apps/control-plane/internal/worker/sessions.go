package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Contracts is the Session portion of the worker heartbeat.
func Contracts() map[string][]int32 {
	return map[string][]int32{"work_available": {1}, "steer": {1}, "stop": {1}}
}

// Sessions handles inbox messages in delivery order. The poller starts each
// returned Run in an available slot and can immediately resume polling.
type Sessions struct {
	client Client
	logger logging.Logger
	mu     sync.Mutex
	active map[string]*Run
}

func NewSessions(client Client, logger logging.Logger) *Sessions {
	return &Sessions{client: client, logger: logger, active: make(map[string]*Run)}
}

// ActiveSessionIDs returns a non-nil list for the next heartbeat, including
// an explicit empty list when a restarted worker has no local runs.
func (s *Sessions) ActiveSessionIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.active))
	for id := range s.active {
		ids = append(ids, id)
	}
	return ids
}

type Run struct {
	owner  *Sessions
	spec   w.ClaimedSession
	stop   chan struct{}
	steers chan string
	seen   map[string]bool
}

func (s *Sessions) Handle(ctx context.Context, id, kind string, body json.RawMessage) (*Run, error) {
	var ctrl w.Control
	if id == "" || json.Unmarshal(body, &ctrl) != nil || ctrl.SessionID == "" {
		return nil, errors.New("invalid Session message")
	}
	if kind == "work_available" {
		spec, err := s.client.Claim(ctx)
		if err != nil || spec == nil {
			return nil, err
		}
		run := &Run{owner: s, spec: *spec, stop: make(chan struct{}), steers: make(chan string, 64), seen: make(map[string]bool)}
		s.mu.Lock()
		s.active[spec.ID] = run
		s.mu.Unlock()
		return run, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.active[ctrl.SessionID]
	if r == nil || r.seen[id] {
		return nil, nil
	}
	switch kind {
	case "stop":
		close(r.stop)
		delete(s.active, ctrl.SessionID)
	case "steer":
		select {
		case r.steers <- ctrl.Message:
			r.seen[id] = true
		default:
			return nil, errors.New("Session steering queue full")
		}
	default:
		return nil, errors.New("unknown Session message")
	}
	return nil, nil
}

type Event struct {
	Kind string
	Body map[string]any
}

type Input struct {
	Sandbox sandbox.Sandbox
	// WorkDir is the directory in the sandbox that holds each Source's
	// checkout, at the Source's path and on the Session's branch.
	WorkDir     string
	Session     w.ClaimedSession
	Logger      logging.Logger
	Steers      <-chan string
	Credentials func() w.SessionCredentials
	// Mask hides further secrets in the Session's logs, events and summary.
	Mask func(secrets ...string)
}

// Harness must respect context cancellation, including while sending events.
// The scripted implementation lives only in tests.
type Harness interface {
	Run(context.Context, Input, chan<- Event) (summary string, err error)
}

// Execute runs the scripted harness without provisioning a machine.
func (r *Run) Execute(ctx context.Context, h Harness) error {
	return r.execute(ctx, h, nil)
}

// NewProxy returns the handler that a Session's sandbox reaches through its
// tunnel. It passes every credential it loads to the Input's Mask.
type NewProxy func(Input) (http.Handler, error)

// ExecuteInSandbox binds the proxy to the Session and its rotating credentials.
// Only the worker calls proxy. The guest gets the reverse tunnel address.
func (r *Run) ExecuteInSandbox(ctx context.Context, h Harness, machines sandbox.Config, proxy NewProxy) error {
	return r.execute(ctx, h, func(ctx context.Context, in Input) (*sandbox.Machine, error) {
		if proxy == nil {
			return nil, errors.New("missing Session proxy")
		}
		spec := sandbox.Spec{SessionID: in.Session.ID, Profile: in.Session.Profile}
		handler, err := proxy(in)
		if err != nil {
			return nil, err
		}
		return machines.Open(ctx, spec, handler)
	})
}

func (r *Run) execute(session context.Context, h Harness, open func(context.Context, Input) (*sandbox.Machine, error)) (err error) {
	defer func() {
		r.owner.mu.Lock()
		defer r.owner.mu.Unlock()
		delete(r.owner.active, r.spec.ID)
	}()
	session, cancel := context.WithCancel(session)
	defer cancel()
	go func() {
		select {
		case <-session.Done():
		case <-r.stop:
			cancel()
		}
	}()
	// ctx also ends, with a sessionError as its cause, when the Session must
	// fail whatever it is doing. The failure is still reported on session.
	ctx, end := context.WithCancelCause(session)
	defer end(nil)
	fail := func(reason string, cause error) error { return r.fail(session, ctx, reason, cause) }
	if limit := r.spec.Profile.MaxDuration; limit != "" {
		d, err := time.ParseDuration(limit)
		if err != nil {
			return fail("sandbox_failed", fmt.Errorf("max_duration: %w", err))
		}
		timer := time.AfterFunc(d, func() {
			end(&sessionError{"timed_out", fmt.Errorf("the Session ran past its maximum duration, %s", limit)})
		})
		defer timer.Stop()
	}

	mask := redact.NewMasker()
	logger := redact.NewMaskingLogger(r.owner.logger, mask)
	creds := &credentials{mask: mask, client: r.owner.client, id: r.spec.ID}
	delay, err := creds.refresh(ctx)
	if err != nil {
		return fail("credentials_failed", err)
	}
	go func() {
		if err := creds.maintain(ctx, delay); err != nil {
			end(&sessionError{"credentials_failed", err})
		}
	}()

	in := Input{Session: r.spec, Logger: logger, Steers: r.steers, Credentials: creds.get, Mask: mask.Add}
	var lost <-chan struct{}
	var machine *sandbox.Machine
	if open != nil {
		machine, err = open(ctx, in)
		if err != nil {
			reason := "sandbox_failed"
			if errors.Is(err, config.ErrModelCredential) {
				reason = "model_credential_missing"
			}
			return fail(reason, err)
		}
		defer func() { err = errors.Join(err, machine.Close()) }()
		in.Sandbox = machine
		lost = machine.Done()
	}
	output := make(chan Event)
	done := make(chan w.FinishSession, 1)
	go func() { done <- work(ctx, h, in, mask, output) }()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	var sequence int64
	batch := make([]w.WorkerEvent, 0, w.MaxBatch)
	flush := func(ctx context.Context) error {
		if len(batch) == 0 {
			return nil
		}
		err := r.owner.client.upload(ctx, r.spec.ID, batch)
		batch = batch[:0]
		return err
	}
	for {
		select {
		case <-ctx.Done():
			// Show what was running when the Session ran out of time.
			return errors.Join(flush(session), fail("harness_failed", ctx.Err()))
		case <-lost:
			return fail("sandbox_lost", machine.Err())
		case event := <-output:
			sequence++
			body, err := eventBody(mask, event)
			if err != nil {
				return fail("harness_failed", err)
			}
			batch = append(batch, w.WorkerEvent{Sequence: sequence, Kind: event.Kind, Body: body, OccurredAt: time.Now().UTC()})
			if len(batch) == w.MaxBatch {
				if err := flush(ctx); err != nil {
					return fail("harness_failed", err)
				}
			}
		case <-ticker.C:
			if err := flush(ctx); err != nil {
				return fail("harness_failed", err)
			}
		case result := <-done:
			if ctx.Err() != nil {
				continue
			}
			if machine != nil && machine.Err() != nil {
				return fail("sandbox_lost", machine.Err())
			}
			if err := flush(ctx); err != nil {
				return fail("harness_failed", err)
			}
			return r.owner.client.finish(session, r.spec.ID, result)
		}
	}
}

// work prepares the sandbox, if there is one, and runs the harness in it.
func work(ctx context.Context, h Harness, in Input, mask *redact.Masker, output chan<- Event) w.FinishSession {
	if in.Sandbox != nil {
		dir, err := prepare(ctx, in, mask, output)
		if err != nil {
			in.Logger.Error("could not prepare the Session's sandbox", logging.F("error", err))
			return w.FinishSession{Status: "failed", Reason: failureReason(err)}
		}
		in.WorkDir = dir
	}
	summary, err := h.Run(ctx, in, output)
	result := w.FinishSession{Status: "succeeded", Summary: truncateUTF8(mask.Mask(summary), w.MaxSummaryBytes)}
	if err != nil {
		in.Logger.Error("Session harness failed", logging.F("error", err))
		result.Status = "failed"
		result.Reason = "harness_failed"
	}
	return result
}

// sessionError ends a Session from outside its sandbox and harness.
type sessionError struct {
	reason string
	err    error
}

func (e *sessionError) Error() string { return e.err.Error() }
func (e *sessionError) Unwrap() error { return e.err }

// fail reports nothing once session has ended, because it was stopped. When
// only ctx has ended, what ended it is the reason rather than its effects.
func (r *Run) fail(session, ctx context.Context, reason string, cause error) error {
	if session.Err() != nil {
		return session.Err()
	}
	if ended, ok := errors.AsType[*sessionError](context.Cause(ctx)); ok {
		reason, cause = ended.reason, ended
	}
	return errors.Join(cause, r.owner.client.finish(session, r.spec.ID, w.FinishSession{Status: "failed", Reason: reason}))
}
