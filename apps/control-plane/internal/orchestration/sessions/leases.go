package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Only explicit specification failures and missing dependencies are permanent.
// An unrelated conflict from a repository must remain retryable.
var errInvalidSpec = fmt.Errorf("%w: invalid Session specification", o.ErrConflict)

// maxEarlierPullRequests is how many of a Work Item's latest pull requests a
// new Session is told about.
const maxEarlierPullRequests = 20

// Enrollment binds the authenticated principal to a pool. No worker route
// accepts a pool, holder or Organization from the request body.
func (s *Service) worker(ctx context.Context, who identity.Caller) (*iam.Workload, error) {
	if who.Actor.Kind != identity.ActorWorkload || who.OrganizationID == "" {
		return nil, authorization.ErrDenied
	}
	worker, err := s.d.Workers.Get(ctx, who.OrganizationID, who.Actor.PrincipalID)
	if errors.Is(err, iam.ErrNotFound) {
		return nil, authorization.ErrDenied
	}
	if err != nil {
		return nil, err
	}
	if !worker.Active() || worker.Component() != iam.ComponentWorker || worker.Pool() == "" {
		return nil, authorization.ErrDenied
	}
	return worker, nil
}

func workerDecision(ctx context.Context) context.Context {
	return authorization.WithDecision(ctx, "", authorization.Decision{ID: authorization.NewDecisionID(), Outcome: authorization.OutcomeAllow, Rule: "builtin.worker_session"})
}

func (s *Service) Claim(ctx context.Context, who identity.Caller) (*w.ClaimResult, error) {
	// Commit each invalid Session separately so a later lookup failure
	// cannot undo revocation and put it back at the head of the queue.
	for {
		var result w.ClaimResult
		var skipped bool
		err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
			worker, err := s.worker(ctx, who)
			if err != nil {
				return err
			}
			reports, err := s.d.Inbox.WorkerReports(ctx, who.OrganizationID, []string{worker.ID()})
			if err != nil || len(reports) == 0 || !reports[0].RunsSessions {
				return err
			}
			run, err := s.d.Store.NextQueued(ctx, who.OrganizationID, worker.Pool(), reports[0])
			if err != nil || run == nil {
				return err
			}
			result.Session, err = s.spec(ctx, run)
			if errors.Is(err, errInvalidSpec) || errors.Is(err, workitem.ErrNotFound) || errors.Is(err, versioncontrol.ErrNotFound) {
				skipped = true
				system := identity.Caller{OrganizationID: run.OrganizationID, Actor: identity.Actor{Kind: identity.ActorSystem}}
				return s.end(ctx, system, run, o.Failed, o.InvalidSpec, "")
			}
			if err != nil {
				return err
			}
			before := *run
			if err := run.Transition(o.Provisioning, ""); err != nil {
				return err
			}
			run.WorkerPrincipalID = worker.ID()
			s.extend(run)
			result.Session.LeaseExpiresAt = *run.LeaseExpiresAt
			if err := s.forwardQueued(ctx, run); err != nil {
				return err
			}
			if err := s.d.Store.UpdateStatus(ctx, run); err != nil {
				return err
			}
			return s.recordStatus(workerDecision(ctx), who, run, &before)
		})
		if err != nil {
			return nil, err
		}
		if !skipped {
			return &result, nil
		}
	}
}

