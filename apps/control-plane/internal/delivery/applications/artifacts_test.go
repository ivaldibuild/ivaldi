package applications

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

func TestCreateArtifact(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	l := w.lifecycle(t, wsActive, "l", false)
	app, _ := w.app(t, prjActive, "api", l)
	reg := w.registry(t, wsActive, "ghcr", false)
	foreignReg := w.registry(t, wsOther, "ghcr", false)
	oldReg := w.registry(t, wsActive, "old", true)

	t.Run("created", func(t *testing.T) {
		w.reset()
		a, err := w.svc.CreateArtifact(ctx, ada, delivery.CreateArtifactInput{
			OrganizationID: org, ApplicationID: app.ID(), Name: "api", ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/api", RegistryID: reg.ID(), Required: true,
		})
		require.NoError(t, err)
		assert.True(t, id.Valid(delivery.Artifact{}.Prefix(), a.ID()))
		assert.Equal(t, delivery.ArtifactDeclared, a.Source())
		assert.Equal(t, reg.ID(), *a.RegistryID())
		ev := w.lastAudit()
		assert.Equal(t, delivery.EventArtifactCreated, ev.Type)
		assert.Equal(t, a.Snapshot(), ev.After)
		assert.Equal(t, "dec-"+prjActive, ev.DecisionID)
		assert.Equal(t, a.Snapshot(), w.artifacts[a.ID()])
		assert.Equal(t, []string{"delivery.v1.artifact.created"}, w.eventTypes())
	})

	refusals := []struct {
		name       string
		artifact   string
		registryID string
		wantErr    error
	}{
		{"name taken", "api", "", delivery.ErrSlugTaken},
		{"registry in another workspace", "migrate", foreignReg.ID(), delivery.ErrWorkspaceMismatch},
		{"archived registry", "migrate", oldReg.ID(), delivery.ErrArchived},
		{"missing registry", "migrate", "reg_01JZ0000000000000000000099", delivery.ErrNotFound},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			before := w.state.clone()
			_, err := w.svc.CreateArtifact(ctx, ada, delivery.CreateArtifactInput{
				OrganizationID: org, ApplicationID: app.ID(), Name: tt.artifact, ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/x", RegistryID: tt.registryID,
			})
			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, before, w.state)
		})
	}

	t.Run("refused for an archived application", func(t *testing.T) {
		w.archiveApp(t, app)
		_, err := w.svc.CreateArtifact(ctx, ada, delivery.CreateArtifactInput{OrganizationID: org, ApplicationID: app.ID(), Name: "migrate", ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/migrate"})
		require.ErrorIs(t, err, delivery.ErrArchived)
	})

	t.Run("refused for a missing application", func(t *testing.T) {
		_, err := w.svc.CreateArtifact(ctx, ada, delivery.CreateArtifactInput{OrganizationID: org, ApplicationID: missingApp, Name: "migrate", ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/migrate"})
		require.ErrorIs(t, err, delivery.ErrNotFound)
	})
}

func TestChangeArtifact(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	l := w.lifecycle(t, wsActive, "l", false)
	app, _ := w.app(t, prjActive, "api", l)
	a := w.artifact(t, app, "api")
	w.artifact(t, app, "worker")
	reg := w.registry(t, wsActive, "ghcr", false)
	foreignReg := w.registry(t, wsOther, "ghcr", false)

	t.Run("list", func(t *testing.T) {
		got, err := w.svc.ListArtifacts(ctx, ada, org, app.ID(), false)
		require.NoError(t, err)
		assert.Len(t, got, 2)
	})

	t.Run("update", func(t *testing.T) {
		got, err := w.svc.UpdateArtifact(ctx, ada, org, a.ID(), delivery.UpdateArtifactProps{ArtifactName: ptr("ghcr.io/acme/api-v2"), Required: ptr(true)})
		require.NoError(t, err)
		assert.Equal(t, "ghcr.io/acme/api-v2", got.ArtifactName())
		assert.True(t, got.Required())
		assert.Equal(t, delivery.EventArtifactUpdated, w.lastAudit().Type)

		_, err = w.svc.UpdateArtifact(ctx, ada, org, a.ID(), delivery.UpdateArtifactProps{Name: ptr("worker")})
		require.ErrorIs(t, err, delivery.ErrSlugTaken)
	})

	t.Run("set and clear the registry", func(t *testing.T) {
		got, err := w.svc.SetArtifactRegistry(ctx, ada, org, a.ID(), reg.ID())
		require.NoError(t, err)
		assert.Equal(t, reg.ID(), *got.RegistryID())

		_, err = w.svc.SetArtifactRegistry(ctx, ada, org, a.ID(), foreignReg.ID())
		require.ErrorIs(t, err, delivery.ErrWorkspaceMismatch)

		got, err = w.svc.SetArtifactRegistry(ctx, ada, org, a.ID(), "")
		require.NoError(t, err)
		assert.Nil(t, got.RegistryID())
	})

	t.Run("declare an observed artifact", func(t *testing.T) {
		observed := must(delivery.NewArtifact(delivery.NewArtifactProps{OrganizationID: org, ApplicationID: app.ID(), Name: "sidecar", ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/sidecar", Source: delivery.ArtifactObserved}, nil))
		require.NoError(t, w.CreateArtifact(ctx, observed))

		got, err := w.svc.DeclareArtifact(ctx, ada, org, observed.ID())

		require.NoError(t, err)
		assert.Equal(t, delivery.ArtifactDeclared, got.Source())
		ev := w.lastAudit()
		assert.Equal(t, delivery.EventArtifactUpdated, ev.Type)
		assert.Equal(t, delivery.ArtifactObserved, ev.Before.(delivery.ArtifactSnapshot).Source)
	})

	t.Run("archive and restore", func(t *testing.T) {
		got, err := w.svc.ArchiveArtifact(ctx, ada, org, a.ID())
		require.NoError(t, err)
		assert.True(t, got.Archived())
		assert.Equal(t, delivery.EventArtifactArchived, w.lastAudit().Type)

		got, err = w.svc.RestoreArtifact(ctx, ada, org, a.ID())
		require.NoError(t, err)
		assert.False(t, got.Archived())
		assert.Equal(t, delivery.EventArtifactRestored, w.lastAudit().Type)

		n := len(w.audit)
		_, err = w.svc.RestoreArtifact(ctx, ada, org, a.ID())
		require.NoError(t, err)
		assert.Len(t, w.audit, n, "restoring an active artifact records nothing")
	})

	t.Run("restore is refused for an archived application", func(t *testing.T) {
		_, err := w.svc.ArchiveArtifact(ctx, ada, org, a.ID())
		require.NoError(t, err)
		w.archiveApp(t, app)

		_, err = w.svc.RestoreArtifact(ctx, ada, org, a.ID())
		require.ErrorIs(t, err, delivery.ErrArchived)
	})
}

func TestArtifactsInUse(t *testing.T) {
	ctx := context.Background()

	t.Run("archive is refused while an active channel rule is scoped to it", func(t *testing.T) {
		w := newWorld(t)
		l := w.lifecycle(t, wsActive, "l", false)
		app, _ := w.app(t, prjActive, "api", l)
		a := w.artifact(t, app, "api")
		ch := w.channel(t, app, l, "hotfix", gitRule(ptr(a.ID())))
		before := w.state.clone()

		_, err := w.svc.ArchiveArtifact(ctx, ada, org, a.ID())
		require.ErrorIs(t, err, delivery.ErrInUse)
		assert.Equal(t, before, w.state)

		_, err = w.svc.ArchiveChannel(ctx, ada, org, ch.ID())
		require.NoError(t, err)
		_, err = w.svc.ArchiveArtifact(ctx, ada, org, a.ID())
		require.NoError(t, err, "rules of archived channels do not hold the artifact")
	})

	t.Run("archive and rename are refused while a placement applies releases from it", func(t *testing.T) {
		w := newWorld(t)
		tg := w.target(t, w.env(t, wsActive, "staging"), "web")
		l := w.lifecycle(t, wsActive, "l", false)
		app, _ := w.app(t, prjActive, "api", l)
		chart := w.artifact(t, app, "chart")
		w.placement(t, app, tg, &delivery.ApplyConfig{DefinitionArtifact: "chart", ReleaseName: "demo"})
		before := w.state.clone()

		_, err := w.svc.ArchiveArtifact(ctx, ada, org, chart.ID())
		require.ErrorIs(t, err, delivery.ErrInUse)
		_, err = w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{Name: ptr("helm")})
		require.ErrorIs(t, err, delivery.ErrInUse)
		assert.Equal(t, before, w.state)

		_, err = w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{Name: ptr("chart"), Required: ptr(true)})
		require.NoError(t, err, "keeping the name is not a rename")

		_, err = w.svc.ConfigurePlacement(ctx, ada, org, app.ID(), tg.ID(), nil)
		require.NoError(t, err)
		_, err = w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{Name: ptr("helm")})
		require.NoError(t, err)
	})
}

// An archived Application's artifacts and Channels change only once it is
// restored.
func TestArchivedApplicationIsReadOnly(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	l := w.lifecycle(t, wsActive, "l", false)
	app, defaultCh := w.app(t, prjActive, "api", l)
	a := w.artifact(t, app, "api")
	w.archiveApp(t, app)
	before := w.state.clone()

	_, err := w.svc.UpdateChannel(ctx, ada, org, defaultCh.ID(), delivery.UpdateChannelProps{DisplayName: ptr("Renamed")})
	assert.ErrorIs(t, err, delivery.ErrArchived)
	_, err = w.svc.AddChannelRule(ctx, ada, org, defaultCh.ID(), gitRule(nil))
	assert.ErrorIs(t, err, delivery.ErrArchived)
	_, err = w.svc.UpdateArtifact(ctx, ada, org, a.ID(), delivery.UpdateArtifactProps{Required: ptr(false)})
	assert.ErrorIs(t, err, delivery.ErrArchived)
	_, err = w.svc.DeclareArtifact(ctx, ada, org, a.ID())
	assert.ErrorIs(t, err, delivery.ErrArchived)
	assert.Equal(t, before, w.state)
}

// A Helm chart repository holds only charts, named for the repository, and
// the service checks it however an artifact comes to use one.
func TestArtifactsInAChartRepository(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	l := w.lifecycle(t, wsActive, "l", false)
	app, _ := w.app(t, prjActive, "api", l)
	charts := must(delivery.NewRegistry(delivery.NewRegistryProps{
		OrganizationID: org, WorkspaceID: wsActive, DisplayName: "Charts", Kind: delivery.RegistryHelmHTTP, URL: "https://charts.example.com/acme",
	}, nil))
	charts.PullEvents()
	w.registries[charts.ID()] = charts.Snapshot()
	create := func(name string, kind delivery.ArtifactKind, published, registryID string) (*delivery.Artifact, error) {
		return w.svc.CreateArtifact(ctx, ada, delivery.CreateArtifactInput{
			OrganizationID: org, ApplicationID: app.ID(), Name: name, ArtifactKind: kind, ArtifactName: published, RegistryID: registryID,
		})
	}

	chart, err := create("chart", delivery.ArtifactHelmChart, "charts.example.com/acme/api", charts.ID())
	require.NoError(t, err)

	t.Run("a chart named for another place is refused", func(t *testing.T) {
		_, err := create("other", delivery.ArtifactHelmChart, "ghcr.io/acme/api", charts.ID())
		require.ErrorIs(t, err, delivery.ErrInvalid)
	})
	t.Run("an image is refused", func(t *testing.T) {
		_, err := create("image", delivery.ArtifactContainerImage, "charts.example.com/acme/api", charts.ID())
		require.ErrorIs(t, err, delivery.ErrInvalid)
	})
	t.Run("an image cannot be moved into one", func(t *testing.T) {
		image, err := create("api", delivery.ArtifactContainerImage, "ghcr.io/acme/api", "")
		require.NoError(t, err)
		_, err = w.svc.SetArtifactRegistry(ctx, ada, org, image.ID(), charts.ID())
		require.ErrorIs(t, err, delivery.ErrInvalid)
		assert.Nil(t, w.artifacts[image.ID()].RegistryID)
	})
	t.Run("a chart in one cannot be renamed away from it", func(t *testing.T) {
		_, err := w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{ArtifactName: new("ghcr.io/acme/api")})
		require.ErrorIs(t, err, delivery.ErrInvalid)
		assert.Equal(t, "charts.example.com/acme/api", w.artifacts[chart.ID()].ArtifactName)
	})

	// A name and a Registry that only suit each other change in one update,
	// which checks the name against the Registry the artifact ends up in.
	t.Run("a chart moves to another chart repository with its new name", func(t *testing.T) {
		mirror := must(delivery.NewRegistry(delivery.NewRegistryProps{
			OrganizationID: org, WorkspaceID: wsActive, DisplayName: "Mirror", Kind: delivery.RegistryHelmHTTP, URL: "https://mirror.example.com",
		}, nil))
		mirror.PullEvents()
		w.registries[mirror.ID()] = mirror.Snapshot()

		_, err := w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{RegistryID: new(mirror.ID())})
		require.ErrorIs(t, err, delivery.ErrInvalid, "the old name does not suit the new repository")

		got, err := w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{
			ArtifactName: new("mirror.example.com/api"), RegistryID: new(mirror.ID()),
		})
		require.NoError(t, err)
		assert.Equal(t, "mirror.example.com/api", got.ArtifactName())
		assert.Equal(t, mirror.ID(), *got.RegistryID())
	})
	t.Run("a chart moves out to an OCI registry with its new name", func(t *testing.T) {
		ghcr := w.registry(t, wsActive, "ghcr", false)
		got, err := w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{
			ArtifactName: new("ghcr.io/acme/charts/api"), RegistryID: new(ghcr.ID()),
		})
		require.NoError(t, err)
		assert.Equal(t, ghcr.ID(), *got.RegistryID())
	})
	t.Run("a registry in another workspace is refused", func(t *testing.T) {
		foreign := w.registry(t, wsOther, "foreign", false)
		_, err := w.svc.UpdateArtifact(ctx, ada, org, chart.ID(), delivery.UpdateArtifactProps{RegistryID: new(foreign.ID())})
		require.ErrorIs(t, err, delivery.ErrWorkspaceMismatch)
	})
}
