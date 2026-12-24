package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/redact"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

type credentials struct {
	mask    *redact.Masker
	client  Client
	id      string
	mu      sync.RWMutex
	current w.SessionCredentials
}

// The harness reads an immutable snapshot. Refresh replaces the whole set.
func (c *credentials) get() w.SessionCredentials {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.current
}

// maintain refreshes the credentials, first after delay, until ctx ends or a
// refresh fails.
func (c *credentials) maintain(ctx context.Context, delay time.Duration) error {
	for sleep(ctx, delay) {
		var err error
		if delay, err = c.refresh(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (c *credentials) refresh(ctx context.Context) (time.Duration, error) {
	creds, err := c.client.credentials(ctx, c.id)
	if err != nil {
		return 0, err
	}
	// Keep old values masked until the harness and any buffered output drain.
	c.mask.Add(creds.Token)
	until := creds.ExpiresAt
	for _, git := range creds.Git {
		c.mask.Add(git.Token)
		if git.ExpiresAt.Before(until) {
			until = git.ExpiresAt
		}
	}
	if creds.Token == "" || time.Until(until) <= 0 {
		return 0, errors.New("invalid Session credentials")
	}
	c.mu.Lock()
	c.current = creds
	c.mu.Unlock()
	return time.Until(until) * 4 / 5, nil
}
