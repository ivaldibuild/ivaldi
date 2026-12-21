package deployments

import (
	"context"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// NewLogService returns the DeploymentLogService, authorizing reads, built
// from the same options as NewService plus WithDeploymentLogs. It needs only
// the Deployments, Targets, Clusters, Applications, the authorizer, and the
// log repository.
func NewLogService(opts ...ServiceOption) (delivery.DeploymentLogService, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	required := []struct {
		name string
		ok   bool
	}{
		{"DeploymentRepo", o.deployments != nil},
		{"DeploymentLogs", o.logs != nil},
		{"Targets", o.targets != nil},
		{"Clusters", o.clusters != nil},
		{"Applications", o.applications != nil},
		{"Authorizer", o.authz != nil},
	}
	for _, r := range required {
		if !r.ok {
			return nil, fmt.Errorf("deployment log service: %s is required", r.name)
		}
	}
	s := &logService{options: o}
	return &authorizedLog{next: s, authz: o.authz, deployments: o.deployments, applications: o.applications}, nil
}

type logService struct {
	options
}

// AppendDeploymentLog takes no lock: lines are idempotent by attempt and
// sequence, and a runtime agent replaced mid-batch can only add lines about
// an apply it was running.
func (s *logService) AppendDeploymentLog(ctx context.Context, actor identity.Actor, in delivery.AppendDeploymentLogInput) error {
	if err := in.Validate(); err != nil {
		return err
	}
	d, err := s.deployments.GetDeployment(ctx, in.OrganizationID, in.DeploymentID)
	if err != nil {
		return err
	}
	target, err := s.targets.GetTarget(ctx, in.OrganizationID, d.TargetID())
	if err != nil {
		return err
	}
	cluster, err := s.clusters.GetCluster(ctx, in.OrganizationID, target.ClusterID())
	if err != nil {
		return err
	}
	if err := requireRuntimeAgent(cluster, actor.PrincipalID); err != nil {
		return err
	}
	if d.Source() == delivery.DeploymentObserved {
		return fmt.Errorf("%w: an observed deployment was not applied by the runtime agent and has no log", delivery.ErrDeploymentStatus)
	}
	if len(in.Lines) == 0 {
		return nil
	}
	return s.logs.AppendDeploymentLog(ctx, in.OrganizationID, d.ID(), in.Attempt, in.Lines)
}

func (s *logService) DeploymentLog(ctx context.Context, _ identity.Actor, query delivery.DeploymentLogQuery) (*delivery.DeploymentLog, error) {
	if query.After < 0 {
		return nil, delivery.NewErrInvalidInput("after cannot be negative")
	}
	switch {
	case query.Limit <= 0:
		query.Limit = delivery.DefaultDeploymentLogPage
	case query.Limit > delivery.MaxDeploymentLogPage:
		query.Limit = delivery.MaxDeploymentLogPage
	}
	lines, err := s.logs.ListDeploymentLog(ctx, query)
	if err != nil {
		return nil, err
	}
	out := &delivery.DeploymentLog{Lines: lines, Next: query.After}
	if n := len(lines); n > 0 {
		out.Next = lines[n-1].Position
	}
	return out, nil
}

// authorizedLog checks reads with the authorizer. Appends are not: only the
// runtime agent of the Deployment's Cluster may append, which the service
// enforces.
type authorizedLog struct {
	next         delivery.DeploymentLogService
	authz        authorization.Authorizer
	deployments  delivery.DeploymentRepository
	applications Applications
}

func (a *authorizedLog) AppendDeploymentLog(ctx context.Context, actor identity.Actor, in delivery.AppendDeploymentLogInput) error {
	return a.next.AppendDeploymentLog(ctx, actor, in)
}

func (a *authorizedLog) DeploymentLog(ctx context.Context, actor identity.Actor, query delivery.DeploymentLogQuery) (*delivery.DeploymentLog, error) {
	d, err := a.deployments.GetDeployment(ctx, query.OrganizationID, query.DeploymentID)
	if err != nil {
		return nil, err
	}
	app, err := a.applications.GetApplication(ctx, query.OrganizationID, d.ApplicationID())
	if err != nil {
		return nil, err
	}
	if _, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, Permission: delivery.PermissionDeploymentRead, OrganizationID: query.OrganizationID,
		ResourceID: app.ProjectID(), Action: delivery.ActionDeploymentLogRead,
	}); err != nil {
		return nil, err
	}
	query.DeploymentID = d.ID()
	return a.next.DeploymentLog(ctx, actor, query)
}
