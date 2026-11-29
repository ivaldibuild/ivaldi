package delivery

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
)

// EnvironmentReader reads one Environment, whatever its state.
// EnvironmentRepository provides it.
type EnvironmentReader interface {
	GetEnvironment(ctx context.Context, organizationID, environmentID string) (*Environment, error)
}

// NewRuleEnvironments returns the policy.Environments that tells policy
// about the Environments an approval rule names: which Workspace each is
// in, its tier, and whether it is archived.
func NewRuleEnvironments(environments EnvironmentReader) (policy.Environments, error) {
	if environments == nil {
		return nil, errors.New("delivery rule environments: environments are required")
	}
	return ruleEnvironments{environments: environments}, nil
}

type ruleEnvironments struct {
	environments EnvironmentReader
}

func (r ruleEnvironments) LookupRuleEnvironment(ctx context.Context, organizationID, environmentID string) (*policy.RuleEnvironment, error) {
	e, err := r.environments.GetEnvironment(ctx, organizationID, environmentID)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: environment %s", policy.ErrNotFound, environmentID)
	}
	if err != nil {
		return nil, err
	}
	return &policy.RuleEnvironment{
		ID: e.ID(), WorkspaceID: e.WorkspaceID(), Tier: policy.EnvironmentTier(e.Tier()), Archived: e.Archived(),
	}, nil
}
