// Package keys holds the keys a worker uses: its sandbox provider's, and its
// model credentials'. Each is a file on this machine, or is the Worker Pool's,
// which the worker reads from a Secret Store with access that the control plane
// grants (docs/design/worker-keys.md). A file wins over the pool's key.
//
// The pool's keys are kept only in memory.
package keys

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// refreshInterval is how often keys are read again when nothing says that
	// they changed.
	refreshInterval = time.Hour
	retryBase       = 15 * time.Second
	retryCap        = 2 * time.Minute
	// refusedInterval is how often refused keys make the worker read them
	// again. One that is simply wrong is refused at every request.
	refusedInterval = 15 * time.Second
	// grantTimeout and storeTimeout bound a read's two steps. Each store has its
	// own time, so that one that is down does not keep the others' keys back.
	grantTimeout = 45 * time.Second
	storeTimeout = 30 * time.Second
	// leavingLimit is how long a removed sandbox key is kept without a running
	// Session when the sandboxes can't be cleaned up with it, as when the
	// provider no longer accepts it.
	leavingLimit = time.Hour
	// maxNames is how many model credentials a heartbeat may name.
	maxNames = 64
	// maxProblem bounds the reason reported for a key.
	maxProblem = 1000
)

// ErrNoSandboxKey means that this worker has no key for its sandbox provider.
var ErrNoSandboxKey = errors.New("this worker has no key for its sandbox provider yet")

// Options are what New builds Keys from.
type Options struct {
	Config config.Worker
	// Fetch asks the control plane for the pool's keys and access to their
	// stores.
	Fetch  func(context.Context) (w.PoolKeys, error)
	Logger logging.Logger
	// Masker hides keys and grants in the worker's logs.
	Masker *redact.Masker
	// Open opens a store with a grant. It defaults to secretstore's Opener.
	Open func(context.Context, secretstore.StoreSettings, secretstore.Grant, func(string)) (secretstore.Store, error)
}

// Keys are safe for concurrent use.
type Keys struct {
	Options
	wake    chan struct{} // read the keys now
	changed chan struct{} // the keys were read or dropped

	mu sync.Mutex
	// revision is the pool's, and readRevision the one that these keys are of.
	// Both are empty when the pool has none.
	revision, readRevision string
	// known is whether the control plane has said what the revision is, and
	// settled whether the worker has tried to read the keys since.
	known, settled bool
	// lastRefused is when a refused key last made the worker read them all, or
	// will.
	lastRefused time.Time
	// reading, while the keys are being read or are about to be, is closed
	// once they were.
	reading chan struct{}
	pool    map[name]poolKey
	// leaving is a sandbox key the worker no longer starts sandboxes with, but
	// still needs to delete those that are left. It has been idle, with no
	// Session running, since leavingIdle.
	leaving     string
	leavingIdle time.Time
}

// name identifies a key within a pool.
type name struct {
	purpose w.PoolKeyPurpose
	name    string
}

// poolKey is a key of the pool's. Its value is empty when the worker could not
// read it.
type poolKey struct {
	w.PoolKey
	value   string
	readAt  time.Time
	problem string
}

// New returns the keys that are files on this machine, until Run reads the
// pool's.
func New(o Options) *Keys {
	if o.Masker == nil {
		o.Masker = redact.NewMasker()
	}
	if o.Open == nil {
		o.Open = func(ctx context.Context, s secretstore.StoreSettings, g secretstore.Grant, mask func(string)) (secretstore.Store, error) {
			opener := secretstore.Opener{
				Addresses:   o.Config.SecretStoreAddresses,
				SessionName: "ivaldi-worker",
				Mask:        mask,
			}
			return opener.Open(ctx, s, g)
		}
	}
	return &Keys{
		Options: o,
		wake:    make(chan struct{}, 1),
		changed: make(chan struct{}, 1),
		pool:    make(map[name]poolKey),
	}
}

