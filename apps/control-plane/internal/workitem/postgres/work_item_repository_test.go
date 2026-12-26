package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/migrations"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

const (
	orgA    = "org_a"
	orgB    = "org_b"
	project = "project_a"
)

var t0 = time.Date(2026, 10, 20, 9, 30, 15, 123456000, time.UTC)

type fixture struct {
	db   *gorm.DB
	tx   *database.Transactor
	repo workitem.WorkItemRepository
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := databasetest.New(t, migrations.FS)
	clock.Fix(t, t0)
	return &fixture{db: db, tx: database.NewTransactor(db), repo: NewWorkItemRepository(db)}
}

func props(org, projectID string) workitem.NewWorkItemProps {
	return workitem.NewWorkItemProps{
		OrganizationID: org, WorkspaceID: "workspace_a", ProjectID: projectID,
		Title: "Search", OwnerTeamID: "team_a",
	}
}

// Allocate and save in the caller's transaction, as the service will.
func (f *fixture) create(ctx context.Context, p workitem.NewWorkItemProps) (*workitem.WorkItem, error) {
	var item *workitem.WorkItem
	err := f.tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		p.Number, err = f.repo.NextWorkItemNumber(ctx, p.OrganizationID, p.ProjectID)
		if err != nil {
			return err
		}
		item, err = workitem.NewWorkItem(p, nil)
		if err != nil {
			return err
		}
		return f.repo.CreateWorkItem(ctx, item)
	})
	return item, err
}

func (f *fixture) mustCreate(t *testing.T, p workitem.NewWorkItemProps) *workitem.WorkItem {
	t.Helper()
	item, err := f.create(t.Context(), p)
	require.NoError(t, err)
	return item
}

func TestWorkItemRoundTrip(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	assignee, reviewer := id.New("prn"), id.New("prn")
	p := props(orgA, project)
	p.Description = "Search by title"
	p.Kind, p.Priority = workitem.KindFeature, workitem.PriorityHigh
	p.Labels = []string{"ui", "commas, quotes \" and \\", "検索"}
	p.AssigneePrincipalID = &assignee
	p.Status = workitem.StatusInProgress
	p.AcceptanceCriteria = []workitem.NewAcceptanceCriterionProps{
		{Description: "Find matches"},
		{Description: "Order results"},
		{Description: "Show count", Evidence: &workitem.Evidence{
			Kind: workitem.EvidenceNote, Reference: "Checked manually", MetByPrincipalID: reviewer, MetAt: t0,
		}},
	}
	item := f.mustCreate(t, p)
	check := func() {
		t.Helper()
		got, err := f.repo.GetWorkItem(ctx, orgA, item.ID())
		require.NoError(t, err)
		assert.Equal(t, item.Snapshot(), got.Snapshot())
		assert.False(t, got.IsNew())
		assert.Empty(t, got.PullEvents())
		byNumber, err := f.repo.GetWorkItemByNumber(ctx, orgA, project, item.Number())
		require.NoError(t, err)
		assert.Equal(t, item.Snapshot(), byNumber.Snapshot())
	}
	check()
	require.Len(t, item.PullEvents(), 1, "saving must leave events for the service")
	criteria := item.AcceptanceCriteria()
	a, b, c := criteria[0].ID, criteria[1].ID, criteria[2].ID

	clock.Fix(t, t0.Add(time.Minute))
	require.NoError(t, item.MarkCriterionMet(a, workitem.EvidenceCheck, "check-1", reviewer))
	require.NoError(t, item.MarkCriterionMet(b, workitem.EvidencePullRequest, "pr-2", assignee))
	require.NoError(t, item.MoveCriterion(b, 0))
	require.NoError(t, item.RemoveCriterion(c))
	added, err := item.AddCriterion("Limit results")
	require.NoError(t, err)
	require.NoError(t, item.ProposeCriterionMet(added.ID, workitem.EvidenceNote, "Tried it", "ses_1", reviewer))
	clock.Fix(t, t0.Add(2*time.Minute))
	require.NoError(t, item.ChangeStatus(workitem.StatusBlocked, "Waiting for review"))
	require.NoError(t, item.Update(workitem.UpdateWorkItemProps{
		Title: new("New search"), Description: new(""), OwnerTeamID: new("team_b"),
		Kind: new(workitem.KindBug), Priority: new(workitem.PriorityLow), Labels: []string{},
	}))
	require.NoError(t, item.Assign(nil))
	require.NoError(t, f.repo.UpdateWorkItem(ctx, item))
	check()

	clock.Fix(t, t0.Add(3*time.Minute))
	require.NoError(t, item.MarkCriterionUnmet(a))
	require.NoError(t, item.UpdateCriterion(b, "Order by title"))
	require.NoError(t, item.MarkCriterionMet(added.ID, workitem.EvidenceCommit, "abc123", reviewer))
	require.NoError(t, item.ChangeStatus(workitem.StatusDone, ""))
	require.NoError(t, item.Assign(&reviewer))
	clock.Fix(t, t0.Add(4*time.Minute))
	item.Archive()
	require.NoError(t, f.repo.UpdateWorkItem(ctx, item))
	check()

	item.Restore()
	require.NoError(t, item.ChangeStatus(workitem.StatusOpen, ""))
	for _, criterion := range item.AcceptanceCriteria() {
		require.NoError(t, item.RemoveCriterion(criterion.ID))
	}
	require.NoError(t, f.repo.UpdateWorkItem(ctx, item))
	check()
}

func TestWorkItemTenantIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	p := props(orgA, project)
	p.AcceptanceCriteria = []workitem.NewAcceptanceCriterionProps{{Description: "Private criterion"}}
	item := f.mustCreate(t, p)

	_, err := f.repo.GetWorkItem(ctx, orgB, item.ID())
	require.ErrorIs(t, err, workitem.ErrNotFound)
	_, err = f.repo.GetWorkItemByNumber(ctx, orgB, project, item.Number())
	require.ErrorIs(t, err, workitem.ErrNotFound)
	_, err = f.repo.GetWorkItemByNumber(ctx, orgA, "other", item.Number())
	require.ErrorIs(t, err, workitem.ErrNotFound)
	err = f.tx.WithinTx(ctx, func(ctx context.Context) error {
		_, err := f.repo.GetWorkItemForUpdate(ctx, orgB, item.ID())
		return err
	})
	require.ErrorIs(t, err, workitem.ErrNotFound)
	page, err := f.repo.ListWorkItems(ctx, workitem.ListWorkItemsQuery{OrganizationID: orgB, IncludeArchived: true})
	require.NoError(t, err)
	assert.Empty(t, page.Items)
	assert.Zero(t, page.TotalCount)

	// A different Organization may use the same Project number.
	other := f.mustCreate(t, props(orgB, project))
	require.Equal(t, item.Number(), other.Number())
	got, err := f.repo.GetWorkItemByNumber(ctx, orgB, project, item.Number())
	require.NoError(t, err)
	assert.Equal(t, other.Snapshot(), got.Snapshot())

	p = props(orgB, project)
	p.Kind, p.Status, p.Priority = other.Kind(), other.Status(), other.Priority()
	p.Number, p.Title = other.Number(), "Overwrite"
	wrongTenant, err := workitem.NewWorkItem(p, new(item.ID()))
	require.NoError(t, err)
	require.ErrorIs(t, f.repo.UpdateWorkItem(ctx, wrongTenant), workitem.ErrNotFound)

	// Even a valid parent cannot overwrite another Work Item's criterion.
	p.AcceptanceCriteria = []workitem.NewAcceptanceCriterionProps{{
		ID: new(item.AcceptanceCriteria()[0].ID), Description: "Overwrite",
	}}
	wrongChild, err := workitem.NewWorkItem(p, new(other.ID()))
	require.NoError(t, err)
	require.ErrorIs(t, f.repo.UpdateWorkItem(ctx, wrongChild), workitem.ErrConflict)
	for _, want := range []*workitem.WorkItem{item, other} {
		got, err := f.repo.GetWorkItem(ctx, want.OrganizationID(), want.ID())
		require.NoError(t, err)
		assert.Equal(t, want.Snapshot(), got.Snapshot())
	}
}

