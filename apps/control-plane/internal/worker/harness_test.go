package worker

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// harnessFunc is a harness that does one thing and sends no events.
type harnessFunc func(context.Context, Input) (string, error)

type calledFunc struct {
	run harnessFunc
	in  Input
}

func (f harnessFunc) Start(_ context.Context, in Input) (Running, error) {
	return calledFunc{f, in}, nil
}

func (calledFunc) Events() <-chan Event                { return nil }
func (calledFunc) Steer(context.Context, string) error { return nil }
func (calledFunc) Interrupt(context.Context) error     { return nil }
func (c calledFunc) Wait(ctx context.Context) (Result, error) {
	summary, err := c.run(ctx, c.in)
	return Result{Summary: summary}, err
}

// turns is a harness that sends its events and finishes. A steer makes it
// say what it was told.
type turns struct {
	usage       []Usage
	events      chan Event
	mu          sync.Mutex
	said        string
	interrupted bool
}

func (h *turns) Start(context.Context, Input) (Running, error) { return h, nil }
func (h *turns) Events() <-chan Event                          { return h.events }
func (h *turns) Steer(_ context.Context, text string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.said = text
	return nil
}
func (h *turns) Interrupt(context.Context) error { h.interrupted = true; return nil }
func (h *turns) Wait(ctx context.Context) (Result, error) {
	for _, usage := range h.usage {
		select {
		case h.events <- Event{Kind: "usage", Usage: &usage}:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	h.usage = nil
	h.mu.Lock()
	defer h.mu.Unlock()
	return Result{Summary: h.said}, nil
}

func TestDriveEnforcesLimits(t *testing.T) {
	more := Usage{CostUSD: 0.5, Turn: true, Continues: true}
	last := Usage{CostUSD: 0.5, Turn: true}
	own := Usage{CostUSD: 0.5, Continues: true}
	for name, test := range map[string]struct {
		session w.ClaimedSession
		usage   []Usage
		stopped string
	}{
		"no limits":                  {usage: []Usage{more, more, last}},
		"too many turns":             {session: w.ClaimedSession{MaxTurns: 2}, usage: []Usage{more, more, last}, stopped: "2 turns"},
		"finishes on the last turn":  {session: w.ClaimedSession{MaxTurns: 2}, usage: []Usage{more, last}},
		"own calls are not turns":    {session: w.ClaimedSession{MaxTurns: 2}, usage: []Usage{more, own, last}},
		"costs too much":             {session: w.ClaimedSession{MaxCost: 0.0001}, usage: []Usage{more, last}, stopped: "$0.0001"},
		"finishes at the cost limit": {session: w.ClaimedSession{MaxCost: 1}, usage: []Usage{more, last}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			h := &turns{usage: test.usage, events: make(chan Event)}
			_, err := drive(ctx, h, Input{Session: test.session, Logger: logging.Nop()}, nil, make(chan Event, 10))
			require.Equal(t, test.stopped != "", h.interrupted)
			if test.stopped == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, test.stopped)
			require.Equal(t, "limit_reached", reasonOf(err))
		})
	}
}

func TestDriveCountsTurnsAcrossSteers(t *testing.T) {
	last := Usage{Turn: true}
	in := Input{Session: w.ClaimedSession{MaxTurns: 1}, Logger: logging.Nop()}

	// The harness read a queued prompt after the turn that reached the limit.
	h := &turns{usage: []Usage{last, last}, events: make(chan Event)}
	_, err := drive(t.Context(), h, in, nil, make(chan Event, 10))
	require.Equal(t, "limit_reached", reasonOf(err))

	// Each steer starts one more turn. The second is past the limit.
	steers := make(chan string, 2)
	steers <- "again"
	steers <- "and again"
	h = &turns{usage: []Usage{last}, events: make(chan Event)}
	in.Session.MaxTurns = 0
	_, err = drive(t.Context(), h, in, steers, make(chan Event, 10))
	require.NoError(t, err)
	limits := limits{maxTurns: 1}
	require.NoError(t, limits.add(&last), "a harness that finishes on its last turn has succeeded")
	require.Error(t, limits.reached(), "but it cannot be given more to do")
}

func TestDriveDeliversASteerThatArrivesAsTheHarnessFinishes(t *testing.T) {
	steers := make(chan string, 1)
	steers <- "one more thing"
	result, err := drive(t.Context(), &turns{events: make(chan Event)}, Input{Logger: logging.Nop()}, steers, make(chan Event, 1))
	require.NoError(t, err)
	require.Equal(t, "one more thing", result.Summary)
}
