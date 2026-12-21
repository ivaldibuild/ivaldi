package postgres

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/release"
)

func TestDeploymentLogRepository(t *testing.T) {
	f := newFixture(t)
	at(t, 0)
	builds, releases, deployments := NewBuildRepository(f.db), NewReleaseRepository(f.db), NewDeploymentRepository(f.db)
	logs := NewDeploymentLogRepository(f.db)

	env := f.createEnv(t, orgA, wsA, "prod")
	lc := f.createLifecycle(t, orgA, wsA, "standard", phase("Prod", env.ID()))
	app := f.createApp(t, orgA, wsA, projA, "api")
	api := f.createArtifact(t, orgA, app.ID(), "api")
	main := f.createChannel(t, orgA, app.ID(), lc.ID(), "main", true)
	target := f.createTarget(t, orgA, env.ID(), "prod")
	build := newBuild(orgA, "ghcr.io/acme/api", digest("a"), delivery.BuildDetails{}, delivery.BuildCIReported)
	_, err := builds.CreateBuild(f.ctx, build)
	require.NoError(t, err)
	rel := must(delivery.NewRelease(delivery.NewReleaseProps{
		OrganizationID: orgA, ApplicationID: app.ID(), ChannelID: main.ID(), Version: "1.0.0",
		Builds: []delivery.NewReleaseBuildProps{{ArtifactID: api.ID(), BuildID: build.ID()}},
	}, nil))
	require.NoError(t, releases.CreateRelease(f.ctx, rel))
	require.NoError(t, f.apps.CreatePlacement(f.ctx, must(delivery.NewPlacement(delivery.NewPlacementProps{
		OrganizationID: orgA, ApplicationID: app.ID(), TargetID: target.ID(),
	}))))
	d := must(delivery.NewDeployment(delivery.NewDeploymentProps{
		OrganizationID: orgA, ApplicationID: app.ID(), ReleaseID: rel.ID(),
		EnvironmentID: env.ID(), TargetID: target.ID(), Status: release.DeploymentApplying,
	}, nil))
	require.NoError(t, deployments.CreateDeployment(f.ctx, d))

	when := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	line := func(seq int, message string) delivery.DeploymentLogEntry {
		return delivery.DeploymentLogEntry{Sequence: seq, Level: delivery.DeploymentLogInfo, Message: message,
			Attributes: json.RawMessage(`{"step":"applying"}`), LoggedAt: when.Add(time.Duration(seq) * time.Second)}
	}
	require.NoError(t, logs.AppendDeploymentLog(f.ctx, orgA, d.ID(), "a1", []delivery.DeploymentLogEntry{line(0, "pulling"), line(1, "applying")}))
	require.NoError(t, logs.AppendDeploymentLog(f.ctx, orgA, d.ID(), "a1", []delivery.DeploymentLogEntry{line(1, "applying again"), line(2, "applied")}),
		"a line sent again is stored once")
	noAttrs := line(0, "resumed")
	noAttrs.Attributes = nil
	require.NoError(t, logs.AppendDeploymentLog(f.ctx, orgA, d.ID(), "a2", []delivery.DeploymentLogEntry{noAttrs}))

	all, err := logs.ListDeploymentLog(f.ctx, delivery.DeploymentLogQuery{OrganizationID: orgA, DeploymentID: d.ID(), Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 4)
	var messages []string
	for _, l := range all {
		messages = append(messages, l.Message)
	}
	assert.Equal(t, []string{"pulling", "applying", "applied", "resumed"}, messages)
	assert.JSONEq(t, `{"step":"applying"}`, string(all[0].Attributes))
	assert.Empty(t, all[3].Attributes)
	assert.Equal(t, when, all[0].LoggedAt)

	rest, err := logs.ListDeploymentLog(f.ctx, delivery.DeploymentLogQuery{OrganizationID: orgA, DeploymentID: d.ID(), After: all[1].Position, Limit: 1})
	require.NoError(t, err)
	require.Len(t, rest, 1)
	assert.Equal(t, "applied", rest[0].Message)

	other, err := logs.ListDeploymentLog(f.ctx, delivery.DeploymentLogQuery{OrganizationID: orgB, DeploymentID: d.ID(), Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, other, "another Organization reads nothing")
}
