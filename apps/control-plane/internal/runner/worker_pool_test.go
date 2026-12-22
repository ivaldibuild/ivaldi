package runner

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/id"
)

func TestWorkerPoolLifecycle(t *testing.T) {
	in := CreateWorkerPoolInput{OrganizationID: "org_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: "West Coast", SandboxProvider: "exe.dev"}
	p, err := NewWorkerPool(in)
	require.NoError(t, err)
	require.True(t, id.Valid("wpl", p.ID()))
	require.NoError(t, p.Rename("New name"))
	require.Equal(t, "west-coast", p.Slug())
	p.Archive()
	p.Archive()
	require.ErrorIs(t, p.Rename("Archived"), ErrArchived)
	loaded, err := LoadWorkerPool(p.Snapshot())
	require.NoError(t, err)
	require.Empty(t, loaded.PullEvents())
	require.True(t, loaded.Archived())
	p.Restore()
	p.Restore()
	require.False(t, p.Archived())
	events := p.PullEvents()
	require.Len(t, events, 4)
	for i, verb := range []string{"created", "updated", "archived", "restored"} {
		require.Equal(t, "runner.v1.worker_pool."+verb, events[i].EventName())
	}

	for _, invalid := range []CreateWorkerPoolInput{
		{OrganizationID: in.OrganizationID, DisplayName: in.DisplayName},
		{OrganizationID: in.OrganizationID, DisplayName: in.DisplayName, SandboxProvider: "bad provider"},
		{OrganizationID: in.OrganizationID, DisplayName: " ", Slug: "west", SandboxProvider: "boat"},
		{OrganizationID: in.OrganizationID, DisplayName: in.DisplayName, Slug: "bad slug", SandboxProvider: "boat"},
	} {
		_, err := NewWorkerPool(invalid)
		require.ErrorIs(t, err, ErrInvalid)
	}
}
