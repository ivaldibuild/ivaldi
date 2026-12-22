package workitem

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

const principal = "prn_01ARZ3NDEKTSV4RRFFQ69G5FAV"

func itemProps() NewWorkItemProps {
	return NewWorkItemProps{
		OrganizationID: "org", WorkspaceID: "workspace", ProjectID: "project",
		Number: 12, OwnerTeamID: "team", Title: "Add search",
	}
}

func newItem(t *testing.T) *WorkItem {
	t.Helper()
	w, err := NewWorkItem(itemProps(), nil)
	require.NoError(t, err)
	require.Equal(t, []aggregate.Event{WorkItemCreated{w.Snapshot()}}, w.PullEvents())
	return w
}

func TestNewWorkItem(t *testing.T) {
	w := newItem(t)
	assert.True(t, id.Valid("wki", w.ID()))
	assert.Equal(t, "org", w.OrganizationID())
	assert.Equal(t, "workspace", w.WorkspaceID())
	assert.Equal(t, "project", w.ProjectID())
	assert.Equal(t, int64(12), w.Number())
	assert.Equal(t, w.CreatedAt(), w.UpdatedAt())
	assert.Equal(t, StatusOpen, w.Status())
	assert.Equal(t, KindTask, w.Kind())
	assert.Equal(t, PriorityNone, w.Priority())
	assert.Equal(t, []string{}, w.Labels())
	assert.Equal(t, []AcceptanceCriterionSnapshot{}, w.AcceptanceCriteria())
	assert.Nil(t, w.AssigneePrincipalID())
	assert.Nil(t, w.StartedAt())
	assert.Nil(t, w.CompletedAt())
	assert.Nil(t, w.BlockedReason())
}

