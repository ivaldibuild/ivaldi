package deployments

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
	"github.com/ivaldibuild/ivaldi/pkg/release"
)

func (s *service) ReleaseProgress(ctx context.Context, _ identity.Actor, organizationID, releaseID string) (*delivery.ReleaseProgress, error) {
	rel, err := s.releases.GetRelease(ctx, organizationID, releaseID)
	if err != nil {
		return nil, err
	}
	channel, err := s.applications.GetChannel(ctx, organizationID, rel.ChannelID())
	if err != nil {
		return nil, err
	}
	l, err := s.lifecycles.GetLifecycle(ctx, organizationID, channel.LifecycleID())
	if err != nil {
		return nil, err
	}
	succeeded, err := s.deployments.ListSucceededEnvironmentIDs(ctx, organizationID, releaseID)
	if err != nil {
		return nil, err
	}
	placed, err := s.placedTargets(ctx, rel)
	if err != nil {
		return nil, err
	}

	out := &delivery.ReleaseProgress{
		ReleaseID: rel.ID(), LifecycleID: l.ID(),
		Phases: []delivery.PhaseProgress{}, NextEnvironmentIDs: []string{},
	}
	for i, phase := range l.Phases() {
		p := delivery.PhaseProgress{
			ID: phase.ID, Name: phase.Name, Optional: phase.Optional,
			Status: delivery.PhaseOpen, Environments: []delivery.EnvironmentProgress{},
		}
		blocking, missing := phaseOpen(l, i, succeeded)
		done := 0
		for _, environmentID := range phase.EnvironmentIDs {
			env, err := s.environments.GetEnvironment(ctx, organizationID, environmentID)
			if err != nil {
				return nil, err
			}
			e, err := s.environmentProgress(ctx, rel, env, placed[environmentID], slices.Contains(succeeded, environmentID), blocking == nil)
			if err != nil {
				return nil, err
			}
			if e.Succeeded {
				done++
			}
			p.Environments = append(p.Environments, e)
		}
		slices.SortFunc(p.Environments, func(a, b delivery.EnvironmentProgress) int {
			return cmp.Compare(a.DisplayName, b.DisplayName)
		})
		switch {
		case done > 0 && done >= phaseRequired(phase):
			p.Status = delivery.PhaseComplete
		case blocking != nil:
			p.Status = delivery.PhaseWaiting
			p.Reason = s.phaseReason(ctx, organizationID, blocking, missing)
		}
		out.Phases = append(out.Phases, p)
	}
	if rel.Status() != release.StatusPublished {
		out.Reason = fmt.Sprintf("the release is %s; only a published release can be promoted", rel.Status())
	} else {
		out.NextEnvironmentIDs, out.Reason = nextEnvironments(out.Phases)
	}
	return out, nil
}

// placedTargets returns the active Targets rel's Application is placed on,
// with their placements, by Environment.
func (s *service) placedTargets(ctx context.Context, rel *delivery.Release) (map[string][]placedTarget, error) {
	placements, err := s.applications.ListPlacements(ctx, rel.OrganizationID(), rel.ApplicationID())
	if err != nil {
		return nil, err
	}
	out := map[string][]placedTarget{}
	for _, placement := range placements {
		target, err := s.targets.GetTarget(ctx, rel.OrganizationID(), placement.TargetID())
		if err != nil {
			return nil, err
		}
		if !target.Archived() {
			out[target.EnvironmentID()] = append(out[target.EnvironmentID()], placedTarget{target, placement})
		}
	}
	return out, nil
}

type placedTarget struct {
	target    *delivery.Target
	placement *delivery.Placement
}

func (s *service) environmentProgress(ctx context.Context, rel *delivery.Release, env *delivery.Environment, placed []placedTarget, succeeded, open bool) (delivery.EnvironmentProgress, error) {
	e := delivery.EnvironmentProgress{
		ID: env.ID(), Slug: env.Slug(), DisplayName: env.DisplayName(), Succeeded: succeeded,
		ExecutionEnabled: env.ExecutionEnabled(),
		Targets:          []delivery.TargetProgress{}, PromotableTargetIDs: []string{},
	}
	for _, p := range placed {
		t := delivery.TargetProgress{ID: p.target.ID(), DisplayName: p.target.DisplayName()}
		if current := p.placement.CurrentReleaseID(); current != nil && *current == rel.ID() {
			t.Current = true
		}
		latest, err := s.latestDeployment(ctx, rel, p.target.ID())
		if err != nil {
			return e, err
		}
		if latest != nil {
			t.DeploymentID, t.DeploymentStatus = new(latest.ID()), new(latest.Status())
		}
		if succeeded {
			if t.Problem, err = s.releaseProblem(ctx, rel, p.placement, latest); err != nil {
				return e, err
			}
		}
		e.Targets = append(e.Targets, t)
		if open && rel.Status() == release.StatusPublished && env.ExecutionEnabled() && !env.Archived() && !t.Current && !underWay(t) {
			e.PromotableTargetIDs = append(e.PromotableTargetIDs, t.ID)
		}
	}
	slices.SortFunc(e.Targets, func(a, b delivery.TargetProgress) int {
		return cmp.Or(cmp.Compare(a.DisplayName, b.DisplayName), cmp.Compare(a.ID, b.ID))
	})
	slices.Sort(e.PromotableTargetIDs)
	return e, nil
}

