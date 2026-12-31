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
func (calledFunc) AllowChanges(context.Context) error  { return nil }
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
	changes     bool
}

func (h *turns) Start(context.Context, Input) (Running, error) { return h, nil }
func (h *turns) Events() <-chan Event                          { return h.events }
func (h *turns) Steer(_ context.Context, text string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.said = text
	return nil
}
func (h *turns) AllowChanges(context.Context) error { h.changes = true; return nil }
func (h *turns) Interrupt(context.Context) error    { h.interrupted = true; return nil }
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
	steers := make(chan steer, 2)
	steers <- steer{text: "again"}
	steers <- steer{text: "and again"}
	h = &turns{usage: []Usage{last}, events: make(chan Event)}
	in.Session.MaxTurns = 0
	_, err = drive(t.Context(), h, in, steers, make(chan Event, 10))
	require.NoError(t, err)
	limits := limits{maxTurns: 1}
	require.NoError(t, limits.add(&last), "a harness that finishes on its last turn has succeeded")
	require.Error(t, limits.reached(), "but it cannot be given more to do")
}

func TestDriveDeliversASteerThatArrivesAsTheHarnessFinishes(t *testing.T) {
	steers := make(chan steer, 1)
	steers <- steer{text: "one more thing"}
	result, err := drive(t.Context(), &turns{events: make(chan Event)}, Input{Logger: logging.Nop()}, steers, make(chan Event, 1))
	require.NoError(t, err)
	require.Equal(t, "one more thing", result.Summary)
}

// asking is a harness that asks a question in its first turn. The control
// plane says that the Session waits until the worker reports the answer.
type asking struct {
	*turns
	open  *w.OpenQuestion
	turn  chan struct{}
	waits int
}

func (h *asking) Start(context.Context, Input) (Running, error) { return h, nil }
func (h *asking) Wait(ctx context.Context) (Result, error) {
	h.waits++
	h.turn <- struct{}{}
	return h.turns.Wait(ctx)
}

func TestDriveWaitsForAnAnswer(t *testing.T) {
	start := func(session w.ClaimedSession, answerBy time.Time, usage ...Usage) (*asking, chan steer, chan Event, *timeLimit, chan error, *Result) {
		h := &asking{
			turns: &turns{usage: usage, events: make(chan Event)},
			open:  &w.OpenQuestion{ID: "qst_1", AnswerBy: answerBy},
			turn:  make(chan struct{}, 5),
		}
		limit := newTimeLimit(time.Hour, func() {})
		in := Input{Session: session, Logger: logging.Nop(), limit: limit,
			question: func(context.Context) (*w.OpenQuestion, error) { return h.open, nil }}
		steers, output, done, result := make(chan steer), make(chan Event, 10), make(chan error, 1), &Result{}
		go func() {
			var err error
			*result, err = drive(t.Context(), h, in, steers, output)
			done <- err
		}()
		return h, steers, output, limit, done, result
	}
	paused := func(l *timeLimit) func() bool {
		return func() bool {
			l.mu.Lock()
			defer l.mu.Unlock()
			return !l.running
		}
	}

	h, steers, output, limit, done, result := start(w.ClaimedSession{}, time.Now().Add(time.Hour))
	<-h.turn
	require.Eventually(t, paused(limit), 5*time.Second, time.Millisecond)
	// Another message gives it a turn, but does not answer the question.
	steers <- steer{text: "hurry"}
	<-h.turn
	require.Eventually(t, paused(limit), 5*time.Second, time.Millisecond)
	// The control plane still names the question after the harness has its
	// answer, until the event below reaches it.
	steers <- steer{text: "Blue", answers: "qst_1"}
	require.NoError(t, <-done)
	require.Equal(t, 3, h.waits)
	require.Equal(t, "The answer to your question:\n\nBlue", result.Summary)
	require.Equal(t, map[string]any{"status": "running"}, (<-output).Body)
	require.Equal(t, map[string]any{"status": "running", "question_id": "qst_1"}, (<-output).Body)

	_, _, _, _, done, _ = start(w.ClaimedSession{}, time.Now().Add(10*time.Millisecond))
	require.Equal(t, "unanswered", reasonOf(<-done))

	// Nobody is kept waiting for a Session that cannot go on.
	_, _, _, _, done, _ = start(w.ClaimedSession{MaxTurns: 1}, time.Now().Add(time.Hour), Usage{Turn: true})
	require.Equal(t, "limit_reached", reasonOf(<-done))
}

