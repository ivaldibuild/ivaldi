package routing

import (
	"context"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/notifications"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// SessionReader reads a Session (orchestration's SessionStore).
type SessionReader interface {
	Session(ctx context.Context, organizationID, sessionID string, lock bool) (*orchestration.Session, error)
}

// WorkItemReader reads the Work Item a Session works on, whose title names
// the Session to people.
type WorkItemReader interface {
	GetWorkItem(ctx context.Context, organizationID, workItemID string) (*workitem.WorkItem, error)
}

// sessionStatusChanged tells the person who started a Session when it waits
// for them and when it fails, and resolves the first once it moves on.
func (h *Handler) sessionStatusChanged(ctx context.Context, e events.Envelope, ev orchestration.SessionStatusChanged) error {
	switch ev.Status {
	case orchestration.Waiting:
		return h.sessionWaiting(ctx, e, ev)
	case orchestration.Running, orchestration.Succeeded, orchestration.Cancelled:
		return h.sessionMovedOn(ctx, e, ev)
	case orchestration.Failed:
		return h.sessionFailed(ctx, e, ev)
	default:
		// A Session is queued and provisioned before it can wait.
		return nil
	}
}

func (h *Handler) sessionWaiting(ctx context.Context, e events.Envelope, ev orchestration.SessionStatusChanged) error {
	run, err := h.session(ctx, e, ev.SessionID)
	if err != nil {
		return err
	}
	if run.Status != orchestration.Waiting {
		// It moved on before this event was handled.
		return nil
	}
	body := "The Agent has a question, and has stopped until you answer it."
	if run.Question != nil && run.Question.Kind == orchestration.KindPlan {
		body = "The Agent has a plan, and waits for you to approve it or ask for changes."
	}
	n, err := h.sessionNotification(ctx, e, run, notifications.KindSessionWaiting, body)
	if err != nil || n == nil {
		return err
	}
	if err := h.repo.CreateNotifications(ctx, []*notifications.Notification{n}); err != nil {
		return err
	}
	// As with approval requests, the event that ends the wait may have been
	// handled before the notification existed, so the Session is read again.
	if run, err = h.session(ctx, e, ev.SessionID); err != nil {
		return err
	}
	if run.Status != orchestration.Waiting {
		return h.resolveSessionWait(ctx, run)
	}
	return h.sendEmails(ctx, run.OrganizationID, e.ID)
}

func (h *Handler) sessionMovedOn(ctx context.Context, e events.Envelope, ev orchestration.SessionStatusChanged) error {
	run, err := h.session(ctx, e, ev.SessionID)
	if err != nil {
		return err
	}
	if run.Status == orchestration.Waiting {
		// It already waits again, so a late event must not resolve that.
		return nil
	}
	return h.resolveSessionWait(ctx, run)
}

func (h *Handler) sessionFailed(ctx context.Context, e events.Envelope, ev orchestration.SessionStatusChanged) error {
	run, err := h.session(ctx, e, ev.SessionID)
	if err != nil {
		return err
	}
	// Read before the transaction, so a failed read cannot abort the writes.
	failed, err := h.sessionNotification(ctx, e, run, notifications.KindSessionFailed, failureText(ev.Reason))
	if err != nil {
		return err
	}
	err = h.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := h.resolveSessionWait(ctx, run); err != nil || failed == nil {
			return err
		}
		return h.repo.CreateNotifications(ctx, []*notifications.Notification{failed})
	})
	if err != nil {
		return err
	}
	return h.sendEmails(ctx, run.OrganizationID, e.ID)
}

// sessionPullRequestChanged tells the person who started a Session what became
// of its pull request.
func (h *Handler) sessionPullRequestChanged(ctx context.Context, e events.Envelope, ev orchestration.SessionPullRequestChanged) error {
	kind := notifications.KindPullRequestMerged
	switch ev.Status {
	case vcs.PullRequestMerged:
	case vcs.PullRequestClosed:
		kind = notifications.KindPullRequestClosed
	default:
		return nil // reopened, by someone who then follows it
	}
	run, err := h.session(ctx, e, ev.SessionID)
	if err != nil {
		return err
	}
	n, err := h.sessionNotification(ctx, e, run, kind, pullRequestText(ev))
	if err != nil || n == nil {
		return err
	}
	if err := h.repo.CreateNotifications(ctx, []*notifications.Notification{n}); err != nil {
		return err
	}
	return h.sendEmails(ctx, run.OrganizationID, e.ID)
}

