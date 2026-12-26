package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	// jwksTTL is how long fetched keys are used before they are read again.
	// A new key is published before it signs, so this may lag behind.
	jwksTTL = 5 * time.Minute
	// jwksRetry is how long the last keys stay in use after a failed fetch.
	jwksRetry   = 30 * time.Second
	jwksTimeout = 5 * time.Second
	maxJWKSSize = 1 << 20
)

type remoteKeySource struct {
	url    string
	client *http.Client
	now    func() time.Time

	mu    sync.Mutex
	keys  []PublicKey
	stale time.Time
}

// NewRemoteKeySource returns a KeySource that reads the key set published at
// url, for a deployable that does not hold the keys itself. It caches the keys,
// and keeps using them while they cannot be read again. A nil client gets a
// short default timeout.
func NewRemoteKeySource(url string, client *http.Client) (KeySource, error) {
	if url == "" {
		return nil, errors.New("identity: the key set needs a URL")
	}
	if client == nil {
		client = &http.Client{Timeout: jwksTimeout}
	}
	return &remoteKeySource{url: url, client: client, now: time.Now}, nil
}

func (s *remoteKeySource) PublicKeys(ctx context.Context) ([]PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.now().Before(s.stale) {
		return s.keys, nil
	}
	keys, err := s.fetch(ctx)
	switch {
	case err == nil:
		s.keys, s.stale = keys, s.now().Add(jwksTTL)
	case s.keys == nil:
		return nil, err
	default:
		s.stale = s.now().Add(jwksRetry)
	}
	return s.keys, nil
}

func (s *remoteKeySource) fetch(ctx context.Context) ([]PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, fmt.Errorf("read the key set: %w", err)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read the key set: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read the key set: %s answered %s", s.url, res.Status)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(io.LimitReader(res.Body, maxJWKSSize)).Decode(&set); err != nil {
		return nil, fmt.Errorf("read the key set: %w", err)
	}
	keys := make([]PublicKey, 0, len(set.Keys))
	for _, k := range set.Keys {
		if k.Valid() && k.IsPublic() {
			keys = append(keys, PublicKey{KeyID: k.KeyID, Algorithm: k.Algorithm, Key: k.Key})
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("read the key set: %s has no public keys", s.url)
	}
	return keys, nil
}
