package server

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/comments"
	orchestrationpg "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/sessions"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	vcpg "github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	workspacepg "github.com/ivaldibuild/ivaldi-control-plane/internal/workspace/postgres"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

func (a *app) wireSessions(cfg *config.Config, items workitem.WorkItemRepository) error {
	store := orchestrationpg.NewSessionStore(a.db)
	said := orchestrationpg.NewCommentRepository(a.db)
	sourceRepo, connectionRepo := vcpg.NewSourceRepository(a.db), vcpg.NewConnectionRepository(a.db)
	deps := sessions.Dependencies{
		Connections: connectionRepo, GitTokens: a.gitTokens,
		PullRequests: a.pullRequests, WorkItems: a.services.workItems, Changes: a.services.changes, Merges: a.merges,
		Store: store, Items: items,
		Projects: workspace.NewLookups(workspacepg.NewRepository(a.db)), Sources: sourceRepo,
		Settings: a.settingResolver, Configs: orchestrationpg.NewAgentConfigRepository(a.db),
		Access: iampg.NewAccessRepository(a.db), Identities: a.sessionIdentities,
		Pools: runnerpg.NewWorkerPoolRepository(a.db), Workers: iampg.NewWorkloadRepository(a.db),
		Agents: iampg.NewAgentRepository(a.db), Fleet: a.fleet,
		Principals: iampg.NewPrincipalReader(a.db), Inbox: a.messages, HeartbeatInterval: cfg.Runners.HeartbeatInterval,
		Authorizer: a.authz, Writer: change.Writer{Tx: a.tx, Outbox: a.outbox, Audit: a.audit},
	}
	if a.pullRequestComments != nil {
		replies, err := comments.NewReplies(said, sourceRepo, connectionRepo, a.pullRequestComments, cfg.IssuerURL(), cfg.VersionControl.GitHub.MentionName())
		if err != nil {
			return err
		}
		a.replies, deps.Watcher = replies, replies
	}
	svc, err := sessions.NewService(deps)
	if err != nil {
		return err
	}
	a.services.runnerInbox.SetLeaseRenewer(svc.RenewLeases)
	a.services.sessions = svc
	if a.replies == nil {
		return nil
	}
	a.comments, err = comments.NewService(comments.Dependencies{
		Tx: a.tx, Comments: said, Store: store, Items: items,
		People: nobody{}, Sessions: svc, Replies: a.replies,
	})
	return err
}

// nobody stands in for the linked accounts until #252.
type nobody struct{}

func (nobody) UserByAccount(context.Context, string, vcs.ProviderKind, string, string) (string, error) {
	return "", iam.ErrNotFound
}
