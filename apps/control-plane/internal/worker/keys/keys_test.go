package keys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// fixture is a pool with two keys, in one store.
type fixture struct {
	secretstore.Store
	keys   *Keys
	masker *redact.Masker
	logs   *loggingtest.Recorder

	mu     sync.Mutex // guards what follows
	pool   w.PoolKeys
	values map[string]string // by path
	err    error             // what reading the store fails with
	reads  int
	onGet  func(context.Context, secretstore.Ref) // before each secret is read
}

func (f *fixture) Get(ctx context.Context, ref secretstore.Ref) (secretstore.Value, error) {
	if f.onGet != nil {
		f.onGet(ctx, ref)
	}
	if ctx.Err() != nil {
		return secretstore.Value{}, secretstore.ErrUnavailable
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return secretstore.Value{}, f.err
	}
	value, ok := f.values[ref.Path]
	if !ok {
		return secretstore.Value{}, secretstore.ErrNotFound
	}
	return secretstore.Value{Value: value}, nil
}

// set changes the store or the pool.
func (f *fixture) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func start(t *testing.T, cfg config.Worker) *fixture {
	f := &fixture{
		masker: redact.NewMasker(),
		logs:   loggingtest.NewRecorder(),
		pool: w.PoolKeys{
			Revision: "r1",
			Keys: []w.PoolKey{
				{Purpose: w.PoolKeySandboxProvider, StoreID: "sst_1", Path: "exedev"},
				{Purpose: w.PoolKeyModel, Name: "openai", StoreID: "sst_1", Path: "openai", BaseURL: "https://api.openai.com"},
			},
			Stores: []w.PoolKeyStore{{
				Settings:   secretstore.StoreSettings{ID: "sst_1"},
				Credential: &w.StoreCredential{Token: "minted-token"},
			}},
		},
		values: map[string]string{"exedev": "sandbox-key-1\n", "openai": "openai-key-1"},
	}
	f.keys = New(Options{
		Config: cfg,
		Logger: f.logs,
		Masker: f.masker,
		Fetch: func(context.Context) (w.PoolKeys, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.reads++
			return f.pool, nil
		},
		Open: func(_ context.Context, _ secretstore.StoreSettings, grant secretstore.Grant, _ func(string)) (secretstore.Store, error) {
			assert.Equal(t, "minted-token", grant.Credential.Token)
			assert.Equal(t, "****", f.masker.Mask("minted-token"), "masked while in use")
			return f, nil
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go f.keys.Run(ctx)
	return f
}

// beat answers a heartbeat, and lets the worker act on it.
func (f *fixture) beat(revision string, sessions int) {
	f.keys.Heartbeat(revision, sessions)
	synctest.Wait()
}

func (f *fixture) sandbox(t *testing.T) string {
	key, err := f.keys.Sandbox()
	require.NoError(t, err)
	return key
}

func (f *fixture) model(t *testing.T) string {
	_, key, err := f.keys.Model("openai")
	require.NoError(t, err)
	return key
}

var exedev = config.Worker{Sandbox: config.Sandbox{Provider: config.ProviderExedev}}

func TestReadsThePoolsKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		synctest.Wait()
		assert.Zero(t, f.reads, "nothing is read before a heartbeat says there are keys")
		assert.False(t, f.keys.SandboxReady())
		assert.NotEmpty(t, f.keys.Report().Keys[0].Problem, "it says why it takes no Sessions")

		f.beat("r1", 0)
		assert.True(t, f.keys.Settled() && f.keys.SandboxReady())
		assert.Equal(t, "sandbox-key-1", f.sandbox(t))
		assert.Equal(t, "openai-key-1", f.model(t))
		assert.Equal(t, []string{"openai"}, f.keys.ModelNames())
		assert.Equal(t, "**** ****", f.masker.Mask("sandbox-key-1 openai-key-1"))
		assert.Equal(t, "minted-token", f.masker.Mask("minted-token"), "no longer in use")
		report := f.keys.Report()
		assert.Equal(t, "r1", report.Revision)
		require.Len(t, report.Keys, 2)
		assert.True(t, report.Keys[0].Ready && report.Keys[1].Ready)

		f.beat("r1", 0)
		assert.Equal(t, 1, f.reads, "the same revision")
		f.set(func() { f.values["openai"], f.pool.Revision = "openai-key-2", "r2" })
		f.beat("r2", 0)
		assert.Equal(t, "openai-key-2", f.model(t))
		f.set(func() { f.values["openai"] = "openai-key-3" })
		time.Sleep(refreshInterval)
		synctest.Wait()
		assert.Equal(t, "openai-key-3", f.model(t), "replaced in the store only")
	})
}

func TestARefusedKeyIsReadAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.beat("r1", 0)
		f.set(func() { f.values["openai"] = "openai-key-2" })
		f.keys.Refused()
		<-f.keys.Refused()
		assert.Equal(t, 2, f.reads, "once for both")
		assert.Equal(t, "openai-key-2", f.model(t))

		began := time.Now()
		<-f.keys.Refused()
		assert.Equal(t, 3, f.reads)
		assert.Equal(t, refusedInterval, time.Since(began), "a key that is wrong is not looked for at every request")
	})
}

