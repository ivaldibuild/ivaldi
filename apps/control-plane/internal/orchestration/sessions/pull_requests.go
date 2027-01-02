package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	pullRequestBatch = 50
	// unreadableInterval is how long to leave a pull request that Ivaldi can't
	// read, such as one in a deleted repository.
	unreadableInterval = 24 * time.Hour
)

// errUnreadable means that asking the provider again soon won't help.
var errUnreadable = errors.New("the pull request can't be read")

// PullRequestChanged reads a pull request from its provider and applies what
// changed. A webhook calls it, but only as a hint: webhooks can be late,
// repeated, or out of order. One that no Session opened is ignored.
func (s *Service) PullRequestChanged(ctx context.Context, org, sourceID string, number int) error {
	pr, err := s.d.Store.PullRequest(ctx, org, sourceID, number, false)
	if errors.Is(err, o.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	err = s.refresh(ctx, pr)
	if errors.Is(err, errUnreadable) {
		return nil // while it is open, the periodic check asks again and logs why
	}
	return err
}

// WatchPullRequests checks open pull requests, in case a webhook was missed or
// the provider sends none.
func (s *Service) WatchPullRequests(ctx context.Context, logger logging.Logger) error {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.CheckPullRequests(ctx, logger); err != nil && ctx.Err() == nil {
			logger.Warn("check the pull requests of Sessions", logging.F("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// CheckPullRequests reads every open pull request that is due.
func (s *Service) CheckPullRequests(ctx context.Context, logger logging.Logger) error {
	if s.d.PullRequests == nil {
		return nil
	}
	for {
		now := clock.Now()
		due, err := s.d.Store.TakeDuePullRequests(ctx, now, now.Add(o.PullRequestCheckInterval), pullRequestBatch)
		if err != nil || len(due) == 0 {
			return err
		}
		for _, pr := range due {
			err := s.refresh(ctx, &pr)
			if err == nil {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			logger.Warn("check a Session's pull request", logging.F("url", pr.URL), logging.F("error", err.Error()))
			if errors.Is(err, errUnreadable) {
				if err := s.d.Store.PostponePullRequest(ctx, &pr, now.Add(unreadableInterval)); err != nil {
					return err
				}
			}
		}
	}
}

// refresh asks the provider about a pull request, outside any transaction, and
// applies the answer when it is news.
func (s *Service) refresh(ctx context.Context, pr *o.PullRequest) error {
	if pr.Status == vcs.PullRequestMerged {
		return nil
	}
	state, err := s.readPullRequest(ctx, pr)
	if err != nil {
		return err
	}
	if !new(*pr).Observe(state) {
		return nil
	}
	return s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		ctx = authorization.WithDecision(ctx, "", authorization.Decision{
			ID:      authorization.NewDecisionID(),
			Outcome: authorization.OutcomeAllow,
			Rule:    "builtin.session_pull_request",
		})
		return s.settle(ctx, pr, state)
	})
}

func (s *Service) readPullRequest(ctx context.Context, pr *o.PullRequest) (vcs.PullRequestState, error) {
	unreadable := func(err error) (vcs.PullRequestState, error) {
		return vcs.PullRequestState{}, fmt.Errorf("%w: %w", errUnreadable, err)
	}
	if s.d.PullRequests == nil {
		return unreadable(vcs.ErrUnsupportedProvider)
	}
	src, err := s.d.Sources.GetSource(ctx, pr.OrganizationID, pr.SourceID)
	if errors.Is(err, versioncontrol.ErrNotFound) {
		return unreadable(err)
	}
	if err != nil {
		return vcs.PullRequestState{}, err
	}
	if src.Archived() {
		return unreadable(versioncontrol.ErrArchived)
	}
	conn, err := s.d.Connections.GetConnection(ctx, pr.OrganizationID, src.ConnectionID())
	if err != nil {
		return vcs.PullRequestState{}, err
	}
	if err := conn.CheckControlPlaneLookup(); err != nil {
		return unreadable(err)
	}
	repo := repositoryOf(src, conn)
	state, err := s.d.PullRequests.PullRequest(ctx, repo.endpoint, repo.Repository, pr.Number)
	if errors.Is(err, vcs.ErrNotFound) || errors.Is(err, vcs.ErrUnauthorized) {
		return unreadable(err)
	}
	return state, err
}

// settle applies a pull request's new state to its Session and Work Item.
func (s *Service) settle(ctx context.Context, pr *o.PullRequest, state vcs.PullRequestState) error {
	// The commits come before the locks, as when a pull request is opened.
	if err := s.recordLanded(ctx, pr, state); err != nil {
		return err
	}
	item, err := s.d.Items.GetWorkItemForUpdate(ctx, pr.OrganizationID, pr.WorkItemID)
	if err != nil {
		return err
	}
	// Both are locked in the order they were created in.
	run, err := s.d.Store.Session(ctx, pr.OrganizationID, pr.SessionID, true)
	if err != nil {
		return err
	}
	current := run
	if pr.CurrentSessionID != run.ID {
		if current, err = s.d.Store.Session(ctx, pr.OrganizationID, pr.CurrentSessionID, true); err != nil {
			return err
		}
	}
	pr, err = s.d.Store.PullRequest(ctx, pr.OrganizationID, pr.SourceID, pr.Number, true)
	if err != nil {
		return err
	}
	before := *pr
	if !pr.Observe(state) {
		return nil // another replica was first
	}
	if err := s.d.Store.UpdatePullRequest(ctx, pr); err != nil {
		return err
	}
	if !item.Archived() {
		next, err := s.afterPullRequest(ctx, item, pr, before.Status)
		if err != nil {
			return err
		}
		if next != item.Status() {
			if err := s.moveWorkItem(ctx, item, next); err != nil {
				return err
			}
		}
	}
	return s.announce(ctx, run, current, item, &before, pr)
}

// recordLanded records the commits a merge made that no Change holds yet, so
// that a Release built from them is traced to the Session. A squash or a
// rebase makes commits that the Session never saw.
func (s *Service) recordLanded(ctx context.Context, pr *o.PullRequest, state vcs.PullRequestState) error {
	if len(state.Landed) == 0 {
		return nil
	}
	recorded, err := s.d.Changes.ChangesForCommits(ctx, pr.OrganizationID, pr.SourceID, state.Landed)
	if err != nil {
		return err
	}
	for commits := range slices.Chunk(withoutRecorded(state.Landed, recorded), maxChangeCommits) {
		_, err := s.d.Merges.RecordMerge(ctx, provenance.RecordChangeInput{
			OrganizationID: pr.OrganizationID,
			SourceID:       pr.SourceID,
			SessionID:      &pr.SessionID,
			WorkItemID:     &pr.WorkItemID,
			Title:          state.Title,
			ExternalRef:    &pr.URL,
			CommitSHAs:     commits,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// afterPullRequest says where a locked Work Item belongs now. It moves only an
// item in review, so it never undoes what a person decided.
func (s *Service) afterPullRequest(ctx context.Context, item *workitem.WorkItem, pr *o.PullRequest, previous vcs.PullRequestStatus) (workitem.Status, error) {
	status := item.Status()
	// Closing it took the item out of review.
	if previous == vcs.PullRequestClosed && (status == workitem.StatusReady || status == workitem.StatusInProgress) {
		status = workitem.StatusInReview
	}
	if status != workitem.StatusInReview || pr.Status == vcs.PullRequestOpen {
		return status, nil
	}

	all, err := s.d.Store.WorkItemPullRequests(ctx, pr.OrganizationID, pr.WorkItemID)
	if err != nil {
		return "", err
	}
	for _, other := range all {
		// One still in review keeps the item there. When a Session has one
		// merged and another refused, a person decides what is left to do.
		if other.Status == vcs.PullRequestOpen || other.SessionID == pr.SessionID && other.Status != pr.Status {
			return status, nil
		}
	}
	live, err := s.d.Store.LiveSessions(ctx, pr.OrganizationID, pr.WorkItemID)
	if err != nil {
		return "", err
	}
	if pr.Status == vcs.PullRequestClosed {
		if len(live) > 0 {
			return workitem.StatusInProgress, nil
		}
		return workitem.StatusReady, nil
	}
	othersWork := slices.ContainsFunc(live, func(id string) bool { return id != pr.SessionID && id != pr.CurrentSessionID })
	if unmetCriteria(item) > 0 || othersWork {
		return status, nil
	}
	return workitem.StatusDone, nil
}

func unmetCriteria(item *workitem.WorkItem) int {
	unmet := 0
	for _, c := range item.AcceptanceCriteria() {
		if !c.Met {
			unmet++
		}
	}
	return unmet
}

// announce adds the outcome to the logs of the Session that opened the pull
// request and of the last that worked on it, which go on after a Session has
// ended, and tells the notifications and a Session still running.
func (s *Service) announce(ctx context.Context, run, current *o.Session, item *workitem.WorkItem, before, pr *o.PullRequest) error {
	changed := o.SessionPullRequestChanged{
		SessionID:      run.ID,
		WorkItemID:     item.ID(),
		SourceID:       pr.SourceID,
		Number:         pr.Number,
		URL:            pr.URL,
		Status:         pr.Status,
		WorkItemStatus: string(item.Status()),
		UnmetCriteria:  unmetCriteria(item),
	}
	body, err := json.Marshal(changed)
	if err != nil {
		return err
	}
	for _, worked := range slices.Compact([]*o.Session{run, current}) {
		if err := s.d.Store.AppendEvent(ctx, worked, "pull_request_changed", body, clock.Now()); err != nil {
			return err
		}
	}
	envelopes, err := events.Wrap(ctx, events.Source{OrganizationID: run.OrganizationID, AggregateType: "orchestration.Session", AggregateID: run.ID}, changed)
	if err != nil {
		return err
	}
	if err := s.d.Writer.Outbox.Record(ctx, envelopes...); err != nil {
		return err
	}
	err = s.d.Writer.AuditRecord(ctx, audit.Event{
		Type:           "session.pull_request_" + auditedAs[pr.Status],
		Actor:          identity.Actor{Kind: identity.ActorSystem},
		OrganizationID: run.OrganizationID,
		ResourceID:     run.ID,
		Before:         before,
		After:          pr,
	})
	if err != nil {
		return err
	}
	// A message to a Session that waits would end its question.
	if current.Status.Terminal() || current.WorkerPrincipalID == "" || current.AwaitsAnswer() {
		return nil
	}
	err = s.sendControl(ctx, current, "steer", w.Control{Message: outcomeMessage(pr)})
	if errors.Is(err, runner.ErrUnsupportedContract) {
		return nil
	}
	return err
}

var auditedAs = map[vcs.PullRequestStatus]string{
	vcs.PullRequestOpen:   "reopened",
	vcs.PullRequestMerged: "merged",
	vcs.PullRequestClosed: "closed",
}

// outcomeMessage tells a running Session's model about its pull request.
func outcomeMessage(pr *o.PullRequest) string {
	switch pr.Status {
	case vcs.PullRequestMerged:
		return fmt.Sprintf("Your pull request %s was merged into %s. Commits you push from now on need a new pull request.", pr.URL, pr.Base)
	case vcs.PullRequestClosed:
		return fmt.Sprintf("Your pull request %s was closed without being merged. Don't open it again unless you are asked to.", pr.URL)
	default:
		return fmt.Sprintf("Your pull request %s was reopened.", pr.URL)
	}
}