// Sandbox returns the sandbox provider's key.
func (k *Keys) Sandbox() (string, error) {
	if k.Config.Sandbox.KeyFile() != "" {
		return k.Config.Sandbox.FileKey()
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if key := cmp.Or(k.pool[name{purpose: w.PoolKeySandboxProvider}].value, k.leaving); key != "" {
		return key, nil
	}
	return "", ErrNoSandboxKey
}

// SandboxReady reports whether the worker can start sandboxes.
func (k *Keys) SandboxReady() bool {
	if k.Config.Sandbox.Kind() == "" || k.Config.Sandbox.KeyFile() != "" {
		return true
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.pool[name{purpose: w.PoolKeySandboxProvider}].value != ""
}

// SandboxUsable reports whether the worker can call its sandbox provider, if
// only to delete sandboxes with a key that was removed.
func (k *Keys) SandboxUsable() bool {
	if k.SandboxReady() {
		return true
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.leaving != ""
}

// SandboxesDeleted says that no sandbox is left that needs a removed key.
func (k *Keys) SandboxesDeleted() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.leaving != "" {
		k.dropLeaving()
	}
}

// dropLeaving forgets the removed sandbox key. The caller holds mu.
func (k *Keys) dropLeaving() {
	k.Masker.Remove(k.leaving)
	k.leaving, k.leavingIdle = "", time.Time{}
}

// Settled reports whether the worker has read its pool's keys, or tried to. A
// Session claimed earlier could need a key that is about to arrive.
func (k *Keys) Settled() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.settled
}

// Model returns the named model credential with its key, or an error matching
// config.ErrModelCredential.
func (k *Keys) Model(credential string) (config.ModelCredential, string, error) {
	if _, ok := k.Config.ModelCredentials[credential]; ok {
		return k.Config.ModelKey(credential)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	key, ok := k.pool[name{w.PoolKeyModel, credential}]
	switch {
	case !ok:
		return config.ModelCredential{}, "", fmt.Errorf("%w: neither the worker nor its Worker Pool has %q", config.ErrModelCredential, credential)
	case key.value == "":
		return config.ModelCredential{}, "", fmt.Errorf("%w: %s: %s", config.ErrModelCredential, credential, key.problem)
	}
	return config.ModelCredential{BaseURL: key.BaseURL, Header: key.Header}, key.value, nil
}

// ModelNames lists the model credentials that the worker has a key for.
func (k *Keys) ModelNames() []string {
	names := slices.AppendSeq([]string{}, maps.Keys(k.Config.ModelCredentials))
	k.mu.Lock()
	defer k.mu.Unlock()
	for n, key := range k.pool {
		if n.purpose == w.PoolKeyModel && key.value != "" && !k.fromFile(n) {
			names = append(names, n.name)
		}
	}
	slices.Sort(names)
	return names[:min(len(names), maxNames)]
}

// fromFile reports whether a file on this machine holds the key.
func (k *Keys) fromFile(n name) bool {
	if n.purpose == w.PoolKeySandboxProvider {
		return k.Config.Sandbox.KeyFile() != ""
	}
	_, ok := k.Config.ModelCredentials[n.name]
	return ok
}

// Report describes the keys for a heartbeat, never their values.
func (k *Keys) Report() *w.PoolKeysReport {
	k.mu.Lock()
	defer k.mu.Unlock()
	report := &w.PoolKeysReport{Revision: k.readRevision, Keys: []w.PoolKeyStatus{}}
	if k.Config.Sandbox.KeyFile() != "" {
		report.Keys = append(report.Keys, fileStatus(w.PoolKeySandboxProvider, ""))
	}
	for credential := range k.Config.ModelCredentials {
		status := fileStatus(w.PoolKeyModel, credential)
		if k.Config.ModelCredentials[credential].Auth == config.AWSIAM {
			status.Source = config.AWSIAM
		}
		report.Keys = append(report.Keys, status)
	}
	for n, key := range k.pool {
		if k.fromFile(n) {
			continue
		}
		status := w.PoolKeyStatus{
			Purpose: n.purpose,
			Name:    n.name,
			Source:  w.KeyFromPool,
			Ready:   key.value != "",
			Problem: key.problem,
		}
		if status.Ready {
			status.ReadAt = &key.readAt
			if n.purpose == w.PoolKeySandboxProvider && k.Config.Sandbox.Kind() == "" {
				status.Ready, status.Problem = false, "this worker does not set worker.sandbox.provider"
			}
		}
		report.Keys = append(report.Keys, status)
	}
	// Why the worker takes no Sessions, when no key is set for the provider.
	if _, set := k.pool[name{purpose: w.PoolKeySandboxProvider}]; !set && k.Config.Sandbox.Kind() != "" && k.Config.Sandbox.KeyFile() == "" {
		report.Keys = append(report.Keys, w.PoolKeyStatus{
			Purpose: w.PoolKeySandboxProvider,
			Source:  w.KeyFromPool,
			Problem: "the worker has no key for its sandbox provider",
		})
	}
	slices.SortFunc(report.Keys, func(a, b w.PoolKeyStatus) int {
		return cmp.Or(cmp.Compare(b.Purpose, a.Purpose), cmp.Compare(a.Name, b.Name))
	})
	return report
}

func fileStatus(purpose w.PoolKeyPurpose, credential string) w.PoolKeyStatus {
	return w.PoolKeyStatus{Purpose: purpose, Name: credential, Source: w.KeyFromFile, Ready: true}
}

// Changed receives after the keys were read or dropped.
func (k *Keys) Changed() <-chan struct{} { return k.changed }

// Heartbeat takes the revision that the control plane answered a heartbeat
// with, and how many Sessions run here. An empty revision means that the pool
// has no keys.
func (k *Keys) Heartbeat(revision string, sessions int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case k.leaving == "" || sessions > 0:
		k.leavingIdle = time.Time{}
	case k.leavingIdle.IsZero():
		k.leavingIdle = time.Now()
	case time.Since(k.leavingIdle) >= leavingLimit:
		k.dropLeaving()
	}
	if k.known && revision == k.revision {
		return
	}
	k.known, k.revision = true, revision
	if revision != "" {
		signal(k.wake)
		return
	}
	k.settled, k.readRevision = true, ""
	if len(k.pool) > 0 {
		k.replace(nil)
		signal(k.changed)
	}
}

// Refused says that a provider refused a key, which may have been replaced in
// its store. The worker then reads the keys again, once refusedInterval has
// passed since the last time. What it returns is closed when they were read, or
// at once when the pool has none.
func (k *Keys) Refused() <-chan struct{} {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.reading == nil && k.revision != "" {
		k.reading = make(chan struct{})
		wait := max(0, refusedInterval-time.Since(k.lastRefused))
		k.lastRefused = time.Now().Add(wait)
		time.AfterFunc(wait, func() { signal(k.wake) })
	}
	if k.reading != nil {
		return k.reading
	}
	done := make(chan struct{})
	close(done)
	return done
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default: // it is already set
	}
}

