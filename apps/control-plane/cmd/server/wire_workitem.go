package server

import (
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem/items"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	workspacepg "github.com/ivaldibuild/ivaldi-control-plane/internal/workspace/postgres"
)

func (a *app) wireWorkItems(repo workitem.WorkItemRepository) error {
	svc, err := items.NewService(
		items.WithWorkItemRepo(repo),
		items.WithProjects(workspace.NewLookups(workspacepg.NewRepository(a.db))),
		items.WithTeams(a.teams),
		items.WithPrincipals(iampg.NewPrincipalRepository(a.db)),
		items.WithAccessRepo(iampg.NewAccessRepository(a.db)),
		items.WithAuthorizer(a.authz),
		items.WithTransactor(a.tx),
		items.WithOutboxRecorder(a.outbox),
		items.WithAuditRecorder(a.audit),
	)
	if err != nil {
		return err
	}
	a.services.workItems = svc
	return nil
}
