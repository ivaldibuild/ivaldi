package deployments

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/release"
)

const (
	stagingID       = "env_01ARZ3NDEKTSV4RRFFQ69G5FAW"
	qaID            = "env_01ARZ3NDEKTSV4RRFFQ69G5FAX"
	stagingTargetID = "tgt_01ARZ3NDEKTSV4RRFFQ69G5FAW"
)

// withStaging puts an optional QA phase, with nothing placed in it, and a
// Staging Environment the Application is placed in before Production.
func (w *world) withStaging() {
	for id, name := range map[string]string{stagingID: "Staging", qaID: "QA"} {
		w.envs[id] = must(delivery.NewEnvironment(delivery.NewEnvironmentProps{
			OrganizationID: org, WorkspaceID: "wsp_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: name, Tier: delivery.TierStaging, ExecutionEnabled: true,
		}, new(id)))
	}
	w.targets[stagingTargetID] = mustTarget(org, stagingID, clusterID, stagingTargetID)
	w.placements[placementKey(appID, stagingTargetID)] = mustPlacement(org, appID, stagingTargetID)
	id := w.channels[mustOneID(w.channels)].LifecycleID()
	w.lifecycles[id] = must(delivery.NewLifecycle(delivery.NewLifecycleProps{
		OrganizationID: org, WorkspaceID: "wsp_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: "Mainline",
		Phases: []delivery.NewLifecyclePhaseProps{
			{Name: "Testing", EnvironmentIDs: []string{stagingID}},
			{Name: "QA", EnvironmentIDs: []string{qaID}, Optional: true},
			{Name: "Production", EnvironmentIDs: []string{envID}},
		},
	}, &id))
}

// ran records a Deployment to a Target that moved through statuses, and
// makes it current there if it was ever healthy.
func (w *world) ran(t *testing.T, rel *delivery.Release, environmentID, targetID string, reason delivery.DeploymentReason, statuses ...release.DeploymentStatus) {
	t.Helper()
	clock.Fix(t, clock.Now().Add(time.Minute))
	now := clock.Now()
	placement := w.placements[placementKey(appID, targetID)]
	d := must(delivery.NewDeployment(delivery.NewDeploymentProps{
		OrganizationID: org, ApplicationID: appID, ReleaseID: rel.ID(), EnvironmentID: environmentID, TargetID: targetID,
		Source: delivery.DeploymentExecuted, Reason: reason, Status: release.DeploymentApplying,
		PreviousDeploymentID: placement.CurrentDeploymentID(), RequestedAt: &now,
	}, nil))
	for _, status := range statuses {
		require.NoError(t, d.MoveTo(status))
	}
	w.deployments[d.ID()] = d
	if d.SucceededAt() != nil {
		w.placements[placementKey(appID, targetID)] = must(delivery.NewPlacement(delivery.NewPlacementProps{
			OrganizationID: org, ApplicationID: appID, TargetID: targetID, ApplyConfig: placement.ApplyConfig(),
			CurrentDeploymentID: new(d.ID()), CurrentReleaseID: new(rel.ID()),
		}))
	}
}

func TestReleaseProgress(t *testing.T) {
	const progressing, healthy, degraded = release.DeploymentProgressing, release.DeploymentHealthy, release.DeploymentDegraded
	progress := func(t *testing.T, w *world, rel *delivery.Release) *delivery.ReleaseProgress {
		t.Helper()
		p, err := w.svc.ReleaseProgress(ctx, ada, org, rel.ID())
		require.NoError(t, err)
		require.Len(t, p.Phases, 3)
		return p
	}
	setup := func(t *testing.T) *world {
		w := newWorld(t)
		w.withStaging()
		return w
	}

	t.Run("a new Release starts at the first phase", func(t *testing.T) {
		w := setup(t)
		p := progress(t, w, w.rel)
		assert.Equal(t, []string{stagingID}, p.NextEnvironmentIDs)
		assert.Equal(t, []string{stagingTargetID}, p.Phases[0].Environments[0].PromotableTargetIDs)
		assert.Equal(t, delivery.PhaseWaiting, p.Phases[2].Status)
		assert.Contains(t, p.Phases[2].Reason, "Staging")
		assert.Empty(t, p.Phases[2].Environments[0].PromotableTargetIDs)
	})

	t.Run("one on its way waits", func(t *testing.T) {
		w := setup(t)
		w.ran(t, w.rel, stagingID, stagingTargetID, delivery.DeploymentRollout, progressing)
		p := progress(t, w, w.rel)
		assert.Empty(t, p.NextEnvironmentIDs)
		assert.Equal(t, "the release is still being deployed to Staging", p.Reason)
	})

	t.Run("a healthy one goes on, past an optional phase with no Targets", func(t *testing.T) {
		w := setup(t)
		w.ran(t, w.rel, stagingID, stagingTargetID, delivery.DeploymentRollout, progressing, healthy)
		p := progress(t, w, w.rel)
		assert.Equal(t, delivery.PhaseComplete, p.Phases[0].Status)
		assert.Equal(t, []string{envID}, p.NextEnvironmentIDs)
		assert.Equal(t, []string{targetID}, p.Phases[2].Environments[0].PromotableTargetIDs)
		assert.Nil(t, p.Phases[0].Environments[0].Targets[0].Problem)

		w.ran(t, w.rel, envID, targetID, delivery.DeploymentRollout, progressing, healthy)
		p = progress(t, w, w.rel)
		assert.Empty(t, p.NextEnvironmentIDs)
		assert.Equal(t, "the release has been through every phase of its lifecycle", p.Reason)
	})

	t.Run("one that broke later can still go on, and says so", func(t *testing.T) {
		w := setup(t)
		w.ran(t, w.rel, stagingID, stagingTargetID, delivery.DeploymentRollout, progressing, healthy, degraded)
		p := progress(t, w, w.rel)
		assert.Equal(t, []string{envID}, p.NextEnvironmentIDs)
		assert.Equal(t, new(delivery.ReleaseDegraded), p.Phases[0].Environments[0].Targets[0].Problem)
	})

	t.Run("one that was rolled back can still go on, and says so", func(t *testing.T) {
		w := setup(t)
		next := w.newRelease("1.1.0")
		w.ran(t, w.rel, stagingID, stagingTargetID, delivery.DeploymentRollout, progressing, healthy)
		w.ran(t, next, stagingID, stagingTargetID, delivery.DeploymentRollout, progressing, healthy)
		assert.Nil(t, progress(t, w, w.rel).Phases[0].Environments[0].Targets[0].Problem, "being replaced is not a problem")

		w.ran(t, w.rel, stagingID, stagingTargetID, delivery.DeploymentRollback, progressing, healthy)
		p := progress(t, w, next)
		assert.Equal(t, []string{envID}, p.NextEnvironmentIDs)
		assert.Equal(t, new(delivery.ReleaseRolledBack), p.Phases[0].Environments[0].Targets[0].Problem)
	})

	t.Run("a withdrawn one goes nowhere", func(t *testing.T) {
		w := setup(t)
		require.NoError(t, w.rel.Withdraw())
		p := progress(t, w, w.rel)
		assert.Empty(t, p.NextEnvironmentIDs)
		assert.Contains(t, p.Reason, "withdrawn")
	})
}