func (s *Service) spec(ctx context.Context, run *o.Session) (*w.ClaimedSession, error) {
	item, err := s.d.Items.GetWorkItem(ctx, run.OrganizationID, run.WorkItemID)
	if err != nil {
		return nil, err
	}
	if item.ProjectID() != run.ProjectID {
		return nil, errInvalidSpec
	}
	agents, err := s.d.Principals.ListByIDs(ctx, run.OrganizationID, []string{run.AgentID})
	if err != nil {
		return nil, err
	}
	if len(agents) == 0 {
		return nil, errInvalidSpec
	}
	config, profile := run.AgentConfig, run.SandboxProfile
	spec := &w.ClaimedSession{
		ID:   run.ID,
		Mode: run.Mode,

		WorkItemID:   item.ID(),
		Title:        item.Title(),
		Description:  item.Description(),
		Criteria:     []w.Criterion{},
		Instructions: run.Instructions,

		AgentID:              run.AgentID,
		AgentName:            agents[0].DisplayName,
		SystemPrompt:         config.SystemPrompt,
		ClaudeSubscription:   config.ClaudeSubscription,
		DelegatorPrincipalID: run.DelegatorPrincipalID,
		Harness:              config.Harness,
		Model:                config.Model,
		ModelCredential:      config.ModelCredential,
		Tools:                config.Tools,
		MaxTurns:             config.MaxTurns,
		MaxCost:              config.MaxCost,

		Profile: w.WorkerProfile{
			ID:          profile.ID,
			Base:        profile.Base,
			Setup:       profile.Setup,
			Egress:      profile.Egress,
			MaxDuration: profile.MaxDuration,
			CPUMillis:   profile.Resources.CPUMillis,
			MemoryMiB:   profile.Resources.MemoryMiB,
			DiskGiB:     profile.Resources.DiskGiB,
		},

		Sources: []w.CloneSource{},
		BaseRef: run.BaseRef,

		Background: run.Background,
		Branch:     run.Branch,
	}
	for _, c := range item.AcceptanceCriteria() {
		spec.Criteria = append(spec.Criteria, w.Criterion{ID: c.ID, Description: c.Description, Met: c.Met})
	}
	earlier, err := s.d.Store.WorkItemPullRequests(ctx, run.OrganizationID, run.WorkItemID)
	if err != nil {
		return nil, err
	}
	for _, pr := range earlier[max(0, len(earlier)-maxEarlierPullRequests):] {
		spec.PullRequests = append(spec.PullRequests, w.EarlierPullRequest{
			URL:    pr.URL,
			Status: string(pr.Status),
			Branch: pr.Branch,
			Base:   pr.Base,
			Continued: slices.ContainsFunc(run.Continues, func(c o.ContinuedPullRequest) bool {
				return c.SourceID == pr.SourceID && c.Number == pr.Number
			}),
		})
	}
	for _, id := range run.Sources {
		src, err := s.source(ctx, run, id)
		if err != nil {
			return nil, err
		}
		if src.CloneURL() == nil {
			return nil, errInvalidSpec
		}
		clone := w.CloneSource{ID: id, Path: src.FullName(), CloneURL: *src.CloneURL()}
		if pr := run.Continued(id); pr != nil {
			clone.Branch = pr.Branch
		}
		spec.Sources = append(spec.Sources, clone)
	}
	return spec, nil
}

// Steers submitted before there was a holder are delivered under the same
// row lock as the claim, before any concurrent live steer can be appended.
func (s *Service) forwardQueued(ctx context.Context, run *o.Session) error {
	var after int64
	for {
		page, err := s.d.Store.Events(ctx, run.OrganizationID, run.ID, after, 100)
		if err != nil {
			return err
		}
		for _, event := range page {
			after = event.Sequence
			if event.Kind != "steer" {
				continue
			}
			var msg w.Control
			if err := json.Unmarshal(event.Body, &msg); err != nil {
				return err
			}
			if err := s.sendControl(ctx, run, "steer", w.Control{Message: msg.Message}); err != nil {
				return err
			}
		}
		if len(page) < 100 {
			return nil
		}
	}
}

func (s *Service) extend(run *o.Session) {
	until := clock.Now().Add(3 * s.d.HeartbeatInterval)
	run.LeaseExpiresAt = &until
}

func (s *Service) RenewLeases(ctx context.Context, to runner.Recipient, ids *[]string) error {
	now := clock.Now()
	return s.d.Store.RenewLeases(ctx, to, ids, now, now.Add(3*s.d.HeartbeatInterval))
}

func (s *Service) Statuses(ctx context.Context, who identity.Caller, ids []string) (*w.StatusResult, error) {
	worker, err := s.worker(ctx, who)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 || len(ids) > 100 {
		return nil, o.ErrInvalid
	}
	rows, err := s.d.Store.PoolStatuses(ctx, who.OrganizationID, worker.Pool(), ids)
	if err != nil {
		return nil, err
	}
	result := &w.StatusResult{Sessions: []w.WorkerStatus{}}
	for _, r := range rows {
		result.Sessions = append(result.Sessions, statusOf(&r))
	}
	return result, nil
}

// ExpireLeases takes one lock per transaction so replicas can share the sweep.
func (s *Service) ExpireLeases(ctx context.Context) error {
	for {
		var found bool
		err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
			run, err := s.d.Store.NextExpired(ctx, clock.Now())
			if err != nil || run == nil {
				return err
			}
			found = true
			system := identity.Caller{OrganizationID: run.OrganizationID, Actor: identity.Actor{Kind: identity.ActorSystem}}
			return s.end(ctx, system, run, o.Failed, "runner_lost", "")
		})
		if err != nil || !found {
			return err
		}
	}
}

func (s *Service) RunReaper(ctx context.Context, logger logging.Logger) error {
	ticker := time.NewTicker(s.d.HeartbeatInterval)
	defer ticker.Stop()
	for {
		if err := s.ExpireLeases(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("expire Session leases", logging.F("error", err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