func TestWorkItemTransactions(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	p := props(orgA, project)
	p.AcceptanceCriteria = []workitem.NewAcceptanceCriterionProps{{Description: "One"}}
	item := f.mustCreate(t, p)
	rollback := errors.New("rollback")
	err := f.tx.WithinTx(ctx, func(txCtx context.Context) error {
		locked, err := f.repo.GetWorkItemForUpdate(txCtx, orgA, item.ID())
		require.NoError(t, err)
		assert.Equal(t, item.Snapshot(), locked.Snapshot())
		err = f.db.Exec("SELECT 1 FROM work_item.work_items WHERE organization_id = ? AND id = ? FOR UPDATE NOWAIT", orgA, item.ID()).Error
		require.ErrorContains(t, err, "55P03")
		locked.Archive()
		require.NoError(t, f.repo.UpdateWorkItem(txCtx, locked))
		created, err := f.create(txCtx, p)
		require.NoError(t, err)
		assert.Equal(t, int64(2), created.Number())
		page, err := f.repo.ListWorkItems(txCtx, workitem.ListWorkItemsQuery{OrganizationID: orgA})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Equal(t, created.Snapshot(), page.Items[0].Snapshot())
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	got, err := f.repo.GetWorkItem(ctx, orgA, item.ID())
	require.NoError(t, err)
	assert.Equal(t, item.Snapshot(), got.Snapshot())
	_, err = f.repo.GetWorkItemByNumber(ctx, orgA, project, 2)
	require.ErrorIs(t, err, workitem.ErrNotFound)
	assert.Equal(t, int64(2), f.mustCreate(t, p).Number(), "rolled back numbers are available again")

	// A child insert failure must also roll back the parent outside a service transaction.
	p.Number = 3
	p.AcceptanceCriteria[0].ID = new(item.AcceptanceCriteria()[0].ID)
	bad, err := workitem.NewWorkItem(p, nil)
	require.NoError(t, err)
	require.ErrorIs(t, f.repo.CreateWorkItem(ctx, bad), workitem.ErrConflict)
	_, err = f.repo.GetWorkItem(ctx, orgA, bad.ID())
	require.ErrorIs(t, err, workitem.ErrNotFound)
}

func TestConcurrentWorkItemNumbers(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	const count = 16
	type result struct {
		item *workitem.WorkItem
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, count)
	for range count {
		go func() {
			<-start
			item, err := f.create(ctx, props(orgA, project))
			results <- result{item, err}
		}()
	}
	close(start)
	var numbers []int64
	for range count {
		r := <-results
		if assert.NoError(t, r.err) {
			numbers = append(numbers, r.item.Number())
		}
	}
	require.Len(t, numbers, count)
	slices.Sort(numbers)
	for i, n := range numbers {
		assert.Equal(t, int64(i+1), n)
	}
	page, err := f.repo.ListWorkItems(ctx, workitem.ListWorkItemsQuery{OrganizationID: orgA, ProjectID: project})
	require.NoError(t, err)
	assert.Equal(t, count, page.TotalCount)
	assert.Equal(t, int64(1), f.mustCreate(t, props(orgA, "other")).Number())
	assert.Equal(t, int64(1), f.mustCreate(t, props(orgB, project)).Number())
}

func TestListWorkItems(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	alice, bob := id.New("prn"), id.New("prn")
	p := props(orgA, project)
	p.AssigneePrincipalID = &alice
	p.Status = workitem.StatusReady
	p.AcceptanceCriteria = []workitem.NewAcceptanceCriterionProps{{Description: "Match"}, {Description: "Order"}}
	a := f.mustCreate(t, p)
	p.OrganizationID = orgB
	f.mustCreate(t, p) // Same filters in another Organization.
	p.OrganizationID = orgA
	archived := f.mustCreate(t, p)
	archived.Archive()
	require.NoError(t, f.repo.UpdateWorkItem(ctx, archived))

	p.OwnerTeamID, p.AssigneePrincipalID = "team_b", &bob
	p.AcceptanceCriteria = nil
	b := f.mustCreate(t, p)
	p.ProjectID, p.Status = "project_b", workitem.StatusOpen
	p.AssigneePrincipalID = &alice
	c := f.mustCreate(t, p)
	p.ProjectID, p.WorkspaceID, p.OwnerTeamID = "project_c", "workspace_b", "team_a"
	p.AssigneePrincipalID = nil
	d := f.mustCreate(t, p)

	check := func(query workitem.ListWorkItemsQuery, want ...*workitem.WorkItem) {
		t.Helper()
		query.OrganizationID = orgA
		page, err := f.repo.ListWorkItems(ctx, query)
		require.NoError(t, err)
		assert.Equal(t, len(want), page.TotalCount)
		expected := make([]workitem.WorkItemSnapshot, len(want))
		for i, w := range want {
			expected[i] = w.Snapshot()
		}
		got := make([]workitem.WorkItemSnapshot, len(page.Items))
		for i, w := range page.Items {
			got[i] = w.Snapshot()
		}
		assert.ElementsMatch(t, expected, got)
	}
	check(workitem.ListWorkItemsQuery{}, a, b, c, d)
	check(workitem.ListWorkItemsQuery{ProjectID: project}, a, b)
	check(workitem.ListWorkItemsQuery{WorkspaceID: "workspace_a"}, a, b, c)
	check(workitem.ListWorkItemsQuery{OwnerTeamID: "team_a"}, a, d)
	check(workitem.ListWorkItemsQuery{AssigneePrincipalID: alice}, a, c)
	check(workitem.ListWorkItemsQuery{Status: workitem.StatusOpen}, c, d)
	check(workitem.ListWorkItemsQuery{ProjectID: project, WorkspaceID: "workspace_b"})
	check(workitem.ListWorkItemsQuery{ProjectID: project, OwnerTeamID: "team_a", AssigneePrincipalID: alice,
		Status: workitem.StatusReady, IncludeArchived: true}, a, archived)
}

func TestWorkItemPaging(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	// All creation times are equal, so only the ID separates page boundaries.
	var ids []string
	for _, title := range []string{"C", "B", "E", "A", "D"} {
		p := props(orgA, project)
		p.Title = title
		p.AcceptanceCriteria = []workitem.NewAcceptanceCriterionProps{{Description: title}}
		ids = append(ids, f.mustCreate(t, p).ID())
		f.mustCreate(t, props(orgA, "other"))
	}
	slices.Sort(ids)
	q := workitem.ListWorkItemsQuery{OrganizationID: orgA, ProjectID: project, Page: pagination.Query{Limit: 2}}
	read := func(want []string) *pagination.Result[*workitem.WorkItem] {
		t.Helper()
		page, err := f.repo.ListWorkItems(ctx, q)
		require.NoError(t, err)
		assert.Equal(t, len(ids), page.TotalCount)
		require.Len(t, page.Items, len(want))
		for i, item := range page.Items {
			assert.Equal(t, want[i], item.ID())
			require.Len(t, item.AcceptanceCriteria(), 1)
			assert.Equal(t, item.Title(), item.AcceptanceCriteria()[0].Description)
		}
		return page
	}
	first := read(ids[:2])
	assert.False(t, first.HasPrevious)
	require.True(t, first.HasNext)
	q.Page.NextCursor = first.NextCursor
	middle := read(ids[2:4])
	assert.True(t, middle.HasPrevious)
	require.True(t, middle.HasNext)
	q.Page.NextCursor = middle.NextCursor
	last := read(ids[4:])
	assert.False(t, last.HasNext)
	require.True(t, last.HasPrevious)
	q.Page.NextCursor, q.Page.PreviousCursor = nil, last.PreviousCursor
	read(ids[2:4])

	q.Page = pagination.Query{Limit: 2, SortBy: "title", SortOrder: pagination.SortDescending}
	page, err := f.repo.ListWorkItems(ctx, q)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, "E", page.Items[0].Title())
	assert.Equal(t, "D", page.Items[1].Title())
	for _, invalid := range []pagination.Query{
		{SortBy: "missing"}, {NextCursor: new("invalid")}, {SortBy: "title", NextCursor: first.NextCursor},
	} {
		q.Page = invalid
		_, err := f.repo.ListWorkItems(ctx, q)
		require.ErrorIs(t, err, workitem.ErrInvalid)
	}
}
