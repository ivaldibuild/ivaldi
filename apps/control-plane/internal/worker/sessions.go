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
	if r.spec.Mode == "plan_first" {
		// Reporting a plan needs Ivaldi's own tools, which do not exist yet.
		return r.fail(session, session, reasonMode, errors.New("this worker cannot run plan_first Sessions"))
	}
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

	in := Input{Session: r.spec, Prompt: prompt(r.spec), Logger: logger, Credentials: creds.get, Mask: mask.Add}
	var lost <-chan struct{}
	var machine *sandbox.Machine
	if open != nil {
		// ctx ends the opening, but not the machine: commits are still pushed
		// from it when the Session has failed.
		life, release := context.WithCancel(session)
		defer release()
		opened := context.AfterFunc(ctx, release)
		machine, err = open(life, in)
		opened()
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
	prepared := make(chan *preparation, 1)
	go func() {
		defer close(done)
		done <- work(ctx, h, in, mask, r.steers, prepared, output)
	}()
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
	add := func(event Event) error {
		sequence++
		body, err := eventBody(mask, event)
		if err != nil {
			return err
		}
		batch = append(batch, w.WorkerEvent{Sequence: sequence, Kind: event.Kind, Body: body, OccurredAt: time.Now().UTC()})
		return nil
	}
	// save pushes the Session's commits, unless a person stopped it.
	save := func() error {
		select {
		case checkouts := <-prepared:
			err := publish(session, in, checkouts)
			if err == nil || session.Err() != nil {
				return nil
			}
			logger.Error("could not push the Session's commits", logging.F("error", err))
			return errors.Join(err, add(errorEvent(err)))
		default:
			return nil
		}
	}
	// abort stops the work first, so that nothing is committed after the push.
	abort := func(cause error) error {
		end(cause)
		if session.Err() == nil {
			<-done
			_ = save() // the Session fails for cause, whatever saving does
			// Show what was running, even when the Session ran out of time.
			cause = errors.Join(cause, flush(session))
		}
		return fail(reasonHarness, cause)
	}
	for {
		select {
		case <-ctx.Done():
			return abort(ctx.Err())
		case <-lost:
			return fail("sandbox_lost", machine.Err())
		case event := <-output:
			if err := add(event); err != nil {
				return abort(err)
			}
			if len(batch) == w.MaxBatch {
				if err := flush(ctx); err != nil {
					return abort(err)
				}
			}
		case <-ticker.C:
			if err := flush(ctx); err != nil {
				return abort(err)
			}
		case result := <-done:
			if ctx.Err() != nil {
				continue
			}
			if machine != nil && machine.Err() != nil {
				return fail("sandbox_lost", machine.Err())
			}
			if err := save(); err != nil && result.Status == "succeeded" {
				result.Status, result.Reason = "failed", reasonPush
			}
			if err := flush(session); err != nil {
				return fail(reasonHarness, err)
			}
			return r.owner.client.finish(session, r.spec.ID, result)
		}
	}
}

// work prepares the sandbox, if there is one, and drives the harness in it.
// It sends to prepared once there are checkouts whose commits must be saved.
func work(ctx context.Context, h Harness, in Input, mask *redact.Masker, steers <-chan string, prepared chan<- *preparation, output chan<- Event) w.FinishSession {
	if in.Sandbox != nil {
		checkouts, err := prepare(ctx, in, mask, output)
		if err != nil {
			in.Logger.Error("could not prepare the Session's sandbox", logging.F("error", err))
			return w.FinishSession{Status: "failed", Reason: failureReason(err)}
		}
		in.WorkDir = checkouts.dir
		prepared <- checkouts
	}
	result, err := drive(ctx, h, in, steers, output)
	if err != nil {
		in.Logger.Error("Session harness failed", logging.F("error", err))
		_ = send(ctx, output, errorEvent(err)) // fails only once the Session is ending
		return w.FinishSession{Status: "failed", Reason: reasonOf(err)}
	}
	return w.FinishSession{Status: "succeeded", Summary: truncateUTF8(mask.Mask(result.Summary), w.MaxSummaryBytes)}
}

func errorEvent(err error) Event {
	return Event{Kind: "error", Body: map[string]any{"error": err.Error()}}
}

// sessionError ends a Session for a reason other than its harness failing.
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
