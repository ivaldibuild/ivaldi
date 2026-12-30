package worker

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/credential"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/models"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// enrolRetry is how often a worker without a credential looks for a new
	// enrolment token.
	enrolRetry = 30 * time.Second
	// defaultHeartbeat applies until the control plane sends its interval.
	defaultHeartbeat = 30 * time.Second
	// maxInboxWait bounds the wait the control plane asks for.
	maxInboxWait = 30 * time.Second

	retryBase = time.Second
	retryCap  = 30 * time.Second
	// emptyPollPause spaces out polls that come back empty without waiting,
	// as they do while the control plane shuts down.
	emptyPollPause = time.Second

	// claimInterval is how often a worker with a free slot looks for a Session
	// that no message told it of.
	claimInterval = time.Minute
)

// Options are what New builds a Worker from.
type Options struct {
	Version      string
	Credentials  credential.Credentials
	ControlPlane controlplane.Client
	// Handlers are those besides the ones of Sessions.
	Handlers []Handler
	Logger   logging.Logger
	// Outbound is the sandbox provider's, or "" without a provider.
	Outbound string
	// Sessions runs Sessions here. It is nil without a sandbox provider.
	Sessions *Sessions
	// Keys are the sandbox provider's and the models'.
	Keys *keys.Keys
	// Models lists the models that Keys can use. It is nil when nothing should.
	Models *models.Models
	// Sandboxes is the sandbox provider, whose sandboxes of ended Sessions the
	// worker deletes. It is nil without a provider.
	Sandboxes sandbox.Provider
	// SessionStatuses says which Sessions have ended. Sandboxes requires it.
	SessionStatuses SessionStatuses
}

// New returns a Worker. ControlPlane must authenticate with Credentials.
func New(o Options) Worker {
	k := &worker{
		version:          o.Version,
		creds:            o.Credentials,
		cp:               o.ControlPlane,
		logger:           o.Logger,
		ready:            &readiness{},
		outbound:         o.Outbound,
		sessions:         o.Sessions,
		activeSessionIDs: func() []string { return []string{} },
		keys:             o.Keys,
		models:           o.Models,
	}
	handlers := o.Handlers
	if o.Sessions != nil {
		handlers = slices.Concat(handlers, o.Sessions.handlers())
		k.activeSessionIDs = o.Sessions.ActiveSessionIDs
		o.Sessions.keys = o.Keys
	}
	if o.Sandboxes != nil {
		k.reaper = &reaper{
			sandboxes:        o.Sandboxes,
			ready:            o.Keys.SandboxUsable,
			clean:            o.Keys.SandboxesDeleted,
			statuses:         o.SessionStatuses,
			activeSessionIDs: k.activeSessionIDs,
			logger:           o.Logger,
		}
	}
	k.handlers = NewHandlers(handlers...)
	return k
}

type worker struct {
	version  string
	creds    credential.Credentials
	cp       controlplane.Client
	handlers Handlers
	logger   logging.Logger
	ready    *readiness

	outbound         string
	sessions         *Sessions // or nil
	activeSessionIDs func() []string
	keys             *keys.Keys
	models           *models.Models // or nil
	// reaper is nil without a sandbox provider.
	reaper *reaper
}

func (k *worker) HealthHandler() http.Handler { return k.ready.handler() }

func (k *worker) Run(ctx context.Context) error {
	// Sessions outlive a lost credential, but not the worker.
	if k.sessions != nil {
		defer k.sessions.close()
	}
	waiting := false
	for {
		err := k.creds.Enrol(ctx)
		if err == nil {
			waiting = false
			err = k.work(ctx)
		}
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, credential.ErrCredentialLost):
			// Already logged, with the reason.
		case errors.Is(err, credential.ErrNotEnrolled):
			if !waiting {
				k.logger.Warn("waiting for an enrolment token", logging.F("checking_every", enrolRetry))
				waiting = true
			}
		default:
			k.logger.Error("could not start working; retrying", logging.F("error", err), logging.F("in", enrolRetry))
		}
		if !sleep(ctx, enrolRetry) {
			return nil
		}
	}
}

// work keeps the credential, heartbeats, reads the inbox, and deletes sandboxes
// left behind, until ctx ends or the credential is lost.
func (k *worker) work(ctx context.Context) error {
	k.ready.setEnrolled(true)
	defer k.ready.reset()
	group, ctx := errgroup.WithContext(ctx)
	// The control plane sends nothing before the first heartbeat says what
	// this worker handles, and that heartbeat's answer says how to poll.
	// Claiming waits for it too: a claimed Session's queued steers can only be
	// sent to a worker that said it handles them.
	inboxWait := make(chan time.Duration, 1)
	group.Go(func() error { return k.creds.Maintain(ctx) })
	group.Go(func() error { k.heartbeats(ctx, inboxWait); return nil })
	group.Go(func() error { k.keys.Run(ctx); return nil })
	if k.reaper != nil {
		group.Go(func() error { k.reaper.run(ctx); return nil })
	}
	group.Go(func() error {
		select {
		case <-ctx.Done():
		case wait := <-inboxWait:
			if k.sessions != nil {
				group.Go(func() error { k.sessions.claims(ctx); return nil })
			}
			if k.models != nil {
				group.Go(func() error { k.models.Run(ctx); return nil })
			}
			k.inbox(ctx, wait)
		}
		return nil
	})
	return group.Wait()
}

