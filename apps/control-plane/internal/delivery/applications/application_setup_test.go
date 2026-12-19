package applications

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/release"
)

func TestCreateApplicationWithSetup(t *testing.T) {
	ctx := context.Background()

	t.Run("creates stable and prerelease channels and artifacts together", func(t *testing.T) {
		w := newWorld(t)
		l := w.lifecycle(t, wsActive, "mainline", false)
		registry := w.registry(t, wsActive, "ghcr", false)

		app, ch, err := w.svc.CreateApplication(ctx, ada, delivery.CreateApplicationInput{
			OrganizationID: org, ProjectID: prjActive, DisplayName: "Checkout API", DefaultLifecycleID: l.ID(),
			Setup: delivery.ApplicationSetup{
				ChannelStrategy: delivery.ChannelSetupStableAndPrerelease,
				PrereleaseTag:   "rc",
				Artifacts: []delivery.SetupArtifact{
					{Name: "api", ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/api", RegistryID: registry.ID(), Required: true},
					{Name: "worker", ArtifactKind: delivery.ArtifactBinary, ArtifactName: "ghcr.io/acme/worker"},
				},
			},
		})
		require.NoError(t, err)

		channels, err := w.svc.ListChannels(ctx, ada, org, app.ID(), false)
		require.NoError(t, err)
		require.Len(t, channels, 2)
		assert.Equal(t, ch.ID(), channels[0].ID(), "default channel is returned and listed first")

		stable, rc := channels[0], channels[1]
		assert.True(t, stable.IsDefault())
		assert.Equal(t, delivery.DefaultChannelSlug, stable.Slug())
		assert.Equal(t, "rc", rc.Slug())
		assert.Equal(t, "Rc", rc.DisplayName())
		assert.Equal(t, l.ID(), rc.LifecycleID())

		// A stable release meets only the default Channel; a pre-release meets only the prerelease Channel.
		for _, tc := range []struct {
			version string
			admits  *delivery.Channel
			refuses *delivery.Channel
		}{
			{"1.4.0", stable, rc},
			{"1.4.0-rc.1", rc, stable},
		} {
			c := release.Candidate{Version: tc.version}
			ok, _, err := tc.admits.Admits(c)
			require.NoError(t, err)
			assert.True(t, ok, "%s should be admitted by %s", tc.version, tc.admits.Slug())
			ok, _, err = tc.refuses.Admits(c)
			require.NoError(t, err)
			assert.False(t, ok, "%s should not be admitted by %s", tc.version, tc.refuses.Slug())
		}

		artifacts, err := w.svc.ListArtifacts(ctx, ada, org, app.ID(), false)
		require.NoError(t, err)
		require.Len(t, artifacts, 2)
		byName := map[string]*delivery.Artifact{}
		for _, a := range artifacts {
			byName[a.Name()] = a
		}
		assert.Equal(t, delivery.ArtifactContainerImage, byName["api"].ArtifactKind())
		assert.Equal(t, "ghcr.io/acme/api", byName["api"].ArtifactName())
		assert.Equal(t, registry.ID(), *byName["api"].RegistryID())
		assert.True(t, byName["api"].Required())
		assert.Equal(t, delivery.ArtifactDeclared, byName["api"].Source())
		assert.Equal(t, delivery.ArtifactBinary, byName["worker"].ArtifactKind())
		assert.Nil(t, byName["worker"].RegistryID())

		// One transaction records each created aggregate and its audit record.
		assert.Len(t, w.events, 5)
		assert.Len(t, w.audit, 5)
		assert.Equal(t, app.Snapshot(), w.applications[app.ID()])
		assert.Len(t, w.channels, 2)
		assert.Len(t, w.artifacts, 2)
	})

	t.Run("default strategy creates only the default channel", func(t *testing.T) {
		w := newWorld(t)
		l := w.lifecycle(t, wsActive, "mainline", false)

		app, ch, err := w.svc.CreateApplication(ctx, ada, delivery.CreateApplicationInput{
			OrganizationID: org, ProjectID: prjActive, DisplayName: "Checkout API", DefaultLifecycleID: l.ID(),
			Setup: delivery.ApplicationSetup{ChannelStrategy: delivery.ChannelSetupDefault},
		})
		require.NoError(t, err)
		channels, err := w.svc.ListChannels(ctx, ada, org, app.ID(), false)
		require.NoError(t, err)
		require.Len(t, channels, 1)
		assert.Equal(t, ch.ID(), channels[0].ID())
		assert.Empty(t, channels[0].Rules())
	})

	t.Run("rolls back the whole setup when an artifact is invalid", func(t *testing.T) {
		w := newWorld(t)
		l := w.lifecycle(t, wsActive, "mainline", false)
		before := w.state.clone()

		_, _, err := w.svc.CreateApplication(ctx, ada, delivery.CreateApplicationInput{
			OrganizationID: org, ProjectID: prjActive, DisplayName: "Checkout API", DefaultLifecycleID: l.ID(),
			Setup: delivery.ApplicationSetup{
				ChannelStrategy: delivery.ChannelSetupStableAndPrerelease,
				Artifacts: []delivery.SetupArtifact{{
					Name: "api", ArtifactKind: delivery.ArtifactContainerImage, ArtifactName: "ghcr.io/acme/api",
					RegistryID: "reg_01JZ0000000000000000000099",
				}},
			},
		})
		require.ErrorIs(t, err, delivery.ErrNotFound)
		assert.Equal(t, before, w.state, "no application, channel, or artifact is left behind")
	})
}
