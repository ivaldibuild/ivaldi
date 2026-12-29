package deployments

import (
	"context"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

// authorized asks the authorizer before each operation and passes its
// decision to next in the context. A Deployment request asks per Target,
// because each Target's Environment is its own resource, with the facts
// approval rules match on as its proposal; it passes those facts down too,
// so the request can refuse to act on a decision made on facts that
// changed.
type authorized struct {
	next         delivery.DeploymentService
	facts        factStater
	authz        authorization.Authorizer
	releases     Releases
	targets      Targets
	applications Applications
	deployments  delivery.DeploymentRepository
}

// factStater states the facts of a Deployment before it is authorized, from
// the records the deploy plan reads. The service does.
type factStater interface {
	deploymentFactsFor(ctx context.Context, organizationID string, rel *delivery.Release, targetID string, secretsLatest bool) (policy.DeploymentFacts, error)
}

type authorizedFactsKey struct{ targetID string }

// withAuthorizedFacts records the facts the decision for a Target was made on.
func withAuthorizedFacts(ctx context.Context, targetID string, facts policy.DeploymentFacts) context.Context {
	return context.WithValue(ctx, authorizedFactsKey{targetID}, facts)
}

// authorizedFacts returns the facts the decision for a Target was made on.
func authorizedFacts(ctx context.Context, targetID string) (policy.DeploymentFacts, bool) {
	facts, ok := ctx.Value(authorizedFactsKey{targetID}).(policy.DeploymentFacts)
	return facts, ok
}

var _ delivery.DeploymentService = (*authorized)(nil)

func (a *authorized) decide(ctx context.Context, req authorization.Request) (authorization.Decision, error) {
	d, err := a.authz.Authorize(ctx, req)
	if err != nil {
		return authorization.Decision{}, err
	}
	switch d.Outcome {
	case authorization.OutcomeAllow, authorization.OutcomeRequiresApproval:
		return d, nil
	default:
		return d, &authorization.DeniedError{DecisionID: d.ID, Reason: d.Reason}
	}
}

func (a *authorized) read(ctx context.Context, actor identity.Actor, action, organizationID, applicationID string) error {
	app, err := a.applications.GetApplication(ctx, organizationID, applicationID)
	if err != nil {
		return err
	}
	_, err = authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, Permission: delivery.PermissionDeploymentRead, OrganizationID: organizationID,
		ResourceID: app.ProjectID(), Action: action,
	})
	return err
}

func (a *authorized) RequestDeployments(ctx context.Context, actor identity.Actor, in delivery.RequestDeploymentsInput) ([]*delivery.Deployment, error) {
	rel, err := a.releases.GetRelease(ctx, in.OrganizationID, in.ReleaseID)
	if err != nil {
		return nil, err
	}
	app, err := a.applications.GetApplication(ctx, in.OrganizationID, rel.ApplicationID())
	if err != nil {
		return nil, err
	}
	for _, targetID := range in.TargetIDs {
		facts, err := a.facts.deploymentFactsFor(ctx, in.OrganizationID, rel, targetID, in.SecretsLatest)
		if err != nil {
			return nil, err
		}
		d, err := a.decide(ctx, deploymentCreateRequest(actor, in.OrganizationID, facts))
		if err != nil {
			return nil, err
		}
		ctx = authorization.WithDecision(ctx, targetID, d)
		ctx = withAuthorizedFacts(ctx, targetID, facts)
		if _, err := authorization.Require(ctx, a.authz, authorization.Request{
			Actor: actor, Permission: delivery.PermissionApplicationRead, OrganizationID: in.OrganizationID,
			ResourceID: app.ProjectID(), Action: delivery.ActionDeploymentCreate,
		}); err != nil {
			return nil, err
		}
	}
	return a.next.RequestDeployments(ctx, actor, in)
}

func (a *authorized) GetDeployment(ctx context.Context, actor identity.Actor, organizationID, deploymentID string) (*delivery.DeploymentDetail, error) {
	d, err := a.deployments.GetDeployment(ctx, organizationID, deploymentID)
	if err != nil {
		return nil, err
	}
	if err := a.read(ctx, actor, delivery.ActionDeploymentRead, organizationID, d.ApplicationID()); err != nil {
		return nil, err
	}
	return a.next.GetDeployment(ctx, actor, organizationID, deploymentID)
}

func (a *authorized) ListDeployments(ctx context.Context, actor identity.Actor, query delivery.ListDeploymentsQuery) (*pagination.Result[delivery.DeploymentSnapshot], error) {
	app, err := a.applications.GetApplicationByIdentifier(ctx, query.OrganizationID, query.ApplicationID)
	if err != nil {
		return nil, err
	}
	query.ApplicationID = app.ID()
	if err := a.read(ctx, actor, delivery.ActionDeploymentList, query.OrganizationID, query.ApplicationID); err != nil {
		return nil, err
	}
	return a.next.ListDeployments(ctx, actor, query)
}

