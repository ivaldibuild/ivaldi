package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/fleet"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workspace"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Start creates the Session principal, queue entry, log, Work Item change
// and runner notifications in one transaction. A failed dispatch rolls back all of them.
func (s *Service) Start(ctx context.Context, who identity.Caller, item string, in o.StartSessionInput) (*o.Session, error) {
	return s.start(ctx, who, item, in, nil)
}

func (s *Service) start(ctx context.Context, who identity.Caller, item string, in o.StartSessionInput, followUp *o.FollowUp) (*o.Session, error) {
	if !who.Actor.IsUser() {
		return nil, authorization.ErrDenied
	}
	org := who.OrganizationID
	var run *o.Session
	err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		w, err := s.d.Items.GetWorkItemForUpdate(ctx, org, item)
		if err != nil {
			return err
		}
		ctx, err = s.allow(ctx, who, w.ProjectID(), o.PermissionSessionCreate, "session.create")
		if err != nil {
			return err
		}
		if w.Archived() || w.Status().Terminal() {
			return o.ErrConflict
		}
		if err := s.activeProject(ctx, org, w.ProjectID()); err != nil {
			return err
		}
		run, err = s.prepare(ctx, who, w, in, followUp)
		if err != nil {
			return err
		}
		duration, err := time.ParseDuration(run.SandboxProfile.MaxDuration)
		if err != nil {
			return err
		}
		expires := run.CreatedAt.Add(duration + workerapi.WaitingTimeout)
		principal, err := s.d.Identities.Create(ctx, who.Actor, iam.NewAgentSessionProps{
			PrincipalProps: iam.PrincipalProps{OrganizationID: org, DisplayName: "Session " + run.ID},
			SessionID:      run.ID, WorkItemID: item, AgentPrincipalID: run.AgentID, DelegatorPrincipalID: run.DelegatorPrincipalID,
			ScopeResourceIDs: []string{run.ProjectID}, ExpiresAt: expires,
		})
		if err != nil {
			return err
		}
		run.PrincipalID = principal.ID()
		if err := s.d.Store.InsertSession(ctx, run); err != nil {
			return err
		}
		if err := s.recordStatus(ctx, who, run, nil); err != nil {
			return err
		}
		if err := s.advance(ctx, w); err != nil {
			return err
		}
		return s.dispatch(ctx, run, expires)
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

// prepare resolves and snapshots the execution settings while the Work Item
// is locked. The Project and Organization always come from the stored item.
func (s *Service) prepare(ctx context.Context, who identity.Caller, w *workitem.WorkItem, in o.StartSessionInput, followUp *o.FollowUp) (*o.Session, error) {
	org := w.OrganizationID()
	hasAccess, err := s.agentHasAccess(ctx, org, in.AgentID, w.ProjectID())
	if err != nil {
		return nil, err
	}
	if !hasAccess {
		return nil, workitem.ErrAgentAccess
	}
	config, err := s.agentConfig(ctx, org, in.AgentID)
	if err != nil {
		return nil, err
	}
	scope := workspace.ProjectScope(org, w.WorkspaceID(), w.ProjectID())
	profileID, err := s.setting(ctx, scope, o.SettingDefaultSandboxProfile)
	if err != nil {
		return nil, err
	}
	profile, err := s.d.Store.Profile(ctx, org, profileID, true)
	if err != nil {
		return nil, err
	}
	if profile.ProjectID != w.ProjectID() || profile.ArchivedAt != nil {
		return nil, o.ErrConflict
	}
	poolID, err := s.choosePool(ctx, who, scope, in.WorkerPoolID)
	if err != nil {
		return nil, err
	}
	pool, err := s.d.Pools.GetWorkerPoolForShare(ctx, org, poolID)
	if err != nil {
		return nil, err
	}
	if pool.Archived() {
		return nil, o.ErrConflict
	}
	run, err := o.NewSession(o.SessionSpec{OrganizationID: org, WorkspaceID: w.WorkspaceID(), ProjectID: w.ProjectID(), WorkItemID: w.ID(), Title: w.Title(),
		DelegatorPrincipalID: who.Actor.PrincipalID, WorkerPoolID: poolID, Config: config.Snapshot(), Profile: *profile, FollowUp: followUp}, in)
	if err != nil {
		return nil, err
	}
	for _, sourceID := range run.Sources {
		src, err := s.d.Sources.GetSource(ctx, org, sourceID)
		if err != nil {
			return nil, err
		}
		if src.ProjectID() != w.ProjectID() || src.Archived() || src.UpstreamArchivedAt() != nil || src.CloneURL() == nil {
			return nil, o.NewErrInvalidInput("each Source must be active and cloneable in this Project")
		}
	}
	return run, nil
}

// choosePool returns the pool to run on: the Project's, unless the caller
// names another. Which pool a Project uses is an administrator's setting, so
// going around it takes the permission that changes it, and a lock holds.
func (s *Service) choosePool(ctx context.Context, who identity.Caller, scope workspace.Scope, chosen string) (string, error) {
	configured, err := s.d.Settings.ResolveSetting(ctx, scope, o.SettingWorkerPool)
	if err != nil {
		return "", err
	}
	if chosen == "" || chosen == settingID(configured) {
		return s.setting(ctx, scope, o.SettingWorkerPool)
	}
	if configured.Locked {
		return "", o.NewErrInvalidInput("this Project's Worker Pool is locked")
	}
	if _, err := s.allow(ctx, who, who.OrganizationID, runner.PermissionWorkerPoolManage, "session.choose_worker_pool"); err != nil {
		return "", err
	}
	return chosen, nil
}

func settingID(value workspace.Resolved) string {
	var id string
	if json.Unmarshal(value.Value, &id) != nil {
		return ""
	}
	return id
}

func (s *Service) setting(ctx context.Context, scope workspace.Scope, key string) (string, error) {
	value, err := s.d.Settings.ResolveSetting(ctx, scope, key)
	if err != nil {
		return "", err
	}
	id := settingID(value)
	if id == "" {
		return "", o.NewErrInvalidInput(fmt.Sprintf("configure %s before starting a Session", key))
	}
	return id, nil
}

// The system advances only open or ready Work Items. A second Session must
// never take an item out of review or clear a block.
func (s *Service) advance(ctx context.Context, w *workitem.WorkItem) error {
	if w.Status() != workitem.StatusOpen && w.Status() != workitem.StatusReady {
		return nil
	}
	return s.moveWorkItem(ctx, w, workitem.StatusInProgress)
}

// moveWorkItem moves a locked Work Item as the system.
func (s *Service) moveWorkItem(ctx context.Context, w *workitem.WorkItem, to workitem.Status) error {
	before := w.Snapshot()
	if err := w.ChangeStatus(to, ""); err != nil {
		return err
	}
	if err := s.d.Items.UpdateWorkItem(ctx, w); err != nil {
		return err
	}
	if err := s.d.Writer.Events(ctx, workitem.AggregateWorkItem, w.ID(), w); err != nil {
		return err
	}
	return s.d.Writer.Audit.Record(ctx, audit.Event{OrganizationID: w.OrganizationID(), ResourceID: w.ID(), Type: workitem.EventWorkItemStatusChanged,
		Actor: identity.Actor{Kind: identity.ActorSystem}, Before: before, After: w.Snapshot()})
}

// A notification is a hint to claim work, never a lease. During a rolling
// upgrade a pool can contain workers with different message contracts.
func (s *Service) dispatch(ctx context.Context, run *o.Session, expires time.Time) error {
	org := run.OrganizationID
	ids, err := s.d.Workers.ListWorkerIDs(ctx, org, run.WorkerPoolID)
	if err != nil {
		return err
	}
	principals, err := s.d.Principals.ListByIDs(ctx, org, ids)
	if err != nil {
		return err
	}
	active := make([]string, 0, len(principals))
	for _, p := range principals {
		if p.Kind == iam.PrincipalWorkload && p.Status == iam.PrincipalActive {
			active = append(active, p.ID)
		}
	}
	workers, err := s.d.Inbox.AvailableWorkers(ctx, org, active, fleet.OnlineSince(s.d.HeartbeatInterval))
	if err != nil {
		return err
	}
	if len(workers) > 0 {
		reports, err := s.d.Inbox.WorkerReports(ctx, org, workers)
		if err != nil {
			return err
		}
		if run.Mode == o.ModePlanFirst && !slices.ContainsFunc(reports, func(r runner.WorkerReport) bool { return r.TakesPlans }) {
			return ErrCannotPlan
		}
		var owner string
		if run.AgentConfig.ClaudeSubscription {
			owner = run.DelegatorPrincipalID
		}
		workers = workers[:0]
		for _, report := range reports {
			if (run.Mode != o.ModePlanFirst || report.TakesPlans) && report.Supports(run.Harness, run.Model, run.AgentConfig.ModelCredential, owner) {
				workers = append(workers, report.PrincipalID)
			}
		}
		slices.Sort(workers)
	}
	body, err := json.Marshal(map[string]string{"session_id": run.ID})
	if err != nil {
		return err
	}
	version := int32(1)
	if len(run.Continues) > 0 {
		version = 2
	}
	delivered := false
	for _, worker := range workers {
		_, err := s.d.Inbox.Append(ctx, runner.Recipient{OrganizationID: org, PrincipalID: worker}, runner.MessageInput{Type: o.WorkAvailable, ContractVersion: version, Body: body, ExpiresAt: expires})
		if errors.Is(err, runner.ErrUnsupportedContract) {
			continue
		}
		if err != nil {
			return err
		}
		delivered = true
	}
	if !delivered {
		return o.ErrNoWorker
	}
	return nil
}
