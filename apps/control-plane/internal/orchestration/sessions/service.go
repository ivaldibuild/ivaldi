// Package sessions authorizes the worker and human Session and Sandbox Profile API.
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/token"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

type Store interface {
	NextQueued(context.Context, string, string, runner.WorkerReport) (*o.Session, error)
	NextExpired(context.Context, time.Time) (*o.Session, error)
	RenewLeases(context.Context, runner.Recipient, *[]string, time.Time, time.Time) error
	PoolStatuses(context.Context, string, string, []string) ([]o.Session, error)
	o.SettingProfiles
	InsertProfile(context.Context, *o.SandboxProfile) error
	UpdateProfile(context.Context, *o.SandboxProfile) error
	Profiles(context.Context, string, string, bool, pagination.Query) (*pagination.Result[o.SandboxProfile], error)
	InsertSession(context.Context, *o.Session) error
	Session(context.Context, string, string, bool) (*o.Session, error)
	Sessions(context.Context, string, string, string, pagination.Query) (*pagination.Result[o.Session], error)
	UpdateStatus(context.Context, *o.Session) error
	AppendEvent(context.Context, *o.Session, string, json.RawMessage, time.Time) error
	Events(context.Context, string, string, int64, int) ([]o.SessionEvent, error)
	InsertPullRequest(context.Context, *o.PullRequest) error
	PullRequest(ctx context.Context, org, source string, number int, lock bool) (*o.PullRequest, error)
	WorkItemPullRequests(ctx context.Context, org, item string) ([]o.PullRequest, error)
	UpdatePullRequest(context.Context, *o.PullRequest) error
	PostponePullRequest(ctx context.Context, p *o.PullRequest, next time.Time) error
	TakeDuePullRequests(ctx context.Context, now, next time.Time, limit int) ([]o.PullRequest, error)
	LiveSessions(ctx context.Context, org, item string) ([]string, error)
}

type Identities interface {
	Issue(context.Context, identity.Actor, string, string) (token.Token, error)
	Create(context.Context, identity.Actor, iam.NewAgentSessionProps) (*iam.AgentSession, error)
	Revoke(context.Context, identity.Actor, string, string) error
}
type Projects interface {
	LookupProject(context.Context, string, string) (*workspace.Project, error)
}
type Sources interface {
	GetSource(context.Context, string, string) (*versioncontrol.Source, error)
}
type Connections interface {
	GetConnection(context.Context, string, string) (*versioncontrol.Connection, error)
}
type GitTokens interface {
	ScopedInstallationToken(context.Context, vcs.Endpoint, []string) (string, time.Time, error)
}
type Workers interface {
	Get(context.Context, string, string) (*iam.Workload, error)
	ListWorkerIDs(context.Context, string, string) ([]string, error)
}

type Agents interface {
	Get(context.Context, string, string) (*iam.Agent, error)
	List(context.Context, iam.ListAgentsQuery) (*pagination.Result[*iam.Agent], error)
}

// Watcher is told of each change of a Session's status, in the transaction that
// makes it.
type Watcher interface {
	SessionChanged(ctx context.Context, run *o.Session) error
}

type Dependencies struct {
	Watcher     Watcher // optional
	Connections Connections
	GitTokens   GitTokens
	Store       Store
	Items       workitem.WorkItemRepository
	WorkItems   WorkItems
	Changes     Changes
	Merges      provenance.MergeRecorder
	// PullRequests is nil when no version-control provider is configured.
	PullRequests      PullRequests
	Projects          Projects
	Sources           Sources
	Settings          workspace.SettingResolver
	Configs           o.AgentConfigRepository
	Access            iam.AccessRepository
	Identities        Identities
	Pools             runner.WorkerPoolRepository
	Workers           Workers
	Agents            Agents
	Fleet             runner.WorkerReader
	Principals        iam.PrincipalReader
	Inbox             runner.InboxStore
	HeartbeatInterval time.Duration
	Authorizer        authorization.Authorizer
	Writer            change.Writer
}

type Service struct{ d Dependencies }

func NewService(d Dependencies) (*Service, error) {
	if d.Store == nil || d.Items == nil || d.WorkItems == nil || d.Changes == nil || d.Merges == nil || d.Projects == nil || d.Sources == nil || d.Settings == nil || d.Configs == nil ||
		d.Access == nil || d.Identities == nil || d.Pools == nil || d.Workers == nil || d.Agents == nil || d.Fleet == nil || d.Principals == nil || d.Inbox == nil || d.HeartbeatInterval <= 0 || d.Authorizer == nil {
		return nil, errors.New("sessions: missing service dependency or invalid heartbeat interval")
	}
	if err := d.Writer.Check(); err != nil {
		return nil, err
	}
	return &Service{d}, nil
}

func (s *Service) allow(ctx context.Context, who identity.Caller, project, perm, action string) (context.Context, error) {
	d, err := authorization.Require(ctx, s.d.Authorizer, authorization.Request{OrganizationID: who.OrganizationID, Actor: who.Actor, ResourceID: project, Permission: perm, Action: action})
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

func (s *Service) activeProject(ctx context.Context, org, project string) error {
	p, err := s.d.Projects.LookupProject(ctx, org, project)
	if err != nil {
		return err
	}
	if p.Archived() {
		return o.ErrConflict
	}
	return nil
}

func (s *Service) Get(ctx context.Context, who identity.Caller, id string) (*o.Session, error) {
	run, err := s.d.Store.Session(ctx, who.OrganizationID, id, false)
	if err != nil {
		return nil, err
	}
	if _, err = s.allow(ctx, who, run.ProjectID, o.PermissionSessionRead, "session.read"); err != nil {
		return nil, err
	}
	return run, nil
}

func (s *Service) List(ctx context.Context, who identity.Caller, project, item string, page pagination.Query) (*pagination.Result[o.Session], error) {
	if item != "" {
		w, err := s.d.Items.GetWorkItem(ctx, who.OrganizationID, item)
		if err != nil {
			return nil, err
		}
		project = w.ProjectID()
	}
	if _, err := s.allow(ctx, who, project, o.PermissionSessionRead, "session.list"); err != nil {
		return nil, err
	}
	return s.d.Store.Sessions(ctx, who.OrganizationID, project, item, page)
}

func (s *Service) Events(ctx context.Context, who identity.Caller, id string, after int64, limit int) ([]o.SessionEvent, bool, error) {
	run, err := s.Get(ctx, who, id)
	if err != nil {
		return nil, false, err
	}
	if after < 0 || limit < 1 || limit > 100 {
		return nil, false, o.ErrInvalid
	}
	rows, err := s.d.Store.Events(ctx, who.OrganizationID, id, after, limit)
	return rows, run.Status.Terminal() && len(rows) < limit, err
}
