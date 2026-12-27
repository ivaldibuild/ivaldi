package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sandboxKey() SetWorkerPoolKeyInput {
	return SetWorkerPoolKeyInput{
		OrganizationID: "org_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		WorkerPoolID:   "wpl_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		Purpose:        KeyForSandboxProvider,
		KeyLocation:    KeyLocation{SecretStoreID: "sst_01ARZ3NDEKTSV4RRFFQ69G5FAV", Path: "workers/exedev"},
	}
}

func modelKey(baseURL string) SetWorkerPoolKeyInput {
	in := sandboxKey()
	in.Purpose, in.Name, in.BaseURL = KeyForModel, "openai", baseURL
	return in
}

func TestNewWorkerPoolKey(t *testing.T) {
	named := sandboxKey()
	named.Name = "exedev"
	unnamed := modelKey("https://api.openai.com")
	unnamed.Name = ""
	noPath := sandboxKey()
	noPath.Path = " "
	badHeader := modelKey("https://api.anthropic.com")
	badHeader.Header = "x-api-key: a"
	for name, tc := range map[string]struct {
		in SetWorkerPoolKeyInput
		ok bool
	}{
		"sandbox key":               {sandboxKey(), true},
		"sandbox key with a name":   {named, false},
		"model key":                 {modelKey("https://openrouter.ai/api"), true},
		"model key without a name":  {unnamed, false},
		"model key without a URL":   {modelKey(""), false},
		"key sent in the clear":     {modelKey("http://api.openai.com"), false},
		"URL with a credential":     {modelKey("https://a:b@api.openai.com"), false},
		"no path":                   {noPath, false},
		"header that carries a key": {badHeader, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewWorkerPoolKey(tc.in)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrInvalid)
			}
		})
	}
}

func TestKeysRevisionChangesWithTheKeys(t *testing.T) {
	sandbox, err := NewWorkerPoolKey(sandboxKey())
	require.NoError(t, err)
	model, err := NewWorkerPoolKey(modelKey("https://api.openai.com"))
	require.NoError(t, err)
	both := KeysRevision([]*WorkerPoolKey{sandbox, model})
	assert.Equal(t, both, KeysRevision([]*WorkerPoolKey{model, sandbox}))
	assert.NotEqual(t, both, KeysRevision([]*WorkerPoolKey{sandbox}))
	assert.Empty(t, KeysRevision(nil))

	to := model.Location()
	to.Path = "workers/openai-2"
	changed, err := model.Move(to)
	require.NoError(t, err)
	require.True(t, changed)
	assert.NotEqual(t, both, KeysRevision([]*WorkerPoolKey{sandbox, model}))
}
