package server

import (
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	orchestrationpg "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/sessions"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	vcpg "github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	workspacepg "github.com/ivaldibuild/ivaldi-control-plane/internal/workspace/postgres"
)

func (a *app) wireSessions(items workitem.WorkItemRepository, interval time.Duration) error {
	svc, err := sessions.NewService(sessions.Dependencies{
		Connections: vcpg.NewConnectionRepository(a.db), GitTokens: a.gitTokens,
		PullRequests: a.pullRequests, WorkItems: a.services.workItems, Changes: a.services.changes, Merges: a.merges,
		Store: orchestrationpg.NewSessionStore(a.db), Items: items,
		Projects: workspace.NewLookups(workspacepg.NewRepository(a.db)), Sources: vcpg.NewSourceRepository(a.db),
		Settings: a.settingResolver, Configs: orchestrationpg.NewAgentConfigRepository(a.db),
		Access: iampg.NewAccessRepository(a.db), Identities: a.sessionIdentities,
		Pools: runnerpg.NewWorkerPoolRepository(a.db), Workers: iampg.NewWorkloadRepository(a.db),
		Agents: iampg.NewAgentRepository(a.db), Fleet: a.fleet,
		Principals: iampg.NewPrincipalReader(a.db), Inbox: a.messages, HeartbeatInterval: interval,
		Authorizer: a.authz, Writer: change.Writer{Tx: a.tx, Outbox: a.outbox, Audit: a.audit},
	})
	if err != nil {
		return err
	}
	a.services.runnerInbox.SetLeaseRenewer(svc.RenewLeases)
	a.services.sessions = svc
	return nil
}