// heartbeats sends the inbox wait once, after the first success.
func (k *worker) heartbeats(ctx context.Context, inboxWait chan<- time.Duration) {
	beat := w.Heartbeat{WorkerVersion: k.version, Contracts: k.handlers.Contracts(), Outbound: k.outbound}
	interval, retry, first := defaultHeartbeat, retryBase, true
	var keysChanged bool
	for {
		// Renewing the leases here keeps a Session whose setup is quiet. An
		// explicit empty list lets those held before a restart expire.
		ids := k.activeSessionIDs()
		beat.ActiveSessionIDs = &ids
		beat.ModelCredentials = new(k.keys.ModelNames())
		beat.PoolKeys = k.keys.Report()
		if k.sessions != nil {
			beat.FreeSlots = new(k.sessions.freeSlots())
			beat.ModelRoutes = new(k.sessions.routes(*beat.ModelCredentials))
		}
		intervals, err := k.cp.Heartbeat(ctx, beat)
		next := interval
		if err != nil {
			next = min(retry, interval)
			retry = min(2*retry, retryCap)
			k.failed(ctx, "heartbeat failed", err, next)
		} else {
			if intervals.HeartbeatIntervalSeconds > 0 {
				interval = time.Duration(intervals.HeartbeatIntervalSeconds) * time.Second
			}
			next, retry = interval, retryBase
			k.ready.beat(interval)
			k.keys.Heartbeat(intervals.PoolKeysRevision, len(ids))
			if keysChanged && k.sessions != nil {
				// Claim uses the routes in the last successful heartbeat.
				k.sessions.notify()
			}
			keysChanged = false
			if first {
				first = false
				inboxWait <- min(time.Duration(max(0, intervals.InboxWaitSeconds))*time.Second, maxInboxWait)
			}
		}
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-k.keys.Changed():
			// Report the keys now. Keep the wake-up pending across retries.
			keysChanged = true
		}
		timer.Stop()
		if ctx.Err() != nil {
			return
		}
	}
}

// inbox handles messages in sequence order. The cursor lives only in memory:
// after a restart, polling from zero returns exactly the messages not yet
// acknowledged, which handlers must tolerate seeing again.
func (k *worker) inbox(ctx context.Context, wait time.Duration) {
	k.logger.Info("polling the inbox", logging.F("contracts", k.handlers.Contracts()))
	k.ready.setPolling(true)
	var after int64
	hold, retry := wait, retryBase
	for ctx.Err() == nil {
		started := time.Now()
		messages, err := k.cp.Poll(ctx, after, hold)
		if err != nil {
			k.ready.setPolling(false)
			if controlplane.HasStatus(err, http.StatusUnprocessableEntity) {
				// The control plane never issued this sequence, for example
				// because its database was restored from a backup.
				after = 0
			}
			k.failed(ctx, "could not poll the inbox", err, retry)
			sleep(ctx, retry)
			retry = min(2*retry, retryCap)
			// Ask for an answer at once, so readiness recovers with the
			// connection rather than a whole wait later.
			hold = 0
			continue
		}
		k.ready.setPolling(true)
		hold, retry = wait, retryBase
		for _, m := range messages {
			if ctx.Err() != nil {
				return
			}
			if err := k.handlers.handle(ctx, m); err != nil {
				k.logger.Error("could not handle an inbox message", logging.F("error", err), logging.F("message_id", m.ID),
					logging.F("type", m.Type), logging.F("contract_version", m.ContractVersion))
			}
			after = m.Sequence
		}
		if len(messages) == 0 && time.Since(started) < emptyPollPause {
			sleep(ctx, emptyPollPause)
		}
	}
}

// failed logs a failed request. The control plane answers 403 when the
// credential no longer belongs to an active worker, such as one whose Worker
// Pool was archived.
func (k *worker) failed(ctx context.Context, msg string, err error, retryIn time.Duration) {
	if ctx.Err() != nil {
		return
	}
	k.logger.Warn(msg, logging.F("error", err), logging.F("retry_in", retryIn))
	if controlplane.HasStatus(err, http.StatusForbidden) {
		k.creds.Invalidate(err.Error())
	}
}

// sleep reports whether ctx is still live after d.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