func TestDriveWaitsForItsPlanToBeApproved(t *testing.T) {
	session := w.ClaimedSession{Mode: w.ModePlanFirst}
	h := &turns{events: make(chan Event)}
	in := Input{Session: session, Logger: logging.Nop(), plan: newPlanGate(session)}
	var mu sync.Mutex
	var open *w.OpenQuestion
	in.question = func(context.Context) (*w.OpenQuestion, error) {
		mu.Lock()
		defer mu.Unlock()
		return open, nil
	}
	wait := func(id string, answerBy time.Time) {
		mu.Lock()
		defer mu.Unlock()
		open = &w.OpenQuestion{ID: id, Plan: true, AnswerBy: answerBy}
	}
	steers, output, done := make(chan steer), make(chan Event), make(chan error, 1)
	run := func() {
		go func() {
			_, err := drive(t.Context(), h, in, steers, output)
			done <- err
		}()
		require.Equal(t, "status_changed", (<-output).Kind)
	}

	// It says nothing in its first turn, so it is asked for the plan again.
	run()
	plan := <-output
	require.Equal(t, Event{Kind: "plan_proposed", Body: map[string]any{"plan": missingPlanText}}, plan)
	wait("qst_1", time.Now().Add(time.Hour))
	steers <- steer{text: "Use less", answers: "qst_1", decision: w.PlanChangesRequested}
	require.Equal(t, "qst_1", (<-output).Body["question_id"])
	require.Contains(t, (<-output).Body["plan"], "asks for changes:\n\nUse less")
	require.False(t, in.MayPush())
	require.False(t, h.changes)

	wait("qst_2", time.Now().Add(time.Hour))
	steers <- steer{answers: "qst_2", decision: w.PlanApproved}
	require.Equal(t, "qst_2", (<-output).Body["question_id"])
	require.NoError(t, <-done)
	require.True(t, in.MayPush())
	require.True(t, h.changes)
	require.Equal(t, approvedText, h.said)

	in.plan = newPlanGate(session)
	wait("qst_3", time.Now())
	run()
	require.Equal(t, "plan_proposed", (<-output).Kind)
	require.Equal(t, "plan_not_approved", reasonOf(<-done))

	h.said = ""
	h2 := harnessFunc(func(context.Context, Input) (string, error) { return "", nil })
	_, err := drive(t.Context(), h2, in, nil, make(chan Event, 5))
	require.ErrorIs(t, err, errNoPlan)
}

func TestTimeLimitStandsStillWhilePaused(t *testing.T) {
	expired := make(chan struct{})
	limit := newTimeLimit(200*time.Millisecond, func() { close(expired) })
	limit.pause()
	select {
	case <-expired:
		t.Fatal("it expired while paused")
	case <-time.After(400 * time.Millisecond):
	}
	limit.resume()
	select {
	case <-expired:
	case <-time.After(5 * time.Second):
		t.Fatal("it did not expire")
	}
}

func TestClaudeCodeRepositoryInstructions(t *testing.T) {
	s := w.ClaimedSession{Harness: "claude-code", Sources: []w.CloneSource{{Path: "api"}, {Path: "app"}}}
	require.Contains(t, prompt(s), "CLAUDE.md and AGENTS.md")
	s.Sources = nil
	require.NotContains(t, prompt(s), "CLAUDE.md")
	require.Equal(t, reasonLimit, reasonOf(ErrBudgetReached))
}
