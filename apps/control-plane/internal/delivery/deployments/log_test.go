package deployments

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/release"
)

// fakeLog stores log lines as the repository does: once per attempt and
// sequence, positioned in the order stored.
type fakeLog struct {
	lines []delivery.DeploymentLogLine
}

func (f *fakeLog) AppendDeploymentLog(_ context.Context, _, deploymentID, attempt string, lines []delivery.DeploymentLogEntry) error {
	for _, l := range lines {
		stored := false
		for _, old := range f.lines {
			if old.DeploymentID == deploymentID && old.Attempt == attempt && old.Sequence == l.Sequence {
				stored = true
			}
		}
		if !stored {
			f.lines = append(f.lines, delivery.DeploymentLogLine{
				Position: int64(len(f.lines) + 1), DeploymentID: deploymentID, Attempt: attempt, Sequence: l.Sequence,
				Level: l.Level, Message: l.Message, Attributes: l.Attributes, LoggedAt: l.LoggedAt,
			})
		}
	}
	return nil
}

func (f *fakeLog) ListDeploymentLog(_ context.Context, q delivery.DeploymentLogQuery) ([]delivery.DeploymentLogLine, error) {
	var out []delivery.DeploymentLogLine
	for _, l := range f.lines {
		if l.DeploymentID == q.DeploymentID && l.Position > q.After && len(out) < q.Limit {
			out = append(out, l)
		}
	}
	return out, nil
}

func newLogWorld(t *testing.T) (*world, delivery.DeploymentLogService, *fakeLog, *delivery.Deployment) {
	t.Helper()
	w := newWorld(t)
	d := mustDeployment(org, w.rel.ID(), w.app.ID(), envID, targetID, release.DeploymentApplying)
	w.deployments[d.ID()] = d
	logs := &fakeLog{}
	svc, err := NewLogService(append(w.opts, WithDeploymentLogs(logs))...)
	require.NoError(t, err)
	return w, svc, logs, d
}

func logBatch(deploymentID string, sequences ...int) delivery.AppendDeploymentLogInput {
	in := delivery.AppendDeploymentLogInput{OrganizationID: org, DeploymentID: deploymentID, Attempt: "attempt-1"}
	for _, s := range sequences {
		in.Lines = append(in.Lines, delivery.DeploymentLogEntry{
			Sequence: s, Level: delivery.DeploymentLogInfo, Message: "pulling chart", LoggedAt: t0,
			Attributes: json.RawMessage(`{"step":"fetching"}`),
		})
	}
	return in
}

var runtimeAgent = identity.Actor{PrincipalID: agentID, Kind: identity.ActorServiceAccount}

func TestAppendDeploymentLog(t *testing.T) {
	w, svc, logs, d := newLogWorld(t)
	require.NoError(t, svc.AppendDeploymentLog(ctx, runtimeAgent, logBatch(d.ID(), 0, 1)))
	require.NoError(t, svc.AppendDeploymentLog(ctx, runtimeAgent, logBatch(d.ID(), 1, 2)),
		"a batch sent again stores only its new lines")
	assert.Len(t, logs.lines, 3)

	page, err := svc.DeploymentLog(ctx, ada, delivery.DeploymentLogQuery{OrganizationID: org, DeploymentID: d.ID(), Limit: 2})
	require.NoError(t, err)
	require.Len(t, page.Lines, 2)
	assert.Equal(t, int64(2), page.Next)
	asked := w.authz.asked[len(w.authz.asked)-1]
	assert.Equal(t, delivery.PermissionDeploymentRead, asked.Permission)
	assert.Equal(t, delivery.ActionDeploymentLogRead, asked.Action)
	assert.Equal(t, w.app.ProjectID(), asked.ResourceID)

	page, err = svc.DeploymentLog(ctx, ada, delivery.DeploymentLogQuery{OrganizationID: org, DeploymentID: d.ID(), After: page.Next})
	require.NoError(t, err)
	require.Len(t, page.Lines, 1)
	assert.Equal(t, 2, page.Lines[0].Sequence)

	page, err = svc.DeploymentLog(ctx, ada, delivery.DeploymentLogQuery{OrganizationID: org, DeploymentID: d.ID(), After: page.Next})
	require.NoError(t, err)
	assert.Empty(t, page.Lines)
	assert.Equal(t, int64(3), page.Next, "with nothing new, a reader keeps its place")
}

func TestAppendDeploymentLogRefusals(t *testing.T) {
	_, svc, logs, d := newLogWorld(t)

	err := svc.AppendDeploymentLog(ctx, ada, logBatch(d.ID(), 0))
	assert.ErrorIs(t, err, delivery.ErrNotDeploymentRuntimeAgent, "only the Cluster's runtime agent may append")

	bad := logBatch(d.ID(), 0)
	bad.Lines[0].Level = "trace"
	assert.ErrorIs(t, svc.AppendDeploymentLog(ctx, runtimeAgent, bad), delivery.ErrInvalid)

	bad = logBatch(d.ID(), 0)
	bad.Lines[0].Attributes = json.RawMessage(`["not", "an", "object"]`)
	assert.ErrorIs(t, svc.AppendDeploymentLog(ctx, runtimeAgent, bad), delivery.ErrInvalid)

	bad = logBatch(d.ID(), 0)
	bad.Attempt = ""
	assert.ErrorIs(t, svc.AppendDeploymentLog(ctx, runtimeAgent, bad), delivery.ErrInvalid)
	assert.Empty(t, logs.lines)
}

func TestDeploymentLogRefusesWithoutRead(t *testing.T) {
	w, svc, _, d := newLogWorld(t)
	w.authz.outcome = authorization.OutcomeDeny
	_, err := svc.DeploymentLog(ctx, ada, delivery.DeploymentLogQuery{OrganizationID: org, DeploymentID: d.ID()})
	assert.ErrorIs(t, err, authorization.ErrDenied)
}
