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
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// SessionOptions are what NewSessions builds Sessions from.
type SessionOptions struct {
	Client Client
	Logger logging.Logger
	// Harnesses are keyed by the name that an Agent's configuration uses.
	Harnesses map[string]Harness
	Machines  sandbox.Config
	Proxy     NewProxy
	// Max is how many Sessions run at once.
	Max int
}

// Sessions claims Sessions from the Worker Pool and runs each in a sandbox of
// its own.
type Sessions struct {
	SessionOptions
	keys *keys.Keys // set by New
	// claiming is held from a claim's request until its Session is in active.
	// Messages for that Session can arrive before the answer to the claim.
	claiming sync.Mutex
	// wake says that there may be a Session to claim and a slot for it.
	wake chan struct{}
	// quit is closed when the worker stops.
	quit    chan struct{}
	running sync.WaitGroup

	mu     sync.Mutex
	active map[string]*Run // each holds a slot until its sandbox is deleted
}

func NewSessions(o SessionOptions) *Sessions {
	return &Sessions{
		SessionOptions: o,
		wake:           make(chan struct{}, 1),
		quit:           make(chan struct{}),
		active:         make(map[string]*Run),
	}
}

// ActiveSessionIDs lists the Sessions whose sandboxes are held here. It is
// never nil, because the heartbeat of a restarted worker must say that it
// holds none.
func (s *Sessions) ActiveSessionIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.active))
	for id := range s.active {
		ids = append(ids, id)
	}
	return ids
}

