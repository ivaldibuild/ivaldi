package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/require"
)

func TestRemoteKeySourceCachesAndKeepsTheKeysThroughAnOutage(t *testing.T) {
	first, second, _ := newTestKeys(t)
	published := first.public()
	calls, down := 0, true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{KeyID: published.KeyID, Algorithm: published.Algorithm, Key: published.Key, Use: "sig"},
		}})
	}))
	defer server.Close()
	source, err := NewRemoteKeySource(server.URL, nil)
	require.NoError(t, err)
	now := time.Now()
	source.(*remoteKeySource).now = func() time.Time { return now }
	read := func() []PublicKey {
		keys, err := source.PublicKeys(t.Context())
		require.NoError(t, err)
		return keys
	}

	_, err = source.PublicKeys(t.Context())
	require.ErrorContains(t, err, "502")
	down = false
	require.Equal(t, []PublicKey{first.public()}, read())
	read()
	require.Equal(t, 2, calls, "the keys are cached")

	published, down = second.public(), true
	now = now.Add(jwksTTL)
	require.Equal(t, []PublicKey{first.public()}, read())
	down = false
	now = now.Add(jwksRetry)
	require.Equal(t, []PublicKey{second.public()}, read())
}
