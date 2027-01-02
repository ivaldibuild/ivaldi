package server

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	deliverypg "github.com/ivaldibuild/ivaldi-control-plane/internal/delivery/postgres"
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	orchestrationpg "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy/approvalrules"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy/approvals"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy/locks"
	policypg "github.com/ivaldibuild/ivaldi-control-plane/internal/policy/postgres"
	runnerpg "github.com/ivaldibuild/ivaldi-control-plane/internal/runner/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	workspacepg "github.com/ivaldibuild/ivaldi-control-plane/internal/workspace/postgres"
)

// wireSettings builds what every capability shares about settings: the
// registry each capability defines its settings in, the policy
// capability's locks on them, and the resolver capabilities read them
// through. It also serves the lock API. It runs before the capabilities
// that define or read settings.
func (a *app) wireSettings() error {
	a.settingDefs = workspace.NewDefinitions()
	if err := delivery.RegisterSettings(a.settingDefs, deliverypg.NewLifecycleRepository(a.db)); err != nil {
		return err
	}

	if err := orchestration.RegisterSettings(a.settingDefs, runnerpg.NewWorkerPoolRepository(a.db)); err != nil {
		return err
	}
	if err := orchestration.RegisterProfileSetting(a.settingDefs, orchestrationpg.NewSessionStore(a.db)); err != nil {
		return err
	}
	if err := orchestration.RegisterAgentSetting(a.settingDefs, iampg.NewAgentRepository(a.db)); err != nil {
		return err
	}
	lockRepo := policypg.NewSettingLockRepository(a.db)
	a.settingLocks = policy.NewLockSource(lockRepo)
	workspaceRepo := workspacepg.NewRepository(a.db)
	resolver, err := workspace.NewSettingResolver(workspaceRepo, a.settingDefs, a.settingLocks)
	if err != nil {
		return err
	}
	a.settingResolver = resolver

	lockSvc, err := locks.NewSettingLockService(
		locks.WithSettingLockRepo(lockRepo),
		locks.WithDefinitions(a.settingDefs),
		locks.WithWorkspaces(workspace.NewLookups(workspaceRepo)),
		locks.WithAuthorizer(a.authz),
		locks.WithTransactor(a.tx),
		locks.WithOutboxRecorder(a.outbox),
		locks.WithAuditRecorder(a.audit),
	)
	if err != nil {
		return err
	}
	a.services.settingLocks = lockSvc
	return nil
}

// wireApprovalRules serves the approval rules Organizations and Workspaces
// write. Delivery tells it about the Environments a rule names.
func (a *app) wireApprovalRules() error {
	environments, err := delivery.NewRuleEnvironments(deliverypg.NewEnvironmentRepository(a.db))
	if err != nil {
		return err
	}
	svc, err := approvalrules.NewApprovalRuleService(
		approvalrules.WithApprovalRuleRepo(policypg.NewApprovalRuleRepository(a.db)),
		approvalrules.WithEnvironments(environments),
		approvalrules.WithWorkspaces(workspace.NewLookups(workspacepg.NewRepository(a.db))),
		approvalrules.WithAuthorizer(a.authz),
		approvalrules.WithTransactor(a.tx),
		approvalrules.WithOutboxRecorder(a.outbox),
		approvalrules.WithAuditRecorder(a.audit),
	)
	if err != nil {
		return err
	}
	a.services.approvalRules = svc
	return nil
}

// wireApprovals serves approval requests. It runs after the capabilities
// whose subjects wait for approval have registered them.
func (a *app) wireApprovals() error {
	svc, err := approvals.NewService(
		approvals.WithApprovalRequestRepo(policypg.NewApprovalRequestRepository(a.db)),
		approvals.WithSubjects(a.approvalSubjects),
		approvals.WithHeldResources(iampg.NewHeldResourceReader(a.db)),
		approvals.WithAgentSessions(a.iam.sessions),
		approvals.WithAuthorizer(a.authz),
		approvals.WithTransactor(a.tx),
		approvals.WithOutboxRecorder(a.outbox),
		approvals.WithAuditRecorder(a.audit),
	)
	if err != nil {
		return err
	}
	a.services.approvals = svc
	return nil
}