// freeSlots is 0 while the worker has no key to start a sandbox with.
func (s *Sessions) freeSlots() int32 {
	if !s.keys.SandboxReady() {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return int32(max(0, s.Max-len(s.active)))
}

// notify makes claims look for work now.
func (s *Sessions) notify() {
	select {
	case s.wake <- struct{}{}:
	default: // it is about to look anyway
	}
}

// claims starts queued Sessions while there is a free slot, until ctx ends. A
// work_available message only wakes it: the message is acknowledged before its
// Session is claimed, and may come while every slot is taken, so claims also
// looks when a Session ends and every claimInterval.
func (s *Sessions) claims(ctx context.Context) {
	retry := retryBase
	for {
		wait := claimInterval
		if s.freeSlots() > 0 && s.keys.Settled() {
			run, err := s.claim(ctx)
			switch {
			case run != nil:
				s.start(ctx, run)
				retry = retryBase
				continue
			case err != nil && ctx.Err() == nil:
				wait = retry
				retry = min(2*retry, retryCap)
				s.Logger.Warn("could not claim a Session", logging.F("error", err), logging.F("retry_in", wait))
			default:
				retry = retryBase
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-timer.C:
		}
		timer.Stop()
		if ctx.Err() != nil {
			return
		}
	}
}

// claim returns nil when no Session is queued.
func (s *Sessions) claim(ctx context.Context) (*Run, error) {
	s.claiming.Lock()
	defer s.claiming.Unlock()
	spec, err := s.Client.Claim(ctx)
	if err != nil || spec == nil {
		return nil, err
	}
	run := &Run{owner: s, spec: *spec, stop: make(chan struct{}), steers: make(chan steer, 64), seen: make(map[string]bool)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active[spec.ID] = run
	return run, nil
}

// start runs the Session past the end of ctx: only a person or close ends it.
func (s *Sessions) start(ctx context.Context, run *Run) {
	s.running.Go(func() {
		// Execute logs its own error, masked.
		_ = run.ExecuteInSandbox(context.WithoutCancel(ctx), s.Harnesses[run.spec.Harness], s.Machines, s.Proxy)
		s.notify()
	})
}

// close ends every Session, saving its commits, and returns once the
// sandboxes are deleted. Nothing may be claimed after it is called.
func (s *Sessions) close() {
	close(s.quit)
	s.running.Wait()
}

// Run is a claimed Session.
type Run struct {
	owner  *Sessions
	spec   w.ClaimedSession
	stop   chan struct{}
	steers chan steer

	// The owner's mu guards what follows.
	stopped bool
	seen    map[string]bool // steers, by message ID
}

// control passes a message to the Session it is for. One that has ended here
// needs none.
func (s *Sessions) control(m w.Message) error {
	var ctrl w.Control
	if m.ID == "" || json.Unmarshal(m.Body, &ctrl) != nil || ctrl.SessionID == "" {
		return errors.New("invalid Session message")
	}
	s.claiming.Lock()
	defer s.claiming.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.active[ctrl.SessionID]
	if r == nil || r.stopped || r.seen[m.ID] {
		return nil
	}
	if m.Type == typeStop {
		r.stopped = true
		close(r.stop)
		return nil
	}
	select {
	case r.steers <- steer{text: ctrl.Message, answers: ctrl.QuestionID, decision: ctrl.Decision}:
		r.seen[m.ID] = true
		return nil
	default:
		return errors.New("Session steering queue full")
	}
}

// Message types that Sessions handles.
const (
	// typeWork is a hint to claim. Advertising version 2 tells the control plane
	// that a Session may continue a pull request on a branch that exists.
	typeWork  = "work_available"
	typeSteer = "steer"
	// typeAnswer is a steer that answers the Session's question, or in version 2
	// decides on its plan. Advertising it tells the control plane that the
	// Session may ask one.
	typeAnswer = "answer"
	typeStop   = "stop"
)

// handlers are Sessions' part of the inbox.
func (s *Sessions) handlers() []Handler {
	return []Handler{
		sessionHandler{typeWork, []int32{1, 2}, func(w.Message) error { s.notify(); return nil }},
		sessionHandler{typeSteer, []int32{1}, s.control},
		sessionHandler{typeAnswer, []int32{1, 2}, s.control},
		sessionHandler{typeStop, []int32{1}, s.control},
	}
}

type sessionHandler struct {
	kind     string
	versions []int32
	handle   func(w.Message) error
}

func (h sessionHandler) Type() string                                { return h.kind }
func (h sessionHandler) Versions() []int32                           { return h.versions }
func (h sessionHandler) Handle(_ context.Context, m w.Message) error { return h.handle(m) }

// Execute runs the scripted harness without provisioning a machine.
func (r *Run) Execute(ctx context.Context, h Harness) error {
	return r.execute(ctx, h, nil)
}

// routes advertises combinations rather than independent lists. The same
// credential name can point to different services on different workers.
func (s *Sessions) routes(names []string) []w.ModelRoute {
	routes := []w.ModelRoute{}
	for _, name := range names {
		c, _, err := s.keys.Model(name)
		if err != nil {
			continue
		}
		if s.Harnesses["opencode"] != nil && c.BedrockRegion() == "" && c.Auth != config.ClaudeSubscription {
			routes = append(routes, w.ModelRoute{Harness: "opencode", Credential: name})
		}
		if provider := c.ClaudeProvider(); s.Harnesses["claude-code"] != nil && provider != "" {
			routes = append(routes, w.ModelRoute{Harness: "claude-code", Provider: provider, Credential: name, OwnerPrincipalID: c.OwnerPrincipalID})
		}
	}
	return routes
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
		spec := sandbox.Spec{SessionID: in.Session.ID, Profile: in.Session.Profile, Waiting: waitingTime(in.Session)}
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
	mask := redact.NewMasker()
	logger := redact.NewMaskingLogger(logging.With(r.owner.Logger, logging.F("session_id", r.spec.ID)), mask)
	logger.Info("running a Session", logging.F("agent_id", r.spec.AgentID), logging.F("model", r.spec.Model))
	session, cancel := context.WithCancel(session)
	defer cancel()
	defer func() {
		switch {
		case session.Err() != nil:
			logger.Info("the Session was stopped")
		case err != nil && reasonOf(err) == reasonStopped:
			logger.Info("the Session ended because the worker was stopped")
		case err != nil:
			logger.Error("the Session failed", logging.F("error", err))
		}
	}()
	go func() {
		select {
		case <-session.Done():
		case <-r.stop:
			cancel()
		}
	}()
	if mode := r.spec.Mode; mode != "" && mode != "direct" && mode != w.ModePlanFirst {
		return r.fail(session, session, reasonMode, fmt.Errorf("this worker cannot run Sessions with the mode %q", mode))
	}
	if h == nil {
		return r.fail(session, session, reasonUnknown, fmt.Errorf("this worker has no harness %q", r.spec.Harness))
	}
	// ctx also ends, with a sessionError as its cause, when the Session must
	// fail whatever it is doing. The failure is still reported on session.
	ctx, end := context.WithCancelCause(session)
	defer end(nil)
	go func() {
		select {
		case <-ctx.Done():
		case <-r.owner.quit:
			end(&sessionError{reasonStopped, errors.New("the worker was stopped")})
		}
	}()
	fail := func(reason string, cause error) error { return r.fail(session, ctx, reason, cause) }
	var limit *timeLimit
	if longest := r.spec.Profile.MaxDuration; longest != "" {
		d, err := time.ParseDuration(longest)
		if err != nil {
			return fail("sandbox_failed", fmt.Errorf("max_duration: %w", err))
		}
		limit = newTimeLimit(d, func() {
			end(&sessionError{"timed_out", fmt.Errorf("the Session ran past its maximum duration, %s", longest)})
		})
		defer limit.pause()
	}

	creds := &credentials{mask: mask, client: r.owner.Client, id: r.spec.ID}
	delay, err := creds.refresh(ctx)
	if err != nil {
		if refused, ok := errors.AsType[*repositoryPermissionError](err); ok {
			r.explain(ctx, logger, refused.detail)
		}
		return fail(credentialsReason(err), err)
	}
	go func() {
		if err := creds.maintain(ctx, delay); err != nil {
			end(&sessionError{credentialsReason(err), err})
		}
	}()

	in := Input{Session: r.spec, Prompt: prompt(r.spec), Logger: logger, Credentials: creds.get, Mask: mask.Add, limit: limit, plan: newPlanGate(r.spec)}
	if waitingTime(r.spec) > 0 {
		in.question = r.question
	}
	if r.owner.keys != nil && r.spec.Harness == "claude-code" {
		credential, _, err := r.owner.keys.Model(r.spec.ModelCredential)
		if err != nil {
			return fail("model_credential_missing", err)
		}
		in.ModelRegion = credential.BedrockRegion()
	}
	var lost <-chan struct{}
	var machine *sandbox.Machine
	if open != nil {
		// ctx ends the opening, but not the machine: the harness in it is still
		// interrupted, and commits are pushed from it when the Session has
		// failed.
		life, release := context.WithCancel(context.WithoutCancel(session))
		defer release()
		opened := context.AfterFunc(ctx, release)
		machine, err = open(life, in)
		opened()
		if err != nil {
			reason := "sandbox_failed"
			switch {
			case errors.Is(err, config.ErrModelCredential):
				reason = "model_credential_missing"
			case errors.Is(err, sandbox.ErrKeyRefused):
				reason = "sandbox_key_refused"
			}
			return fail(reason, err)
		}
		defer func() {
			if err := machine.Close(); err != nil {
				logger.Error("could not delete the Session's sandbox", logging.F("error", err))
			}
		}()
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
	var batch []w.WorkerEvent
	flush := func(ctx context.Context) error {
		for len(batch) > 0 {
			next := batch[:min(len(batch), w.MaxBatch)]
			err := r.owner.Client.upload(ctx, r.spec.ID, w.EventBatch{Events: next, Stopped: session.Err() != nil})
			if err != nil && ctx.Err() != nil {
				return err // abort sends these again, or later ones would be refused
			}
			batch = batch[len(next):]
			if err != nil {
				return err
			}
		}
		return nil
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
	// save pushes the Session's commits, unless a person stopped it or has not
	// approved its plan.
	save := func() error {
		if !in.MayPush() {
			return nil
		}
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
	// drain keeps the work's last events until it has ended.
	drain := func() (err error) {
		for {
			select {
			case event := <-output:
				err = errors.Join(err, add(event))
			case <-done:
				return err
			}
		}
	}
	// abort stops the work first, so that nothing is committed after the push
	// and the last call to the model is counted.
	abort := func(cause error) error {
		end(cause)
		drained := drain()
		if session.Err() != nil {
			// The control plane has already ended the Session.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(session), stopTimeout)
			defer cancel()
			if err := errors.Join(drained, flush(ctx)); err != nil {
				logger.Warn("could not report the end of a stopped Session, such as its last cost", logging.F("error", err))
			}
			return session.Err()
		}
		_ = save() // the Session fails for cause, whatever saving does
		// Show what was running, even when the Session ran out of time.
		return fail(reasonHarness, errors.Join(cause, drained, flush(session)))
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
			if err := r.owner.Client.finish(session, r.spec.ID, result); err != nil {
				return err
			}
			logger.Info("the Session ended", logging.F("status", result.Status), logging.F("reason", result.Reason))
			return nil
		}
	}
}

// work prepares the sandbox, if there is one, and drives the harness in it.
// It sends to prepared once there are checkouts whose commits must be saved.
func work(ctx context.Context, h Harness, in Input, mask *redact.Masker, steers <-chan steer, prepared chan<- *preparation, output chan<- Event) w.FinishSession {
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
		if ctx.Err() == nil { // otherwise what ended ctx is logged
			in.Logger.Error("Session harness failed", logging.F("error", err))
			_ = send(ctx, output, errorEvent(err)) // fails only once the Session is ending
		}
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

// credentialsReason is why a Session without credentials failed.
func credentialsReason(err error) string {
	if _, ok := errors.AsType[*repositoryPermissionError](err); ok {
		return "repository_permission_missing"
	}
	return "credentials_failed"
}

// explain shows people text among the Session's events. It is only for a
// Session that has sent none yet, because it numbers its event as the first.
func (r *Run) explain(ctx context.Context, logger logging.Logger, text string) {
	body, err := json.Marshal(map[string]string{"error": text})
	if err == nil {
		event := w.WorkerEvent{Sequence: 1, Kind: "error", Body: body, OccurredAt: time.Now().UTC()}
		err = r.owner.Client.upload(ctx, r.spec.ID, w.EventBatch{Events: []w.WorkerEvent{event}})
	}
	if err != nil {
		logger.Warn("could not send why the Session failed", logging.F("error", err))
	}
}

// fail reports nothing once session has ended, because it was stopped. When
// only ctx has ended, what ended it is the reason rather than its effects.
func (r *Run) fail(session, ctx context.Context, reason string, cause error) error {
	if session.Err() != nil {
		return session.Err()
	}
	if ended, ok := errors.AsType[*sessionError](context.Cause(ctx)); ok {
		reason, cause = ended.reason, ended
	}
	err := r.owner.Client.finish(session, r.spec.ID, w.FinishSession{Status: "failed", Reason: reason})
	if err != nil {
		r.owner.Logger.Error("could not report that the Session failed", logging.F("session_id", r.spec.ID), logging.F("reason", reason), logging.F("error", err))
	}
	return errors.Join(cause, err)
}