// latestDeployment returns the Release's last requested Deployment to the
// Target, or nil when it has none.
func (s *service) latestDeployment(ctx context.Context, rel *delivery.Release, targetID string) (*delivery.Deployment, error) {
	page, err := s.deployments.ListDeployments(ctx, delivery.ListDeploymentsQuery{
		OrganizationID: rel.OrganizationID(), ApplicationID: rel.ApplicationID(), ReleaseID: rel.ID(), TargetID: targetID,
		Page: pagination.Query{Limit: 1, SortBy: "requested_at", SortOrder: pagination.SortDescending},
	})
	if err != nil || len(page.Items) == 0 {
		return nil, err
	}
	return page.Items[0], nil
}

// releaseProblem says what went wrong with a Release that has succeeded in
// the placement's Environment: its latest Deployment there broke, or the
// Target was rolled back from it.
func (s *service) releaseProblem(ctx context.Context, rel *delivery.Release, placement *delivery.Placement, latest *delivery.Deployment) (*delivery.ReleaseProblem, error) {
	if latest != nil {
		switch latest.Status() {
		case release.DeploymentDegraded:
			return new(delivery.ReleaseDegraded), nil
		case release.DeploymentFailed:
			return new(delivery.ReleaseFailed), nil
		}
	}
	if placement.CurrentDeploymentID() == nil {
		return nil, nil
	}
	current, err := s.deployments.GetDeployment(ctx, rel.OrganizationID(), *placement.CurrentDeploymentID())
	if err != nil {
		return nil, err
	}
	if current.Reason() != delivery.DeploymentRollback || current.PreviousDeploymentID() == nil {
		return nil, nil
	}
	replaced, err := s.deployments.GetDeployment(ctx, rel.OrganizationID(), *current.PreviousDeploymentID())
	if errors.Is(err, delivery.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if replaced.ReleaseID() == rel.ID() && current.ReleaseID() != rel.ID() {
		return new(delivery.ReleaseRolledBack), nil
	}
	return nil, nil
}

// underWay reports whether the Release's latest Deployment to the Target is
// waiting or running.
func underWay(t delivery.TargetProgress) bool {
	if t.DeploymentStatus == nil {
		return false
	}
	switch *t.DeploymentStatus {
	case release.DeploymentPending, release.DeploymentAwaitingApproval, release.DeploymentApplying, release.DeploymentProgressing:
		return true
	}
	return false
}

// nextEnvironments picks where a Release goes next: the first phase it has
// not completed, starting from the furthest one it has succeeded in, so an
// optional phase it skipped is not gone back to. An optional phase with
// nowhere to deploy is passed over. When there is nowhere to go, it says why.
func nextEnvironments(phases []delivery.PhaseProgress) ([]string, string) {
	start := 0
	for i, p := range phases {
		if slices.ContainsFunc(p.Environments, func(e delivery.EnvironmentProgress) bool { return e.Succeeded }) {
			start = i
		}
	}
	for _, p := range phases[start:] {
		if p.Status == delivery.PhaseComplete {
			continue
		}
		if p.Status == delivery.PhaseWaiting {
			return []string{}, p.Reason
		}
		next, unfinished := []string{}, []string{}
		started, running := false, false
		for _, e := range p.Environments {
			if e.Succeeded {
				continue
			}
			unfinished = append(unfinished, e.DisplayName)
			for _, t := range e.Targets {
				running = running || underWay(t)
				started = started || t.Current
			}
			if len(e.PromotableTargetIDs) > 0 {
				next = append(next, e.ID)
			}
		}
		where := strings.Join(unfinished, ", ")
		switch {
		case running:
			return []string{}, "the release is still being deployed to " + where
		case len(next) > 0:
			return next, ""
		case started:
			return []string{}, "the release has not been healthy in " + where + " yet"
		case !p.Optional:
			return []string{}, "the application has no target Ivaldi can deploy to in " + where
		}
	}
	return []string{}, "the release has been through every phase of its lifecycle"
}
