package worker

import (
	"errors"
	"strings"
	"sync/atomic"
	"time"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	approvedText = "Your plan was approved. Carry it out now: you may change things from here on."
	changesText  = "The person who reads your plan asks for changes:\n\n%s\n\n" +
		"Don't start the work yet. Revise the plan, and end your turn with the whole revised plan as your final message."
	missingPlanText = "Your last message had no plan in it. End your turn with the whole plan as your final message."

	// proposalPoll is how often drive looks for the plan it proposed, which
	// reaches the control plane with the Session's other events.
	proposalPoll = time.Second
)

var errNoPlan = errors.New("the harness finished without writing a plan")

// planGate says whether a Session may push its commits. One that must propose
// a plan first may not until a person has approved it.
type planGate struct{ approved atomic.Bool }

func newPlanGate(s w.ClaimedSession) *planGate {
	g := &planGate{}
	g.approved.Store(s.Mode != w.ModePlanFirst)
	return g
}

// planGuide tells the harness to plan first. OpenCode also refuses edits
// meanwhile, but a command can still change files, so it must be told.
func planGuide(s w.ClaimedSession) string {
	if s.Mode != w.ModePlanFirst {
		return ""
	}
	return strings.TrimSpace(`
A person must approve your plan before you change anything. For now, only read and investigate: don't edit files, commit, or push.

When you know what to do, end your turn with the plan as your final message, written in Markdown for a person who has not seen what you read:

- what you will change and where, in the order you will do it
- how you will check that it works
- anything you are unsure of, or decided for them

Keep it as short as the work allows, and put all of it in that one message. Don't ask for approval in it: Ivaldi does that. The person approves it or asks for changes, and their decision arrives as your next message.`)
}
