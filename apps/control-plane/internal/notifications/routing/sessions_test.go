package routing

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/notifications"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

func (w *world) Session(context.Context, string, string, bool) (*orchestration.Session, error) {
	run := *w.run
	return &run, nil
}

func (w *world) GetWorkItem(context.Context, string, string) (*workitem.WorkItem, error) {
	return w.item, nil
}

// newSessionWorld has ada's Session running.
func newSessionWorld(t *testing.T, opts ...Option) (*world, *events.Router) {
	t.Helper()
	w, router := newWorld(t, opts...)
	item, err := workitem.NewWorkItem(workitem.NewWorkItemProps{
		OrganizationID: org, WorkspaceID: "wsp_1", ProjectID: "prj_web", Number: 1,
		Title: "Fix the sign-in redirect", Kind: workitem.KindTask, OwnerTeamID: squad,
	}, nil)
	require.NoError(t, err)
	w.item = item
	w.run = &orchestration.Session{
		ID: "ses_1", OrganizationID: org, WorkItemID: item.ID(), DelegatorPrincipalID: ada, Status: orchestration.Running,
	}
	return w, router
}

// move changes the Session's status and returns the event that says so.
func (w *world) move(t *testing.T, status orchestration.SessionStatus, reason string) orchestration.SessionStatusChanged {
	t.Helper()
	require.NoError(t, w.run.Transition(status, reason))
	return orchestration.SessionStatusChanged{SessionID: w.run.ID, WorkItemID: w.run.WorkItemID, Status: status, Reason: reason}
}

func TestTheDelegatorIsToldWhenTheirSessionWaits(t *testing.T) {
	mail := &mailer{}
	w, router := newSessionWorld(t, WithEmail(mail, "https://ivaldi.example.com", time.Minute))
	env := dispatch(t, router, w.move(t, orchestration.Waiting, ""))
	require.NoError(t, router.Dispatch(context.Background(), env))

	require.Len(t, w.stored, 1, "a redelivered event adds nothing")
	s := w.stored[0].Snapshot()
	assert.Equal(t, notifications.KindSessionWaiting, s.Kind)
	assert.Equal(t, ada, s.RecipientPrincipalID)
	assert.Equal(t, "Fix the sign-in redirect", s.Title)
	assert.Equal(t, "/sessions/ses_1", s.Link)
	require.Len(t, mail.sent, 1)
	assert.Equal(t, "Session waiting for you: Fix the sign-in redirect", mail.sent[0].Subject)
	assert.Contains(t, mail.sent[0].Body, "https://ivaldi.example.com/sessions/ses_1")

	dispatch(t, router, w.move(t, orchestration.Running, ""))
	require.Len(t, w.stored, 1)
	assert.NotNil(t, w.stored[0].Snapshot().ResolvedAt, "it no longer waits")
}

func TestTheDelegatorIsToldThatAPlanWaits(t *testing.T) {
	w, router := newSessionWorld(t)
	w.run.Question = &orchestration.Question{Kind: orchestration.KindPlan}
	dispatch(t, router, w.move(t, orchestration.Waiting, ""))
	require.Len(t, w.stored, 1)
	assert.Contains(t, w.stored[0].Snapshot().Body, "approve it")
}

func TestStoppingAWaitingSessionResolvesItsAsk(t *testing.T) {
	w, router := newSessionWorld(t)
	dispatch(t, router, w.move(t, orchestration.Waiting, ""))
	dispatch(t, router, w.move(t, orchestration.Cancelled, ""))
	require.Len(t, w.stored, 1, "a stop tells no one")
	assert.NotNil(t, w.stored[0].Snapshot().ResolvedAt)
}

