package opencode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
)

// running follows an OpenCode session by reading its messages, not its event
// stream. The stream keeps nothing, so whatever it sent during a dropped
// connection would have to be recovered from the messages anyway.
type running struct {
	harness *harness
	api     *client
	session string
	events  chan worker.Event

	// Only Wait uses what follows.
	sent    map[string]bool // keys of items from messages after last
	last    string          // the newest message before which all are settled
	summary string          // the last thing the model said

	retried    string // the message whose call to the model is being retried
	retrySince time.Time
	idle       string // the end of turn that background commands outlived
	idleSince  time.Time
}

var _ worker.Running = (*running)(nil)

func (r *running) Events() <-chan worker.Event { return r.events }

func (r *running) path(suffix string) string { return "/api/session/" + r.session + suffix }

func (r *running) Steer(ctx context.Context, text string) error {
	// OpenCode queues a prompt until the running turn's next step.
	return r.api.post(ctx, r.path("/prompt"), map[string]any{"id": "msg_" + rand.Text(), "text": text})
}

func (r *running) AllowChanges(ctx context.Context) error {
	return r.api.post(ctx, r.path("/agent"), map[string]any{"agent": agentBuild})
}

func (r *running) Interrupt(ctx context.Context) error {
	return r.api.post(ctx, r.path("/interrupt"), nil)
}

func (r *running) Wait(ctx context.Context) (worker.Result, error) {
	for {
		newest, err := r.read(ctx)
		if err != nil {
			return worker.Result{}, err
		}
		finished, err := r.finished(ctx, newest)
		if err != nil {
			return worker.Result{}, err
		}
		if finished {
			return worker.Result{Summary: r.summary}, nil
		}
		select {
		case <-ctx.Done():
			return worker.Result{}, ctx.Err()
		case <-time.After(r.harness.pollInterval):
		}
	}
}

const (
	pageSize = 20
	// maxPages is far more than one interval, or a long reconnection, adds.
	maxPages = 200
)

// unread returns the messages after r.last, oldest first.
func (r *running) unread(ctx context.Context) ([]message, error) {
	var found []message
	query := url.Values{"order": {"desc"}, "limit": {fmt.Sprint(pageSize)}}
	for range maxPages {
		var page struct {
			Data   []message `json:"data"`
			Cursor struct {
				Next string `json:"next"`
			} `json:"cursor"`
		}
		if err := r.api.get(ctx, r.path("/message?"+query.Encode()), &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			if m.ID == r.last {
				slices.Reverse(found)
				return found, nil
			}
			found = append(found, m)
		}
		if page.Cursor.Next == "" || len(page.Data) < pageSize {
			slices.Reverse(found)
			return found, nil
		}
		// The cursor carries the order, and OpenCode refuses both together.
		query.Del("order")
		query.Set("cursor", page.Cursor.Next)
	}
	return nil, errors.New("opencode returned too many messages")
}