func TestAKeyOutlivesAnOutageButNotARefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.beat("r1", 0)

		f.set(func() { f.err = secretstore.ErrUnavailable })
		time.Sleep(refreshInterval)
		synctest.Wait()
		assert.Equal(t, "openai-key-1", f.model(t))
		status := f.keys.Report().Keys[1]
		assert.True(t, status.Ready)
		assert.NotEmpty(t, status.Problem)

		f.set(func() { f.err = nil })
		f.set(func() { delete(f.values, "openai") })
		time.Sleep(retryBase)
		synctest.Wait()
		_, _, err := f.keys.Model("openai")
		assert.ErrorIs(t, err, config.ErrModelCredential)
		assert.Empty(t, f.keys.ModelNames())
		assert.Contains(t, f.keys.Report().Keys[1].Problem, secretstore.ErrNotFound.Error())
		assert.True(t, f.keys.SandboxReady(), "the other key is unaffected")

		f.set(func() { f.values["openai"] = "openai-key-2" })
		time.Sleep(4 * retryBase)
		synctest.Wait()
		assert.Equal(t, "openai-key-2", f.model(t), "it looks again on its own")
	})
}

func TestARemovedSandboxKeyLastsUntilTheSessionsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.beat("r1", 1)
		f.beat("", 1)
		assert.False(t, f.keys.SandboxReady(), "it starts no sandbox")
		assert.Equal(t, "sandbox-key-1", f.sandbox(t), "but still deletes them")
		assert.Empty(t, f.keys.ModelNames())
		f.beat("", 0)
		assert.True(t, f.keys.SandboxUsable(), "a sandbox may be left")
		f.keys.SandboxesDeleted()
		_, err := f.keys.Sandbox()
		assert.ErrorIs(t, err, ErrNoSandboxKey)
		assert.False(t, f.keys.SandboxUsable())
		assert.Equal(t, "sandbox-key-1", f.masker.Mask("sandbox-key-1"))
	})
}

func TestARemovedSandboxKeyIsNotKeptForever(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.beat("r1", 1)
		f.beat("", 1)
		time.Sleep(2 * leavingLimit)
		f.beat("", 0)
		assert.True(t, f.keys.SandboxUsable(), "the limit starts when no Session runs")
		time.Sleep(leavingLimit)
		f.beat("", 0)
		assert.False(t, f.keys.SandboxUsable())
	})
}

func TestKeysRemovedWhileTheyAreReadStayRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.onGet = func(context.Context, secretstore.Ref) { f.keys.Heartbeat("", 0) }
		f.beat("r1", 0)
		assert.False(t, f.keys.SandboxUsable())
		assert.Empty(t, f.keys.ModelNames())
		assert.Empty(t, f.keys.Report().Revision)
		assert.Equal(t, "sandbox-key-1", f.masker.Mask("sandbox-key-1"), "nothing holds it")
	})
}

func TestAStoreThatNeverAnswersDoesNotKeepTheOthersBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.pool.Keys[0].StoreID = "sst_0"
		f.pool.Stores = append(f.pool.Stores, w.PoolKeyStore{
			Settings:   secretstore.StoreSettings{ID: "sst_0"},
			Credential: &w.StoreCredential{Token: "minted-token"},
		})
		f.onGet = func(ctx context.Context, ref secretstore.Ref) {
			if ref.Path == "exedev" {
				<-ctx.Done()
			}
		}
		f.beat("r1", 0)
		time.Sleep(storeTimeout)
		synctest.Wait()
		assert.False(t, f.keys.SandboxReady())
		assert.Equal(t, "openai-key-1", f.model(t))
	})
}

func TestFilesWin(t *testing.T) {
	file := filepath.Join(t.TempDir(), "key")
	require.NoError(t, os.WriteFile(file, []byte("file-key"), 0o600))
	synctest.Test(t, func(t *testing.T) {
		f := start(t, config.Worker{
			Sandbox:          config.Sandbox{Exedev: config.Exedev{APITokenFile: file}},
			ModelCredentials: map[string]config.ModelCredential{"openai": {BaseURL: "https://proxy.example.com", KeyFile: file}},
		})
		assert.True(t, f.keys.SandboxReady())
		f.set(func() { f.err = errors.New("the pool's keys are not needed") })
		f.beat("r1", 0)
		assert.Equal(t, "file-key", f.sandbox(t))
		assert.Equal(t, "file-key", f.model(t))
		for _, key := range f.keys.Report().Keys {
			assert.Equal(t, w.KeyFromFile, key.Source)
		}
	})
}

func TestPoolRejectsPersonalClaudeTokens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, exedev)
		f.set(func() { f.values["openai"] = "sk-ant-oat01-fake-personal" })
		f.beat("r1", 0)
		_, _, err := f.keys.Model("openai")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "sk-ant-oat")
		assert.Empty(t, f.keys.ModelNames())
		assert.False(t, f.keys.Report().Keys[1].Ready)
	})
}
