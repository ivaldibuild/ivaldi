package sessions

import (
	"context"
	"errors"
	"slices"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// Setup is what a new Session in a Project would get, so that someone about
// to start one sees it, and what is missing, first.
type Setup struct {
	SandboxProfile *o.SandboxProfile `json:"sandbox_profile" doc:"The Project's default Sandbox Profile; null when none is set"`
	WorkerPoolID   *string           `json:"worker_pool_id" doc:"The Worker Pool the Project uses; null when none is set"`
	// WorkerPools holds the Project's pool and, for a caller who may choose
	// another, the Organization's other active ones.
	WorkerPools []runner.PoolSummary `json:"worker_pools" doc:"The pools the caller may start a Session on"`
	Agents      []SetupAgent         `json:"agents"`
	// DefaultAgent is the Agent to work here when nobody picks one.
	DefaultAgent DefaultAgent `json:"default_agent"`
}

type SetupAgent struct {
	o.RunConfig
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	HasAccess   bool   `json:"has_access" doc:"Whether the Agent holds a role that lets it read the Project's Work Items"`
}

func (s *Service) Setup(ctx context.Context, who identity.Caller, projectID string) (*Setup, error) {
	if _, err := s.allow(ctx, who, projectID, o.PermissionSessionRead, "session.setup"); err != nil {
		return nil, err
	}
	project, err := s.d.Projects.LookupProject(ctx, who.OrganizationID, projectID)
	if err != nil {
		return nil, err
	}
	scope := workspace.ProjectScope(who.OrganizationID, project.WorkspaceID(), projectID)
	profile, err := s.defaultProfile(ctx, scope)
	if err != nil {
		return nil, err
	}
	setup := &Setup{SandboxProfile: profile}
	if err := s.setupPools(ctx, who, scope, setup); err != nil {
		return nil, err
	}
	setup.Agents, err = s.setupAgents(ctx, scope)
	if err != nil {
		return nil, err
	}
	chosen, err := s.defaultAgent(ctx, scope)
	if err != nil {
		return nil, err
	}
	setup.DefaultAgent = *chosen
	return setup, nil
}

// defaultProfile returns nil when none is set or the one set was archived.
func (s *Service) defaultProfile(ctx context.Context, scope workspace.Scope) (*o.SandboxProfile, error) {
	value, err := s.d.Settings.ResolveSetting(ctx, scope, o.SettingDefaultSandboxProfile)
	if err != nil {
		return nil, err
	}
	id := settingID(value)
	if id == "" {
		return nil, nil
	}
	profile, err := s.d.Store.Profile(ctx, scope.OrganizationID, id, false)
	if errors.Is(err, o.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if profile.ArchivedAt != nil {
		return nil, nil
	}
	return profile, nil
}

func (s *Service) setupPools(ctx context.Context, who identity.Caller, scope workspace.Scope, setup *Setup) error {
	configured, err := s.d.Settings.ResolveSetting(ctx, scope, o.SettingWorkerPool)
	if err != nil {
		return err
	}
	var pools []*runner.WorkerPool
	projectPool := settingID(configured)
	if projectPool != "" {
		pool, err := s.d.Pools.GetWorkerPool(ctx, who.OrganizationID, projectPool)
		if err != nil && !errors.Is(err, runner.ErrNotFound) {
			return err
		}
		if pool != nil && !pool.Archived() {
			setup.WorkerPoolID = &projectPool
			pools = append(pools, pool)
		}
	}
	mayChoose, err := s.mayChoosePool(ctx, who)
	if err != nil {
		return err
	}
	if mayChoose && !configured.Locked {
		page, err := s.d.Pools.ListWorkerPools(ctx, runner.ListWorkerPoolsQuery{
			OrganizationID: who.OrganizationID,
			Page:           pagination.Query{Limit: 100},
		})
		if err != nil {
			return err
		}
		for _, pool := range page.Items {
			if pool.ID() != projectPool {
				pools = append(pools, pool)
			}
		}
	}
	for _, pool := range pools {
		workers, err := s.d.Fleet.PoolWorkers(ctx, who.OrganizationID, pool.ID())
		if err != nil {
			return err
		}
		setup.WorkerPools = append(setup.WorkerPools, summaryFor(who, pool, workers))
	}
	return nil
}

func (s *Service) mayChoosePool(ctx context.Context, who identity.Caller) (bool, error) {
	_, err := s.allow(ctx, who, who.OrganizationID, runner.PermissionWorkerPoolManage, "session.choose_worker_pool")
	var approval *authorization.ApprovalRequiredError
	if errors.Is(err, authorization.ErrDenied) || errors.As(err, &approval) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) setupAgents(ctx context.Context, scope workspace.Scope) ([]SetupAgent, error) {
	out := []SetupAgent{}
	query := iam.ListAgentsQuery{OrganizationID: scope.OrganizationID, Page: pagination.Query{Limit: 100}}
	for {
		page, err := s.d.Agents.List(ctx, query)
		if err != nil {
			return nil, err
		}
		for _, agent := range page.Items {
			config, err := s.agentConfig(ctx, scope.OrganizationID, agent.ID())
			if err != nil {
				return nil, err
			}
			hasAccess, err := s.agentHasAccess(ctx, scope.OrganizationID, agent.ID(), scope.ProjectID)
			if err != nil {
				return nil, err
			}
			out = append(out, SetupAgent{
				RunConfig:   config.Snapshot().RunConfig,
				ID:          agent.ID(),
				DisplayName: agent.DisplayName(),
				HasAccess:   hasAccess,
			})
		}
		if !page.HasNext {
			return out, nil
		}
		query.Page.NextCursor = page.NextCursor
	}
}

// agentHasAccess reports whether the Agent may work on the Project's Work Items.
func (s *Service) agentHasAccess(ctx context.Context, org, agentID, projectID string) (bool, error) {
	access, err := s.d.Access.Access(ctx, iam.AccessQuery{OrganizationID: org, PrincipalID: agentID, ResourceID: projectID, At: clock.Now()})
	if err != nil {
		return false, err
	}
	return access.OrganizationActive && access.ResourceFound && access.PrincipalStatus == iam.PrincipalActive &&
		access.RolesAllow(workitem.PermissionWorkItemRead), nil
}

// agentConfig returns the Agent's saved configuration. Team-created Agents
// may have none, and then get the domain defaults.
func (s *Service) agentConfig(ctx context.Context, org, agentID string) (*o.AgentConfig, error) {
	config, err := s.d.Configs.Get(ctx, org, agentID)
	if errors.Is(err, o.ErrNotFound) {
		return o.NewAgentConfig(o.NewAgentConfigProps{OrganizationID: org, AgentID: agentID})
	}
	return config, err
}

// SessionPool describes the pool that runs a Session, to anyone who may read
// the Session. Once a worker holds it, outbound is that worker's.
func (s *Service) SessionPool(ctx context.Context, who identity.Caller, id string) (*runner.PoolSummary, error) {
	run, err := s.Get(ctx, who, id)
	if err != nil {
		return nil, err
	}
	pool, err := s.d.Pools.GetWorkerPool(ctx, who.OrganizationID, run.WorkerPoolID)
	if err != nil {
		return nil, err
	}
	workers, err := s.d.Fleet.PoolWorkers(ctx, who.OrganizationID, run.WorkerPoolID)
	if err != nil {
		return nil, err
	}
	summary := summaryFor(who, pool, workers)
	for _, worker := range workers {
		if worker.ID == run.WorkerPrincipalID {
			summary.Outbound = worker.Outbound
		}
	}
	return &summary, nil
}

// Personal routes are only available to the person who will pay for the Session.
func summaryFor(who identity.Caller, pool *runner.WorkerPool, workers []runner.Worker) runner.PoolSummary {
	summary := runner.Summarize(pool, workers)
	summary.Routes = slices.DeleteFunc(summary.Routes, func(route runner.PoolRoute) bool {
		return route.OwnerPrincipalID != "" && route.OwnerPrincipalID != who.Actor.PrincipalID
	})
	return summary
}