func (a *authorized) CancelDeployment(ctx context.Context, actor identity.Actor, organizationID, deploymentID string) (*delivery.DeploymentDetail, error) {
	d, err := a.deployments.GetDeployment(ctx, organizationID, deploymentID)
	if err != nil {
		return nil, err
	}
	target, err := a.targets.GetTarget(ctx, organizationID, d.TargetID())
	if err != nil {
		return nil, err
	}
	// A cancellation runs at once, so a decision that needs approval is
	// refused rather than treated as allowed; only a request can wait for one.
	decision, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, Permission: delivery.PermissionDeploymentCreate, OrganizationID: organizationID,
		ResourceID: target.EnvironmentID(), Action: delivery.ActionDeploymentCancel, Proposal: deploymentID,
	})
	if err != nil {
		return nil, err
	}
	ctx = authorization.WithDecision(ctx, deploymentID, decision)
	return a.next.CancelDeployment(ctx, actor, organizationID, deploymentID)
}

// ListClusterAssignments is not checked by the authorizer: only the
// Cluster's runtime agent may read its assignments, which the service enforces.
func (a *authorized) ListClusterAssignments(ctx context.Context, actor identity.Actor, organizationID, clusterID string) ([]delivery.DeploymentAssignment, error) {
	return a.next.ListClusterAssignments(ctx, actor, organizationID, clusterID)
}

// GetDeploymentAssignment is not checked by the authorizer: only the runtime agent
// of the Deployment's Cluster may read it, which the service enforces.
func (a *authorized) GetDeploymentAssignment(ctx context.Context, actor identity.Actor, organizationID, deploymentID string) (*delivery.DeploymentAssignment, error) {
	return a.next.GetDeploymentAssignment(ctx, actor, organizationID, deploymentID)
}

func (a *authorized) ReportDeployment(ctx context.Context, actor identity.Actor, in delivery.ReportDeploymentInput) (*delivery.DeploymentDetail, error) {
	return a.next.ReportDeployment(ctx, actor, in)
}

// Observe is not checked by the authorizer: only the Cluster's runtime agent may
// report what it sees, which the service enforces.
func (a *authorized) Observe(ctx context.Context, actor identity.Actor, in delivery.ObserveInput) (*delivery.DeploymentDetail, error) {
	return a.next.Observe(ctx, actor, in)
}

func (a *authorized) ReleaseChanges(ctx context.Context, actor identity.Actor, query delivery.ReleaseChangesQuery) (*delivery.ReleaseChanges, error) {
	rel, err := a.releases.GetRelease(ctx, query.OrganizationID, query.ReleaseID)
	if err != nil {
		return nil, err
	}
	if err := a.read(ctx, actor, delivery.ActionDeploymentChanges, query.OrganizationID, rel.ApplicationID()); err != nil {
		return nil, err
	}
	changes, err := a.next.ReleaseChanges(ctx, actor, query)
	if err != nil {
		return nil, err
	}
	if changes.Approval, err = a.approval(ctx, actor, query.OrganizationID, rel, query.TargetID, query.SecretsLatest); err != nil {
		return nil, err
	}
	return changes, nil
}

func (a *authorized) ReleaseProgress(ctx context.Context, actor identity.Actor, organizationID, releaseID string) (*delivery.ReleaseProgress, error) {
	rel, err := a.releases.GetRelease(ctx, organizationID, releaseID)
	if err != nil {
		return nil, err
	}
	if err := a.read(ctx, actor, delivery.ActionDeploymentProgress, organizationID, rel.ApplicationID()); err != nil {
		return nil, err
	}
	return a.next.ReleaseProgress(ctx, actor, organizationID, releaseID)
}

// approval asks the authorizer what a request to deploy rel to the Target
// would be answered, which changes nothing: the same question
// RequestDeployments asks for a request with secretsLatest, without acting
// on the decision. An allowed decision naming a rule means a rule matched
// and exempted it.
func (a *authorized) approval(ctx context.Context, actor identity.Actor, organizationID string, rel *delivery.Release, targetID string, secretsLatest bool) (*delivery.DeploymentApproval, error) {
	facts, err := a.facts.deploymentFactsFor(ctx, organizationID, rel, targetID, secretsLatest)
	if err != nil {
		return nil, err
	}
	d, err := a.authz.Authorize(ctx, deploymentCreateRequest(actor, organizationID, facts))
	if err != nil {
		return nil, fmt.Errorf("authorize %s: %w", delivery.ActionDeploymentCreate, err)
	}
	switch d.Outcome {
	case authorization.OutcomeAllow:
		return &delivery.DeploymentApproval{Exempt: d.Rule != "", Rule: d.Rule, Reason: d.Reason}, nil
	case authorization.OutcomeRequiresApproval:
		return &delivery.DeploymentApproval{Required: true, Rule: d.Rule, Reason: d.Reason}, nil
	default:
		return nil, nil
	}
}
