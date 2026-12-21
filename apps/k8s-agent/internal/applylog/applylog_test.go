package applylog

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/apiclient"
)

// fakeSender fails with each error in errs once, in order, then stores.
type fakeSender struct {
	mu    sync.Mutex
	errs  []error
	calls int
	lines []apiclient.AppendDeploymentLogLine
}

func (f *fakeSender) AppendDeploymentLog(_ context.Context, _ string, body apiclient.AppendDeploymentLogRequestBody) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	f.lines = append(f.lines, body.Lines...)
	return nil
}

func newShipper(sender Sender) *Shipper {
	s := New(sender, "dep_1", slog.New(slog.DiscardHandler))
	s.retryBase, s.every = time.Millisecond, time.Hour
	return s
}

func TestShipperRetriesAndKeepsOrder(t *testing.T) {
	sender := &fakeSender{errs: []error{&apiclient.StatusError{Status: http.StatusServiceUnavailable}}}
	s := newShipper(sender)
	s.Start(t.Context())
	log := slog.New(s.Handler()).WithGroup("helm")
	log.Debug("preparing upgrade", "name", "api")
	log.Info("upgraded", "revision", 3)
	s.Close(t.Context())

	require.Len(t, sender.lines, 2)
	assert.Equal(t, apiclient.AppendDeploymentLogLineLevelDebug, sender.lines[0].Level)
	assert.Equal(t, map[string]any{"helm.name": "api"}, sender.lines[0].Attributes)
	assert.Equal(t, int64(1), sender.lines[1].Sequence)
	assert.Equal(t, 2, sender.calls, "a transient failure is retried")
}

func TestShipperStopsWhenRefused(t *testing.T) {
	sender := &fakeSender{errs: []error{&apiclient.StatusError{Status: http.StatusForbidden}}}
	s := newShipper(sender)
	s.Start(t.Context())
	slog.New(s.Handler()).Info("pulling chart")
	s.Close(t.Context())
	slog.New(s.Handler()).Info("after the refusal")

	assert.Empty(t, sender.lines)
	assert.Equal(t, 1, sender.calls, "a refused log is not sent again")
}

func TestShipperCountsWhatItDrops(t *testing.T) {
	sender := &fakeSender{}
	s := newShipper(sender)
	for range maxQueued + 3 {
		s.add(apiclient.AppendDeploymentLogLine{Level: apiclient.AppendDeploymentLogLineLevelInfo, Message: "x"})
	}
	s.Start(t.Context())
	s.Close(t.Context())

	require.Len(t, sender.lines, maxQueued+1)
	last := sender.lines[maxQueued]
	assert.Equal(t, "3 log lines were dropped while the control plane could not be reached", last.Message)
	assert.Equal(t, int64(maxQueued), last.Sequence)
}