func TestInitialStatusTimestamps(t *testing.T) {
	now := clock.Now()
	clock.Fix(t, now)
	p := itemProps()
	p.Kind, p.Priority = KindTask, PriorityNone
	for _, status := range []Status{StatusInProgress, StatusInReview, StatusDone, StatusCancelled} {
		t.Run(string(status), func(t *testing.T) {
			p.Status = status
			w, err := NewWorkItem(p, nil)
			require.NoError(t, err)
			if status == StatusInProgress || status == StatusInReview {
				assert.Equal(t, &now, w.StartedAt())
				assert.Nil(t, w.CompletedAt())
			} else {
				assert.Nil(t, w.StartedAt())
				assert.Equal(t, &now, w.CompletedAt())
			}

			// Rebuilding must never invent a missing timestamp.
			_, err = NewWorkItem(p, new(w.ID()))
			require.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestRebuildWorkItem(t *testing.T) {
	now := clock.Now()
	p := itemProps()
	p.Kind, p.Priority, p.Status = KindBug, PriorityHigh, StatusDone
	p.Description, p.Labels = "Query results", []string{"api", "ui"}
	p.AssigneePrincipalID = new(principal)
	p.CreatedAt, p.StartedAt = new(now.Add(-time.Hour)), new(now.Add(-time.Minute))
	p.CompletedAt, p.ArchivedAt, p.UpdatedAt = &now, &now, &now
	e := Evidence{Kind: EvidenceCheck, Reference: "test-1", MetByPrincipalID: principal, MetAt: now}
	p.AcceptanceCriteria = []NewAcceptanceCriterionProps{{
		ID: new(id.New("wac")), Description: "Empty query returns no results", Evidence: &e,
		CreatedAt: p.CreatedAt, UpdatedAt: &now,
	}}
	w, err := NewWorkItem(p, new(id.New("wki")))
	require.NoError(t, err)
	assert.False(t, w.IsNew())
	assert.Empty(t, w.PullEvents())
	s := w.Snapshot()
	assert.Equal(t, *p.CreatedAt, s.CreatedAt)
	assert.Equal(t, p.StartedAt, s.StartedAt)
	assert.Equal(t, p.CompletedAt, s.CompletedAt)
	assert.Equal(t, p.ArchivedAt, s.ArchivedAt)
	require.Len(t, s.AcceptanceCriteria, 1)
	assert.Equal(t, *p.AcceptanceCriteria[0].ID, s.AcceptanceCriteria[0].ID)
	assert.True(t, s.AcceptanceCriteria[0].Met)
	assert.Equal(t, &e, s.AcceptanceCriteria[0].Evidence)

	// Neither the constructor inputs nor a snapshot can change the aggregate.
	p.Labels[0], *p.AssigneePrincipalID, e.Reference = "changed", "changed", "changed"
	*p.StartedAt = time.Time{}
	copy := w.Snapshot()
	copy.Labels[0], *copy.AssigneePrincipalID, copy.AcceptanceCriteria[0].Evidence.Reference = "other", "other", "other"
	*copy.CompletedAt = time.Time{}
	assert.Equal(t, s, w.Snapshot())
}

func TestNewWorkItemRejectsInvalidInput(t *testing.T) {
	criterionID := id.New("wac")
	for name, change := range map[string]func(*NewWorkItemProps){
		"organization":           func(p *NewWorkItemProps) { p.OrganizationID = "" },
		"workspace":              func(p *NewWorkItemProps) { p.WorkspaceID = "" },
		"project":                func(p *NewWorkItemProps) { p.ProjectID = "" },
		"number":                 func(p *NewWorkItemProps) { p.Number = 0 },
		"owner":                  func(p *NewWorkItemProps) { p.OwnerTeamID = "" },
		"assignee":               func(p *NewWorkItemProps) { p.AssigneePrincipalID = new("team") },
		"title":                  func(p *NewWorkItemProps) { p.Title = " " },
		"long title":             func(p *NewWorkItemProps) { p.Title = strings.Repeat("é", 513) },
		"label":                  func(p *NewWorkItemProps) { p.Labels = []string{" "} },
		"kind":                   func(p *NewWorkItemProps) { p.Kind = "bad" },
		"priority":               func(p *NewWorkItemProps) { p.Priority = "bad" },
		"status":                 func(p *NewWorkItemProps) { p.Status = "bad" },
		"blocked without reason": func(p *NewWorkItemProps) { p.Status = StatusBlocked },
		"open with completion":   func(p *NewWorkItemProps) { p.CompletedAt = new(clock.Now()) },
		"duplicate criteria": func(p *NewWorkItemProps) {
			c := NewAcceptanceCriterionProps{ID: &criterionID, Description: "Works"}
			p.AcceptanceCriteria = []NewAcceptanceCriterionProps{c, c}
		},
		"criterion ID": func(p *NewWorkItemProps) {
			p.AcceptanceCriteria = []NewAcceptanceCriterionProps{{ID: new(id.New("wki")), Description: "Works"}}
		},
		"incomplete evidence": func(p *NewWorkItemProps) {
			p.AcceptanceCriteria = []NewAcceptanceCriterionProps{{
				Description: "Works",
				Evidence:    &Evidence{Kind: EvidenceNote, Reference: "Verified", MetByPrincipalID: principal},
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := itemProps()
			change(&p)
			_, err := NewWorkItem(p, nil)
			require.ErrorIs(t, err, ErrInvalid)
		})
	}
	_, err := NewWorkItem(itemProps(), &criterionID)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestUpdateAndAssign(t *testing.T) {
	w := newItem(t)
	p := UpdateWorkItemProps{
		Title: new(" Search "), Description: new("Find results"), Kind: new(KindFeature),
		Priority: new(PriorityUrgent), OwnerTeamID: new("other"), Labels: []string{" ui ", "api", "ui"},
	}
	require.NoError(t, w.Update(p))
	assert.Equal(t, "Search", w.Title())
	assert.Equal(t, "Find results", w.Description())
	assert.Equal(t, KindFeature, w.Kind())
	assert.Equal(t, PriorityUrgent, w.Priority())
	assert.Equal(t, "other", w.OwnerTeamID())
	assert.Equal(t, []string{"api", "ui"}, w.Labels())
	assert.Equal(t, []aggregate.Event{WorkItemUpdated{w.Snapshot()}}, w.PullEvents())
	require.NoError(t, w.Update(p))
	before := w.Snapshot()
	require.ErrorIs(t, w.Update(UpdateWorkItemProps{Title: new("Changed"), Labels: []string{""}}), ErrInvalid)
	require.ErrorIs(t, w.Update(UpdateWorkItemProps{Title: new("Changed"), Priority: new(Priority("bad"))}), ErrInvalid)
	require.ErrorIs(t, w.Assign(new("bad")), ErrInvalid)
	assert.Equal(t, before, w.Snapshot())
	assert.Empty(t, w.PullEvents())
	require.NoError(t, w.Update(UpdateWorkItemProps{Labels: []string{}}))
	assert.Equal(t, []string{}, w.Labels())
	w.PullEvents()

	require.NoError(t, w.Assign(new(principal)))
	assigned := w.Snapshot()
	assert.Equal(t, new(principal), assigned.AssigneePrincipalID)
	require.NoError(t, w.Assign(new(principal)))
	require.NoError(t, w.Assign(nil))
	assert.Nil(t, w.AssigneePrincipalID())
	assert.Equal(t, []aggregate.Event{
		WorkItemAssigneeChanged{WorkItem: assigned},
		WorkItemAssigneeChanged{WorkItem: w.Snapshot(), PreviousAssigneePrincipalID: new(principal)},
	}, w.PullEvents())
}

func TestStatusFollowsDirectMoves(t *testing.T) {
	w := newItem(t)
	start := clock.Now()
	clock.Fix(t, start)
	require.NoError(t, w.ChangeStatus(StatusReady, ""))
	assert.Nil(t, w.StartedAt())
	require.NoError(t, w.ChangeStatus(StatusInProgress, ""))
	assert.Equal(t, &start, w.StartedAt())
	w.PullEvents()

	later := start.Add(time.Hour)
	clock.Fix(t, later)
	require.NoError(t, w.ChangeStatus(StatusBlocked, " awaiting review "))
	assert.Equal(t, new("awaiting review"), w.BlockedReason())
	assert.Equal(t, []aggregate.Event{WorkItemStatusChanged{w.Snapshot(), StatusInProgress}}, w.PullEvents())
	before := w.Snapshot()
	require.NoError(t, w.ChangeStatus(StatusBlocked, "awaiting review"))
	require.ErrorIs(t, w.ChangeStatus(StatusBlocked, " "), ErrInvalid)
	require.ErrorIs(t, w.ChangeStatus(StatusReady, "still waiting"), ErrInvalid)
	require.ErrorIs(t, w.ChangeStatus("unknown", ""), ErrInvalid)
	assert.Equal(t, before, w.Snapshot())
	assert.Empty(t, w.PullEvents())

	require.NoError(t, w.ChangeStatus(StatusInReview, ""))
	assert.Nil(t, w.BlockedReason())
	assert.Equal(t, &start, w.StartedAt())
	for _, status := range []Status{StatusDone, StatusCancelled} {
		require.NoError(t, w.ChangeStatus(status, ""))
		assert.Equal(t, &later, w.CompletedAt())
		require.NoError(t, w.ChangeStatus(StatusOpen, ""))
		assert.Nil(t, w.CompletedAt())
		assert.Equal(t, &start, w.StartedAt())
	}
}

func TestArchiveAndRestore(t *testing.T) {
	w := newItem(t)
	c, err := w.AddCriterion("Works")
	require.NoError(t, err)
	w.PullEvents()
	w.Archive()
	w.Archive()
	before := w.Snapshot()
	assert.True(t, w.Archived())
	assert.Equal(t, []aggregate.Event{WorkItemArchived{before}}, w.PullEvents())
	require.ErrorIs(t, w.Update(UpdateWorkItemProps{}), ErrArchived)
	require.ErrorIs(t, w.Assign(new(principal)), ErrArchived)
	require.ErrorIs(t, w.ChangeStatus(StatusDone, ""), ErrArchived)
	_, err = w.AddCriterion("Another")
	require.ErrorIs(t, err, ErrArchived)
	require.ErrorIs(t, w.UpdateCriterion(c.ID, "changed"), ErrArchived)
	require.ErrorIs(t, w.MoveCriterion(c.ID, 0), ErrArchived)
	require.ErrorIs(t, w.MarkCriterionMet(c.ID, EvidenceNote, "checked", principal), ErrArchived)
	require.ErrorIs(t, w.MarkCriterionUnmet(c.ID), ErrArchived)
	require.ErrorIs(t, w.RemoveCriterion(c.ID), ErrArchived)
	assert.Equal(t, before, w.Snapshot())
	assert.Empty(t, w.PullEvents())
	w.Restore()
	w.Restore()
	assert.False(t, w.Archived())
	assert.Equal(t, []aggregate.Event{WorkItemRestored{w.Snapshot()}}, w.PullEvents())
	require.NoError(t, w.RemoveCriterion(c.ID))
}
