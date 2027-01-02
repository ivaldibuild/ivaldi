package sessions

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
)

// DefaultAgentProblem says why work can't start with a Project's default
// Agent. It is empty when it can.
type DefaultAgentProblem string

const (
	DefaultAgentNotSet   DefaultAgentProblem = "not_set"
	DefaultAgentInactive DefaultAgentProblem = "inactive"
	DefaultAgentNoAccess DefaultAgentProblem = "no_access"
	DefaultAgentNoModel  DefaultAgentProblem = "no_model"
)

// DefaultAgent is the Agent that works in a Project when nobody picked one.
type DefaultAgent struct {
	AgentID     string              `json:"agent_id" doc:"The Agent's principal ID; empty when none is set"`
	DisplayName string              `json:"display_name"`
	Level       workspace.Level     `json:"level" enum:",workspace,project" doc:"Where the setting comes from; empty when none is set"`
	Locked      bool                `json:"locked" doc:"Whether a policy lock fixes the setting, so the Project can't choose its own"`
	Problem     DefaultAgentProblem `json:"problem" enum:",not_set,inactive,no_access,no_model" doc:"Why work can't start with it; empty when it can"`
}

// DefaultAgent returns a Project's default Agent, for work that starts
// without anyone picking one. Problem says why it can't be used, and callers
// must check it: Ivaldi never falls back to another Agent. It does not
// authorize; starting the Session does.
func (s *Service) DefaultAgent(ctx context.Context, org, projectID string) (*DefaultAgent, error) {
	project, err := s.d.Projects.LookupProject(ctx, org, projectID)
	if err != nil {
		return nil, err
	}
	return s.defaultAgent(ctx, workspace.ProjectScope(org, project.WorkspaceID(), projectID))
}

func (s *Service) defaultAgent(ctx context.Context, scope workspace.Scope) (*DefaultAgent, error) {
	value, err := s.d.Settings.ResolveSetting(ctx, scope, o.SettingDefaultAgent)
	if err != nil {
		return nil, err
	}
	out := &DefaultAgent{AgentID: settingID(value), Level: value.Level, Locked: value.Locked}
	if out.AgentID == "" {
		out.Problem = DefaultAgentNotSet
		return out, nil
	}
	agent, err := s.d.Agents.Get(ctx, scope.OrganizationID, out.AgentID)
	if err != nil {
		return nil, err
	}
	out.DisplayName = agent.DisplayName()
	if agent.Status() != iam.PrincipalActive {
		out.Problem = DefaultAgentInactive
		return out, nil
	}
	hasAccess, err := s.agentHasAccess(ctx, scope.OrganizationID, out.AgentID, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	if !hasAccess {
		out.Problem = DefaultAgentNoAccess
		return out, nil
	}
	config, err := s.agentConfig(ctx, scope.OrganizationID, out.AgentID)
	if err != nil {
		return nil, err
	}
	if run := config.Snapshot().RunConfig; run.Model == "" || run.ModelCredential == "" {
		out.Problem = DefaultAgentNoModel
	}
	return out, nil
}
