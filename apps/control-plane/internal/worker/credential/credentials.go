package credential

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	retryBase = time.Second
	retryCap  = 30 * time.Second
	// minRenewal keeps a wrong clock from turning renewal into a busy loop.
	minRenewal = time.Second
)

// Config configures Credentials.
type Config struct {
	ControlPlaneURL string
	CAFile          string
	Store           Store
	Enrolment       EnrolmentTokens
	Logger          logging.Logger
}

// New returns Credentials for cfg. It makes no request.
func New(cfg Config) (Credentials, error) {
	base, err := baseTransport(cfg.CAFile)
	if err != nil {
		return nil, err
	}
	m := &manager{store: cfg.Store, enrolment: cfg.Enrolment, logger: cfg.Logger, jitter: rand.Float64}
	m.client = newHTTPClient(&authTransport{next: base, manager: m})
	m.public = controlplane.New(cfg.ControlPlaneURL, newHTTPClient(base))
	m.api = controlplane.New(cfg.ControlPlaneURL, m.client)
	return m, nil
}

type manager struct {
	store     Store
	enrolment EnrolmentTokens
	logger    logging.Logger
	client    *http.Client
	public    controlplane.Client // redeem only: no credential yet
	api       controlplane.Client
	jitter    func() float64 // [0, 1)

	mu      sync.Mutex
	current State
	// lost holds why the current credential stopped working. Enrol replaces it.
	lost chan string
}

func (m *manager) Client() *http.Client { return m.client }

func (m *manager) Enrol(ctx context.Context) error {
	st, err := m.store.Load()
	if err != nil {
		return err
	}
	token, err := m.enrolment.Token()
	if err != nil {
		return err
	}
	if token != "" && hashToken(token) != st.EnrolmentTokenSHA256 {
		if st, err = m.redeem(ctx, st, token); err != nil {
			return err
		}
	}
	if !st.hasCredential() {
		return ErrNotEnrolled
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current = st
	m.lost = make(chan string, 1)
	return nil
}

// redeem spends token. A refusal is recorded, so the token is never sent
// again, and leaves any credential the worker already holds in place.
func (m *manager) redeem(ctx context.Context, st State, token string) (State, error) {
	// Find out that the state cannot be saved before spending a token whose
	// credential would then be lost at the next restart.
	if err := m.store.Save(st); err != nil {
		return State{}, err
	}
	var enrolled w.EnrolledWorker
	err := m.exchange(ctx, "redeem the enrolment token", func(ctx context.Context) (err error) {
		enrolled, err = m.public.Redeem(ctx, token)
		return err
	})
	switch {
	case controlplane.Refused(err):
		m.logger.Error("the control plane refused the enrolment token; create a new one for the Worker Pool", logging.F("error", err))
		st.EnrolmentTokenSHA256 = hashToken(token)
		return st, m.store.Save(st)
	case err != nil:
		return State{}, fmt.Errorf("redeem the enrolment token: %w", err)
	}
	st = State{
		OrganizationID: enrolled.OrganizationID, WorkerPoolID: enrolled.WorkerPoolID, WorkloadPrincipalID: enrolled.WorkloadPrincipalID,
		CredentialID: enrolled.CredentialID, WorkloadToken: enrolled.WorkloadToken, ExpiresAt: enrolled.ExpiresAt,
		IssuedAt: time.Now(), EnrolmentTokenSHA256: hashToken(token),
	}
	if err := m.save(ctx, st); err != nil {
		return State{}, err
	}
	m.logger.Info("enrolled", logging.F("worker_pool_id", st.WorkerPoolID), logging.F("workload_principal_id", st.WorkloadPrincipalID))
	return st, nil
}

func (m *manager) Invalidate(reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case m.lost <- reason:
	default: // not enrolled, or already lost
	}
}

func (m *manager) Maintain(ctx context.Context) error {
	m.mu.Lock()
	lost := m.lost
	m.mu.Unlock()
	if lost == nil {
		return ErrNotEnrolled
	}
	for {
		var renew <-chan time.Time
		if st := m.snapshot(); st.ExpiresAt != nil {
			renew = time.After(max(minRenewal, time.Until(m.renewAt(st))))
		}
		select {
		case <-ctx.Done():
			return nil
		case reason := <-lost:
			return m.forget(reason)
		case <-renew:
		}
		err := m.renew(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case controlplane.Refused(err):
			return m.forget(err.Error())
		case err != nil:
			return err
		}
	}
}

// renewAt is halfway through the credential's life, ±5% of it.
func (m *manager) renewAt(st State) time.Time {
	life := st.ExpiresAt.Sub(st.IssuedAt)
	return st.IssuedAt.Add(time.Duration(float64(life) * (0.45 + 0.1*m.jitter())))
}

// renew retries until the control plane answers. It keeps trying past the
// credential's expiry, because the control plane, not this machine's clock,
// decides whether the credential still works.
func (m *manager) renew(ctx context.Context) error {
	var renewed w.WorkerCredential
	err := m.exchange(ctx, "renew the credential", func(ctx context.Context) (err error) {
		renewed, err = m.api.Renew(ctx)
		return err
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.current.CredentialID = renewed.CredentialID
	m.current.WorkloadToken = renewed.WorkloadToken
	m.current.ExpiresAt = renewed.ExpiresAt
	m.current.IssuedAt = time.Now()
	st := m.current
	m.mu.Unlock()
	// The new token is used at once, saved or not: the old one stops working
	// after a short grace period.
	if err := m.save(ctx, st); err != nil {
		return err
	}
	m.logger.Info("renewed the credential", logging.F("credential_id", st.CredentialID), logging.F("expires_at", st.ExpiresAt))
	return nil
}

// forget removes the lost credential, so a restart waits for a new enrolment
// token instead of using it.
func (m *manager) forget(reason string) error {
	m.mu.Lock()
	lost := m.current
	m.current = lost.withoutCredential()
	st := m.current
	m.mu.Unlock()
	m.logger.Error("the credential is no longer valid; create a new enrolment token for the Worker Pool",
		logging.F("reason", reason), logging.F("credential_id", lost.CredentialID))
	if err := m.store.Save(st); err != nil {
		m.logger.Error("could not forget the lost credential", logging.F("error", err))
	}
	return ErrCredentialLost
}

func (m *manager) snapshot() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

// exchange makes a request whose answer carries a credential that is given
// only once, retrying transient failures until ctx ends. A request under way
// when ctx ends is left to finish, since the control plane may already have
// acted on it; the client bounds how long that takes.
func (m *manager) exchange(ctx context.Context, what string, call func(context.Context) error) error {
	return m.retry(ctx, what, func() (bool, error) {
		err := call(context.WithoutCancel(ctx))
		return err != nil && !controlplane.Refused(err), err
	})
}

// save retries until st is stored, because the control plane does not give
// its credential again.
func (m *manager) save(ctx context.Context, st State) error {
	return m.retry(ctx, "save the credential", func() (bool, error) {
		err := m.store.Save(st)
		return err != nil, err
	})
}

// retry repeats attempt with backoff while it asks for another, until ctx
// ends. It always makes one attempt.
func (m *manager) retry(ctx context.Context, what string, attempt func() (again bool, err error)) error {
	for wait := retryBase; ; wait = min(2*wait, retryCap) {
		again, err := attempt()
		if !again {
			return err
		}
		m.logger.Warn("could not "+what+"; retrying", logging.F("error", err), logging.F("in", wait))
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
}