func TestTheDelegatorIsToldWhyTheirSessionFailed(t *testing.T) {
	for reason, body := range map[string]string{
		"unanswered":  "Nobody answered the Agent's question in time.",
		"new_problem": `The worker reported "new_problem".`,
	} {
		t.Run(reason, func(t *testing.T) {
			w, router := newSessionWorld(t)
			dispatch(t, router, w.move(t, orchestration.Waiting, ""))
			dispatch(t, router, w.move(t, orchestration.Failed, reason))

			require.Len(t, w.stored, 2)
			assert.NotNil(t, w.stored[0].Snapshot().ResolvedAt, "it no longer waits")
			failed := w.stored[1].Snapshot()
			assert.Equal(t, notifications.KindSessionFailed, failed.Kind)
			assert.Equal(t, ada, failed.RecipientPrincipalID)
			assert.Equal(t, body, failed.Body)
			assert.Nil(t, failed.ResolvedAt)
		})
	}
}

func TestSessionEventsHandledOutOfOrder(t *testing.T) {
	t.Run("a wait that is over is not announced", func(t *testing.T) {
		w, router := newSessionWorld(t)
		waiting := w.move(t, orchestration.Waiting, "")
		w.move(t, orchestration.Running, "")
		dispatch(t, router, waiting)
		assert.Empty(t, w.stored)
	})
	t.Run("a wait that ends while it is announced is resolved", func(t *testing.T) {
		w, router := newSessionWorld(t)
		w.onCreate = func() { w.move(t, orchestration.Running, "") }
		dispatch(t, router, w.move(t, orchestration.Waiting, ""))
		require.Len(t, w.stored, 1)
		assert.NotNil(t, w.stored[0].Snapshot().ResolvedAt)
	})
	t.Run("the end of an earlier wait leaves a new one", func(t *testing.T) {
		w, router := newSessionWorld(t)
		w.move(t, orchestration.Waiting, "")
		running := w.move(t, orchestration.Running, "")
		dispatch(t, router, w.move(t, orchestration.Waiting, ""))
		dispatch(t, router, running)
		require.Len(t, w.stored, 1)
		assert.Nil(t, w.stored[0].Snapshot().ResolvedAt)
	})
}

func TestNobodyIsToldAboutASessionNoPersonStarted(t *testing.T) {
	w, router := newSessionWorld(t)
	w.run.DelegatorPrincipalID = agent // not an active user
	dispatch(t, router, w.move(t, orchestration.Failed, "harness_failed"))
	assert.Empty(t, w.stored)
}

func TestTheDelegatorIsToldWhatBecameOfAPullRequest(t *testing.T) {
	merged, closed := notifications.KindPullRequestMerged, notifications.KindPullRequestClosed
	for body, tt := range map[string]struct {
		status vcs.PullRequestStatus
		item   workitem.Status
		unmet  int
		kind   notifications.Kind
	}{
		"Pull request #7 was merged. The Work Item is done.":                                                       {vcs.PullRequestMerged, workitem.StatusDone, 0, merged},
		"Pull request #7 was merged. Confirm the acceptance criteria that are left, then mark the Work Item done.": {vcs.PullRequestMerged, workitem.StatusInReview, 1, merged},
		"Pull request #7 was closed without being merged. The Work Item is ready to be worked on again.":           {vcs.PullRequestClosed, workitem.StatusReady, 1, closed},
		"": {vcs.PullRequestOpen, workitem.StatusInReview, 1, ""},
	} {
		t.Run(string(tt.status)+" "+string(tt.item), func(t *testing.T) {
			w, router := newSessionWorld(t)
			dispatch(t, router, orchestration.SessionPullRequestChanged{
				SessionID: w.run.ID, WorkItemID: w.run.WorkItemID, Number: 7,
				Status: tt.status, WorkItemStatus: string(tt.item), UnmetCriteria: tt.unmet,
			})
			if tt.kind == "" {
				assert.Empty(t, w.stored)
				return
			}
			require.Len(t, w.stored, 1)
			told := w.stored[0].Snapshot()
			assert.Equal(t, tt.kind, told.Kind)
			assert.Equal(t, ada, told.RecipientPrincipalID)
			assert.Equal(t, body, told.Body)
		})
	}
}