// Run reads the pool's keys when they change, every refreshInterval, and again
// soon after a failure, until ctx ends.
func (k *Keys) Run(ctx context.Context) {
	retry := retryBase
	for {
		wait := refreshInterval
		if k.poolHasKeys() {
			// This read answers a wake that came before it.
			select {
			case <-k.wake:
			default:
			}
			if k.read(ctx) {
				retry = retryBase
			} else {
				wait = retry
				retry = min(2*retry, retryCap)
			}
		}
		k.doneReading() // also when the pool's keys were removed meanwhile
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-k.wake:
			retry = retryBase
		case <-timer.C:
		}
		timer.Stop()
		if ctx.Err() != nil {
			return
		}
	}
}

func (k *Keys) doneReading() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.reading != nil {
		close(k.reading)
		k.reading = nil
	}
}

func (k *Keys) poolHasKeys() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.revision != ""
}

// read reads every key of the pool's that no file overrides, and reports
// whether it got them all. A key it cannot read stays as it was when only the
// control plane or the store could not be reached.
func (k *Keys) read(ctx context.Context) bool {
	k.mu.Lock()
	before := k.revision
	if k.reading == nil {
		k.reading = make(chan struct{})
	}
	k.mu.Unlock()
	defer signal(k.changed)

	fetching, cancel := context.WithTimeout(ctx, grantTimeout)
	granted, err := k.Fetch(fetching)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			k.Logger.Warn("could not ask for access to the Worker Pool's keys", logging.F("error", err))
		}
		k.mu.Lock()
		defer k.mu.Unlock()
		k.settled = true
		return false
	}
	values, done := k.fetchValues(ctx, granted)
	defer done()

	all := true
	read := make(map[name]poolKey, len(granted.Keys))
	for i, key := range granted.Keys {
		n := name{key.Purpose, key.Name}
		if k.fromFile(n) {
			continue
		}
		err := values[i].err
		if err == nil {
			read[n] = poolKey{PoolKey: key, value: values[i].value, readAt: time.Now().UTC()}
			continue
		}
		all = false
		problem := k.Masker.Mask(err.Error())
		k.Logger.Warn("could not read a key of the Worker Pool's", logging.F("purpose", key.Purpose),
			logging.F("name", key.Name), logging.F("secret_store_id", key.StoreID), logging.F("error", problem))
		k.mu.Lock()
		kept := k.pool[n]
		k.mu.Unlock()
		if !transient(err) || kept.value == "" {
			kept = poolKey{PoolKey: key}
		}
		kept.problem = strings.ToValidUTF8(problem[:min(len(problem), maxProblem)], "")
		read[n] = kept
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.revision != before && k.revision != granted.Revision {
		// A heartbeat said meanwhile that the pool's keys changed. What was read
		// may have been removed, and the heartbeat has asked for a new read.
		return true
	}
	k.revision, k.readRevision, k.settled = granted.Revision, granted.Revision, true
	k.replace(read)
	return all
}

