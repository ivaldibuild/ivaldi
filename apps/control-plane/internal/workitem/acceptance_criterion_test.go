package workitem

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

func TestCriterionOrderAndEvents(t *testing.T) {
	w := newItem(t)
	a, err := w.AddCriterion("Sort results")
	require.NoError(t, err)
	assert.True(t, id.Valid("wac", a.ID))
	assert.Equal(t, 0, a.Position)
	assert.False(t, a.Met)
	assert.Nil(t, a.Evidence)
	afterAdd := w.Snapshot()
	b, err := w.AddCriterion("Limit to ten")
	require.NoError(t, err)
	assert.Equal(t, 1, b.Position)
	afterSecond := w.Snapshot()
	require.NoError(t, w.MoveCriterion(b.ID, 0))
	afterMove := w.Snapshot()
	a.Position, b.Position = 1, 0
	assert.Equal(t, []AcceptanceCriterionSnapshot{b, a}, w.AcceptanceCriteria())
	require.NoError(t, w.MoveCriterion(b.ID, 0))
	require.NoError(t, w.RemoveCriterion(b.ID))
	a.Position = 0
	assert.Equal(t, []AcceptanceCriterionSnapshot{a}, w.AcceptanceCriteria())
	assert.Equal(t, []aggregate.Event{
		WorkItemCriterionAdded{afterAdd, a.ID},
		WorkItemCriterionAdded{afterSecond, b.ID},
		WorkItemCriterionMoved{afterMove, b.ID},
		WorkItemCriterionRemoved{w.Snapshot(), b.ID},
	}, w.PullEvents())

	before := w.Snapshot()
	require.ErrorIs(t, w.RemoveCriterion(b.ID), ErrNotFound)
	require.ErrorIs(t, w.MoveCriterion(a.ID, -1), ErrInvalid)
	require.ErrorIs(t, w.MoveCriterion(a.ID, 1), ErrInvalid)
	require.ErrorIs(t, w.UpdateCriterion(a.ID, " "), ErrInvalid)
	_, err = w.AddCriterion("")
	require.ErrorIs(t, err, ErrInvalid)
	assert.Equal(t, before, w.Snapshot())
	assert.Empty(t, w.PullEvents())
}

func TestCriterionEvidence(t *testing.T) {
	w := newItem(t)
	c, err := w.AddCriterion("Sort results")
	require.NoError(t, err)
	w.PullEvents()
	now := clock.Now()
	clock.Fix(t, now)
	require.NoError(t, w.MarkCriterionMet(c.ID, EvidenceCheck, "check-1", principal))
	met := w.Snapshot()
	got := met.AcceptanceCriteria[0]
	assert.True(t, got.Met)
	assert.Equal(t, &Evidence{Kind: EvidenceCheck, Reference: "check-1", MetByPrincipalID: principal, MetAt: now}, got.Evidence)
	assert.Equal(t, now, got.UpdatedAt)
	assert.Equal(t, now, met.UpdatedAt)
	clock.Fix(t, now.Add(time.Hour))
	require.NoError(t, w.MarkCriterionMet(c.ID, EvidenceCheck, "check-1", principal))
	require.NoError(t, w.UpdateCriterion(c.ID, c.Description))
	require.ErrorIs(t, w.MarkCriterionMet(c.ID, "url", "link", principal), ErrInvalid)
	require.ErrorIs(t, w.MarkCriterionMet(c.ID, EvidenceNote, " ", principal), ErrInvalid)
	require.ErrorIs(t, w.MarkCriterionMet(c.ID, EvidenceCommit, "abc", ""), ErrInvalid)
	assert.Equal(t, met, w.Snapshot())
	require.NoError(t, w.MarkCriterionUnmet(c.ID))
	require.NoError(t, w.MarkCriterionUnmet(c.ID))
	assert.False(t, w.AcceptanceCriteria()[0].Met)
	assert.Nil(t, w.AcceptanceCriteria()[0].Evidence)
	assert.Equal(t, []aggregate.Event{WorkItemCriterionMet{met, c.ID}, WorkItemCriterionUnmet{w.Snapshot(), c.ID}}, w.PullEvents())

	require.NoError(t, w.MarkCriterionMet(c.ID, EvidenceCommit, "abc", principal))
	require.NoError(t, w.MarkCriterionMet(c.ID, EvidencePullRequest, "pr-2", principal))
	assert.Equal(t, EvidencePullRequest, w.AcceptanceCriteria()[0].Evidence.Kind)
	w.PullEvents()
	require.NoError(t, w.UpdateCriterion(c.ID, "Sort by date"))
	assert.Equal(t, "Sort by date", w.AcceptanceCriteria()[0].Description)
	assert.False(t, w.AcceptanceCriteria()[0].Met)
	assert.Nil(t, w.AcceptanceCriteria()[0].Evidence)
	assert.Equal(t, []aggregate.Event{WorkItemCriterionUpdated{w.Snapshot(), c.ID}}, w.PullEvents())
}

func TestCriterionProposal(t *testing.T) {
	w := newItem(t)
	c, err := w.AddCriterion("Sort results")
	require.NoError(t, err)
	w.PullEvents()
	now := clock.Now()
	clock.Fix(t, now)
	require.NoError(t, w.ProposeCriterionMet(c.ID, EvidenceCheck, "go test ./...", "ses_1", principal))
	proposed := w.Snapshot()
	got := proposed.AcceptanceCriteria[0]
	assert.False(t, got.Met, "only a person marks a criterion met")
	assert.Nil(t, got.Evidence)
	assert.Equal(t, &Proposal{Kind: EvidenceCheck, Reference: "go test ./...", SessionID: "ses_1", ProposedByPrincipalID: principal, ProposedAt: now}, got.Proposal)

	clock.Fix(t, now.Add(time.Hour))
	require.NoError(t, w.ProposeCriterionMet(c.ID, EvidenceCheck, "go test ./...", "ses_1", principal))
	require.ErrorIs(t, w.ProposeCriterionMet(c.ID, EvidenceCheck, " ", "ses_1", principal), ErrInvalid)
	require.ErrorIs(t, w.ProposeCriterionMet(c.ID, EvidenceCheck, "x", "", principal), ErrInvalid)
	assert.Equal(t, proposed, w.Snapshot())

	require.NoError(t, w.MarkCriterionMet(c.ID, EvidenceCheck, "go test ./...", principal))
	assert.Nil(t, w.AcceptanceCriteria()[0].Proposal, "marking it met settles the proposal")
	met := w.Snapshot()
	require.ErrorIs(t, w.ProposeCriterionMet(c.ID, EvidenceCommit, "abc", "ses_1", principal), ErrCriterionMet)
	assert.Equal(t, []aggregate.Event{WorkItemCriterionProposed{proposed, c.ID}, WorkItemCriterionMet{met, c.ID}}, w.PullEvents())

	for name, clear := range map[string]func() error{
		"turning it down":          func() error { return w.MarkCriterionUnmet(c.ID) },
		"changing the description": func() error { return w.UpdateCriterion(c.ID, "Sort by date") },
	} {
		require.NoError(t, w.MarkCriterionUnmet(c.ID))
		require.NoError(t, w.ProposeCriterionMet(c.ID, EvidenceCommit, "abc", "ses_1", principal))
		require.NoError(t, clear())
		assert.Nil(t, w.AcceptanceCriteria()[0].Proposal, name)
	}
}
