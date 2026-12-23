package credential

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

var (
	errOffline = errors.New("connection refused")
	errRefused = &controlplane.StatusError{Status: http.StatusConflict, FromControlPlane: true}
)

// fakeControlPlane gives credentials that last a day. Each call first takes
// the next error in errs, if any.
type fakeControlPlane struct {
	controlplane.Client
	mu       sync.Mutex
	errs     []error
	redeemed []string
	renewals []time.Time
}

func (f *fakeControlPlane) next(name string) (w.WorkerCredential, error) {
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return w.WorkerCredential{}, err
	}
	expires := time.Now().Add(24 * time.Hour)
	return w.WorkerCredential{CredentialID: "wcr_" + name, WorkloadToken: "iwt_" + name, ExpiresAt: &expires}, nil
}

func (f *fakeControlPlane) Redeem(_ context.Context, token string) (w.EnrolledWorker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redeemed = append(f.redeemed, token)
	c, err := f.next(token)
	return w.EnrolledWorker{WorkerPoolID: "wpl_1", WorkloadPrincipalID: "prn_1", WorkerCredential: c}, err
}

func (f *fakeControlPlane) Renew(context.Context) (w.WorkerCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renewals = append(f.renewals, time.Now())
	return f.next(fmt.Sprintf("renewed_%d", len(f.renewals)))
}

// restart returns Credentials over the state in path, as a new process has.
func restart(path, token string, cp controlplane.Client) *manager {
	return &manager{
		store: NewFileStore(path), enrolment: NewEnrolmentTokens(token, ""), logger: logging.Nop(),
		public: cp, api: cp, jitter: func() float64 { return 0.5 },
	}
}

func TestEnrolSpendsATokenOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		cp := &fakeControlPlane{errs: []error{errOffline, &controlplane.StatusError{Status: http.StatusNotFound}}}
		m := restart(path, "one", cp)
		require.NoError(t, m.Enrol(t.Context()), "failures the control plane did not answer are retried")
		assert.Equal(t, "iwt_one", m.snapshot().WorkloadToken)
		assert.Len(t, cp.redeemed, 3)

		m = restart(path, "one", cp)
		require.NoError(t, m.Enrol(t.Context()))
		assert.Equal(t, "iwt_one", m.snapshot().WorkloadToken, "a restart uses the stored credential")
		assert.Len(t, cp.redeemed, 3)

		cp.errs = []error{errRefused}
		m = restart(path, "used", cp)
		require.NoError(t, m.Enrol(t.Context()))
		assert.Equal(t, "iwt_one", m.snapshot().WorkloadToken, "a refused token leaves the credential in place")
		require.NoError(t, restart(path, "used", cp).Enrol(t.Context()))
		assert.Len(t, cp.redeemed, 4, "a refused token is not sent again, even after a restart")

		m = restart(path, "two", cp)
		require.NoError(t, m.Enrol(t.Context()))
		assert.Equal(t, "iwt_two", m.snapshot().WorkloadToken, "a new token enrols again")
	})
}

func TestEnrolWithoutACredential(t *testing.T) {
	cp := &fakeControlPlane{}
	require.ErrorIs(t, restart(filepath.Join(t.TempDir(), "state.json"), "", cp).Enrol(t.Context()), ErrNotEnrolled)

	// A state path that cannot be written must not cost the token.
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	m := restart(filepath.Join(t.TempDir(), "missing"), "one", cp)
	m.store = unwritable{}
	require.Error(t, m.Enrol(t.Context()))
	assert.Empty(t, cp.redeemed)
}

type unwritable struct{}

func (unwritable) Load() (State, error) { return State{}, nil }
func (unwritable) Save(State) error     { return errors.New("read-only file system") }

func TestMaintainRenewsAtHalfLifeUntilRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		cp := &fakeControlPlane{}
		m := restart(path, "one", cp)
		require.NoError(t, m.Enrol(t.Context()))
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- m.Maintain(t.Context()) }()

		time.Sleep(12*time.Hour + time.Second)
		synctest.Wait()
		require.Len(t, cp.renewals, 1)
		assert.Equal(t, 12*time.Hour, cp.renewals[0].Sub(start))
		stored, err := m.store.Load()
		require.NoError(t, err)
		assert.Equal(t, "iwt_renewed_1", stored.WorkloadToken)
		assert.Equal(t, "iwt_renewed_1", m.snapshot().WorkloadToken)

		cp.mu.Lock()
		cp.errs = []error{errOffline, errRefused}
		cp.mu.Unlock()
		require.ErrorIs(t, <-done, ErrCredentialLost)
		assert.Len(t, cp.renewals, 3)
		require.ErrorIs(t, restart(path, "one", cp).Enrol(t.Context()), ErrNotEnrolled, "the spent token is remembered")
	})
}

func TestStoppingFinishesARenewalUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		m := restart(path, "one", &fakeControlPlane{})
		require.NoError(t, m.Enrol(t.Context()))
		slow := &slowRenewal{}
		m.api = slow
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- m.Maintain(ctx) }()
		time.Sleep(12*time.Hour + time.Second)
		cancel()
		require.NoError(t, <-done)
		stored, err := m.store.Load()
		require.NoError(t, err)
		assert.Equal(t, "iwt_renewed_1", stored.WorkloadToken, "the control plane has replaced the old token")
	})
}

type slowRenewal struct{ fakeControlPlane }

func (s *slowRenewal) Renew(ctx context.Context) (w.WorkerCredential, error) {
	select {
	case <-ctx.Done():
		return w.WorkerCredential{}, ctx.Err()
	case <-time.After(5 * time.Second):
		return s.fakeControlPlane.Renew(ctx)
	}
}

func TestClientAuthenticatesAndNoticesARefusal(t *testing.T) {
	var elsewhere []string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		elsewhere = append(elsewhere, r.Header.Get("Authorization"))
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/worker/enrolments/redeem":
			assert.Empty(t, r.Header.Get("Authorization"))
			rw.WriteHeader(http.StatusCreated)
			_, _ = rw.Write([]byte(`{"data":{"worker_pool_id":"wpl_1","credential_id":"wcr_1","workload_token":"iwt_1"}}`))
		case "/redirect":
			http.Redirect(rw, r, other.URL, http.StatusTemporaryRedirect)
		case "/proxy":
			rw.WriteHeader(http.StatusUnauthorized)
		case "/refused":
			assert.Equal(t, "Bearer iwt_1", r.Header.Get("Authorization"))
			rw.Header().Set("Content-Type", "application/problem+json")
			rw.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	creds, err := New(Config{
		ControlPlaneURL: server.URL, Store: NewFileStore(filepath.Join(t.TempDir(), "state.json")),
		Enrolment: NewEnrolmentTokens("one", ""), Logger: logging.Nop(),
	})
	require.NoError(t, err)
	get := func(path string) {
		t.Helper()
		resp, err := creds.Client().Get(server.URL + path)
		require.NoError(t, err)
		_ = resp.Body.Close()
	}
	_, err = creds.Client().Get(server.URL + "/refused")
	require.ErrorContains(t, err, "holds no credential")

	require.NoError(t, creds.Enrol(t.Context()))
	lost := creds.(*manager).lost
	get("/redirect")
	assert.Empty(t, elsewhere, "the credential never follows a redirect")
	get("/proxy")
	assert.Empty(t, lost, "a proxy's 401 says nothing about the credential")
	get("/refused")
	require.ErrorIs(t, creds.Maintain(t.Context()), ErrCredentialLost)
}
