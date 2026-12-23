package credential

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFileStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker", "state.json")
	store := NewFileStore(path)
	empty, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, State{}, empty)

	expires := time.Now().UTC().Add(time.Hour)
	saved := State{WorkloadPrincipalID: "prn_1", CredentialID: "wcr_1", WorkloadToken: "iwt_secret", ExpiresAt: &expires, IssuedAt: time.Now().UTC()}
	require.NoError(t, store.Save(State{EnrolmentTokenSHA256: "old"}))
	require.NoError(t, store.Save(saved))
	loaded, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, saved.WorkloadToken, loaded.WorkloadToken)
	assert.True(t, saved.IssuedAt.Equal(loaded.IssuedAt))
	assert.NotContains(t, fmt.Sprintf("%v %+v %#v", loaded, &loaded, loaded), "iwt_secret")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary file is left behind")

	require.NoError(t, os.Chmod(path, 0o660))
	_, err = store.Load()
	require.NoError(t, err, "a Kubernetes fsGroup adds group access")
	require.NoError(t, os.Chmod(path, 0o644))
	_, err = store.Load()
	require.ErrorContains(t, err, "0600")
}