type keyValue struct {
	value string
	err   error
}

// fetchValues reads the granted keys from their stores, in the order of
// granted.Keys. The stores are read at the same time, each within storeTimeout.
// The caller calls done when it has masked the values itself.
func (k *Keys) fetchValues(ctx context.Context, granted w.PoolKeys) (values []keyValue, done func()) {
	values = make([]keyValue, len(granted.Keys))
	for i := range values {
		values[i].err = errors.New("the control plane did not describe the key's secret store")
	}
	stores := make([]*openStore, len(granted.Stores))
	var reads sync.WaitGroup
	for i, s := range granted.Stores {
		reads.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, storeTimeout)
			defer cancel()
			stores[i] = k.open(ctx, s)
			for j, key := range granted.Keys {
				if key.StoreID == s.Settings.ID && !k.fromFile(name{key.Purpose, key.Name}) {
					values[j].value, values[j].err = stores[i].get(ctx, key)
				}
			}
		})
	}
	reads.Wait()
	return values, func() {
		for _, s := range stores {
			k.Masker.Remove(s.secrets...)
		}
	}
}

// replace swaps the pool's keys for read. The caller holds mu.
func (k *Keys) replace(read map[name]poolKey) {
	for _, key := range read {
		k.Masker.Add(key.value)
	}
	sandbox := name{purpose: w.PoolKeySandboxProvider}
	if old := k.pool[sandbox].value; old != "" && read[sandbox].value == "" && k.leaving == "" {
		k.Masker.Add(old)
		k.leaving = old
	}
	for _, key := range k.pool {
		k.Masker.Remove(key.value)
	}
	k.pool = read
}

// openStore is a store that was granted, or why it cannot be read.
type openStore struct {
	store secretstore.Store
	err   error
	// secrets are masked while the store is open.
	secrets []string
}

// errUnreachable marks a refusal that says nothing about the key.
type errUnreachable struct{ error }

func transient(err error) bool {
	var unreachable errUnreachable
	return errors.As(err, &unreachable) || secretstore.Transient(err)
}

func (k *Keys) open(ctx context.Context, s w.PoolKeyStore) *openStore {
	out := &openStore{}
	if s.Refused != "" {
		out.err = errors.New(s.Refused)
		if s.Transient {
			out.err = errUnreachable{out.err}
		}
		return out
	}
	grant := secretstore.Grant{JWT: s.JWT}
	if s.Credential != nil {
		credential := secretstore.Credential(*s.Credential)
		grant.Credential = &credential
	}
	mask := func(secret string) {
		k.Masker.Add(secret)
		out.secrets = append(out.secrets, secret)
	}
	for _, secret := range grant.Secrets() {
		mask(secret)
	}
	out.store, out.err = k.Open(ctx, s.Settings, grant, mask)
	return out
}

func (s *openStore) get(ctx context.Context, key w.PoolKey) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	value, err := s.store.Get(ctx, secretstore.Ref{Path: key.Path, Field: key.Field, Version: key.Version})
	if err != nil {
		return "", err
	}
	parsed, err := config.ParseKey(value.Value)
	if config.IsClaudeToken(parsed) {
		return "", errors.New("a Claude subscription token must be a personal worker credential")
	}
	return parsed, err
}
