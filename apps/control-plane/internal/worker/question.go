package worker

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/sessionapi"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// steer is a message from a person to the harness.
type steer struct {
	text string
	// answers is the ID of the question it answers, if any.
	answers string
	// decision is what a person decided about a plan, if it answers one.
	decision string
}

// waitingTime is how much longer than its maximum duration a Session may last
// because it waits for answers or for its plan to be approved.
func waitingTime(s w.ClaimedSession) time.Duration {
	if s.Mode == w.ModePlanFirst || slices.Contains(s.Tools, sessionapi.ToolAskQuestion) {
		return w.WaitingTimeout
	}
	return 0
}

// question asks the control plane which question, or plan, the Session waits
// on. The tool call that asks one goes there directly, not through the worker.
func (r *Run) question(ctx context.Context) (*w.OpenQuestion, error) {
	statuses, err := r.owner.Client.Statuses(ctx, []string{r.spec.ID})
	if err != nil || len(statuses) == 0 {
		return nil, err
	}
	return statuses[0].Question, nil
}

// timeLimit calls expire once it has run for its duration, not counting the
// time it was paused. A nil timeLimit never expires.
type timeLimit struct {
	mu      sync.Mutex
	timer   *time.Timer
	left    time.Duration
	since   time.Time
	running bool
}

func newTimeLimit(d time.Duration, expire func()) *timeLimit {
	return &timeLimit{timer: time.AfterFunc(d, expire), left: d, since: time.Now(), running: true}
}

func (l *timeLimit) pause() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running {
		l.running = false
		l.timer.Stop()
		l.left -= time.Since(l.since)
	}
}

func (l *timeLimit) resume() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.running {
		l.running = true
		l.since = time.Now()
		l.timer.Reset(max(0, l.left))
	}
}