// read sends the events that are new and returns the newest message, or nil
// when nothing follows r.last.
func (r *running) read(ctx context.Context) (*message, error) {
	messages, err := r.unread(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range messages {
		for _, item := range m.items() {
			if r.sent[item.key] {
				continue
			}
			select {
			case r.events <- item.event:
				r.sent[item.key] = true
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if text := m.text(); text != "" && m.settled() {
			r.summary = text
		}
	}
	// The newest message is read again: whether the turn has ended depends on
	// it.
	settled := 0
	for settled < len(messages)-1 && messages[settled].settled() {
		settled++
	}
	if settled > 0 {
		r.last = messages[settled-1].ID
		for key := range r.sent {
			if !slices.ContainsFunc(messages[settled:], func(m message) bool { return strings.HasPrefix(key, m.ID+"/") }) {
				delete(r.sent, key)
			}
		}
	}
	if len(messages) == 0 {
		return nil, nil
	}
	return &messages[len(messages)-1], nil
}

// finished reports whether OpenCode has nothing left to do, given its newest
// message. The error says why it cannot finish.
func (r *running) finished(ctx context.Context, newest *message) (bool, error) {
	if newest == nil {
		return false, nil
	}
	if newest.Type != typeIdle {
		if err := r.checkRetry(newest); err != nil {
			return false, err
		}
		return false, r.checkWaiting(ctx)
	}
	// Work moves from the jobs to the inbox to the active session, so looking
	// in that order cannot miss it on its way.
	var jobs, inbox struct {
		Data []struct{} `json:"data"`
	}
	var active struct {
		Data map[string]any `json:"data"`
	}
	if err := r.api.get(ctx, "/api/experimental/job?descendants=true&sessionID="+r.session, &jobs); err != nil {
		return false, err
	}
	if err := r.api.get(ctx, r.path("/inbox"), &inbox); err != nil {
		return false, err
	}
	if err := r.api.get(ctx, "/api/session/active", &active); err != nil {
		return false, err
	}
	if _, busy := active.Data[r.session]; busy || len(inbox.Data) > 0 {
		return false, nil
	}
	if len(jobs.Data) > 0 && newest.Outcome == "succeeded" {
		// OpenCode starts another turn when a background command ends.
		if r.idle != newest.ID {
			r.idle, r.idleSince = newest.ID, time.Now()
		}
		if time.Since(r.idleSince) < r.harness.backgroundTimeout {
			return false, nil
		}
		// What still runs may never end, such as a development server, so it
		// does not make the finished work a failure.
		note := worker.Event{Kind: "error", Body: map[string]any{"error": fmt.Sprintf(
			"%d background commands still ran after %s, and end with the Session", len(jobs.Data), r.harness.backgroundTimeout)}}
		select {
		case r.events <- note:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	// A turn may have come and gone since the messages were read.
	var latest struct {
		Data []message `json:"data"`
	}
	if err := r.api.get(ctx, r.path("/message?order=desc&limit=1"), &latest); err != nil {
		return false, err
	}
	if len(latest.Data) != 1 || latest.Data[0].ID != newest.ID {
		return false, nil
	}
	if newest.Outcome != "succeeded" {
		return false, fmt.Errorf("OpenCode's turn %s: %s", newest.Outcome, newest.Error)
	}
	return true, nil
}

func (r *running) checkRetry(m *message) error {
	if m.Retry == nil || len(m.Content) > 0 { // it answered since
		r.retried = ""
		return nil
	}
	if r.retried != m.ID {
		r.retried, r.retrySince = m.ID, time.Now()
	}
	if time.Since(r.retrySince) >= r.harness.retryTimeout {
		return fmt.Errorf("the model did not answer for %s: %s", r.harness.retryTimeout, m.Retry.Error)
	}
	return nil
}

// checkWaiting fails a turn that waits for a person, because nobody can
// answer it. The configuration should prevent both.
func (r *running) checkWaiting(ctx context.Context) error {
	for _, kind := range []string{"permission", "form"} {
		var pending struct {
			Data []struct{} `json:"data"`
		}
		if err := r.api.get(ctx, r.path("/"+kind), &pending); err != nil {
			return err
		}
		if len(pending.Data) > 0 {
			return fmt.Errorf("OpenCode is waiting for an answer to a %s, which a Session cannot give", kind)
		}
	}
	return nil
}

// checkPrice refuses a model whose cost OpenCode would report as zero.
func (r *running) checkPrice(ctx context.Context, model modelRef) error {
	for {
		var models struct {
			Data []struct {
				modelRef
				Cost []struct {
					Input  float64 `json:"input"`
					Output float64 `json:"output"`
				} `json:"cost"`
			} `json:"data"`
		}
		if err := r.api.get(ctx, "/api/model", &models); err != nil {
			return err
		}
		for _, m := range models.Data {
			if m.modelRef != model {
				continue
			}
			for _, price := range m.Cost {
				if price.Input > 0 || price.Output > 0 {
					return nil
				}
			}
			return fmt.Errorf("the Agent has a max_cost, but OpenCode has no price for %s/%s", model.Provider, model.ID)
		}
		// The list is empty until OpenCode has loaded its catalog.
		select {
		case <-ctx.Done():
			return fmt.Errorf("find the price of %s/%s: %w", model.Provider, model.ID, ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}