func pullRequestText(ev orchestration.SessionPullRequestChanged) string {
	item := workitem.Status(ev.WorkItemStatus)
	if ev.Status == vcs.PullRequestClosed {
		text := fmt.Sprintf("Pull request #%d was closed without being merged.", ev.Number)
		if item == workitem.StatusReady {
			text += " The Work Item is ready to be worked on again."
		}
		return text
	}
	text := fmt.Sprintf("Pull request #%d was merged.", ev.Number)
	switch {
	case item == workitem.StatusDone:
		text += " The Work Item is done."
	case item == workitem.StatusInReview && ev.UnmetCriteria > 0:
		text += " Confirm the acceptance criteria that are left, then mark the Work Item done."
	}
	return text
}

func (h *Handler) session(ctx context.Context, e events.Envelope, id string) (*orchestration.Session, error) {
	run, err := h.sessions.Session(ctx, e.OrganizationID, id, false)
	if err != nil {
		return nil, fmt.Errorf("read Session %s: %w", id, err)
	}
	return run, nil
}

func (h *Handler) resolveSessionWait(ctx context.Context, run *orchestration.Session) error {
	return h.repo.ResolveForSubject(ctx, run.OrganizationID, notifications.KindSessionWaiting,
		notifications.SubjectSession, run.ID, clock.Now())
}

// sessionNotification is a notification for the person who started the
// Session, or nil when there is no one to tell: a service account started
// it, or the person is no longer active.
func (h *Handler) sessionNotification(ctx context.Context, e events.Envelope, run *orchestration.Session, kind notifications.Kind, body string) (*notifications.Notification, error) {
	users, err := h.contacts.ActiveUsers(ctx, run.OrganizationID, []string{run.DelegatorPrincipalID})
	if err != nil {
		return nil, fmt.Errorf("read who started Session %s: %w", run.ID, err)
	}
	if len(users) == 0 {
		return nil, nil
	}
	item, err := h.workItems.GetWorkItem(ctx, run.OrganizationID, run.WorkItemID)
	if err != nil {
		return nil, fmt.Errorf("read Work Item %s: %w", run.WorkItemID, err)
	}
	return notifications.NewNotification(notifications.NewNotificationProps{
		OrganizationID:       run.OrganizationID,
		RecipientPrincipalID: users[0].PrincipalID,
		Kind:                 kind,
		SubjectType:          notifications.SubjectSession,
		SubjectID:            run.ID,
		EventID:              e.ID,
		Title:                notifications.Shorten(item.Title(), notifications.MaxTitleLength),
		Body:                 notifications.Shorten(body, notifications.MaxBodyLength),
		Link:                 "/sessions/" + run.ID,
		EmailStatus:          h.emailStatus(),
	}, nil)
}

// failures says why a Session failed, in the words of the web app's Session
// page (session-words.ts), which also says what to do about it.
var failures = map[string]string{
	orchestration.InvalidSpec:       "The Session could not be handed to a worker.",
	"harness_failed":                "The Agent's harness stopped with an error, or the model did not answer.",
	"limit_reached":                 "The Agent reached its turn or cost limit.",
	"push_failed":                   "The Agent finished, but its commits could not be pushed.",
	"unsupported_mode":              "The worker is too old to run a Session that waits for its plan to be approved.",
	"unsupported_harness":           "The worker doesn't have the Agent's harness.",
	"worker_stopped":                "The worker running it was shut down.",
	"credentials_failed":            "The worker couldn't get the Session's credentials.",
	"repository_permission_missing": "Ivaldi's GitHub App lacks a permission it needs on the repository.",
	"clone_failed":                  "A repository couldn't be cloned, or none has the branch it was told to start from.",
	"setup_failed":                  "One of the Sandbox Profile's setup commands failed.",
	"model_credential_missing":      "The worker doesn't have the model credential the Agent names.",
	"sandbox_failed":                "The sandbox couldn't be created.",
	"sandbox_key_refused":           "The sandbox provider refused the worker's key.",
	"sandbox_lost":                  "The worker lost its connection to the sandbox.",
	"runner_lost":                   "The worker running it stopped answering.",
	"timed_out":                     "It ran for as long as the Sandbox Profile allows.",
	"unanswered":                    "Nobody answered the Agent's question in time.",
	"plan_not_approved":             "Nobody approved the Agent's plan in time.",
}

// failureText is why a Session failed, in words. A reason this version
// doesn't know is shown as it is.
func failureText(reason string) string {
	if text, ok := failures[reason]; ok {
		return text
	}
	return fmt.Sprintf("The worker reported %q.", reason)
}
