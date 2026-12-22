package enrollment

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
)

// Revoker suspends workloads and revokes their live credentials in the
// transaction that archives a Cluster or Worker Pool.
type Revoker struct {
	principals  iam.PrincipalRepository
	workloads   iam.WorkloadRepository
	credentials iam.WorkloadCredentialRepository
	writer      change.Writer
}

// NewRevoker opens no transaction of its own. Only the writer's Outbox is used.
func NewRevoker(
	principals iam.PrincipalRepository,
	workloads iam.WorkloadRepository,
	credentials iam.WorkloadCredentialRepository,
	writer change.Writer,
) (*Revoker, error) {
	switch {
	case principals == nil:
		return nil, errors.New("workload revoker: PrincipalRepo is required")
	case workloads == nil:
		return nil, errors.New("workload revoker: WorkloadRepo is required")
	case credentials == nil:
		return nil, errors.New("workload revoker: CredentialRepo is required")
	case writer.Outbox == nil:
		return nil, errors.New("workload revoker: an Outbox Recorder is required")
	}
	return &Revoker{principals: principals, workloads: workloads, credentials: credentials, writer: writer}, nil
}

// RevokeRuntimeAgent suspends the workload and revokes its live credentials. A
// principal that is gone, or is not a workload, is left alone: there is
// nothing of a runtime agent to revoke.
func (r *Revoker) RevokeRuntimeAgent(ctx context.Context, organizationID, principalID string) error {
	return revokePrincipal(ctx, r.principals, r.workloads, r.credentials, r.writer, organizationID, principalID)
}

// RevokeWorkers leaves other pools and components alone.
func (r *Revoker) RevokeWorkers(ctx context.Context, organizationID, poolID string) error {
	ids, err := r.workloads.ListWorkerIDs(ctx, organizationID, poolID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := revokePrincipal(ctx, r.principals, r.workloads, r.credentials, r.writer, organizationID, id); err != nil {
			return err
		}
	}
	return nil
}

func revokePrincipal(
	ctx context.Context,
	principals iam.PrincipalRepository,
	workloads iam.WorkloadRepository,
	credentials iam.WorkloadCredentialRepository,
	writer change.Writer,
	organizationID, principalID string,
) error {
	principal, err := principals.Get(ctx, organizationID, principalID)
	if errors.Is(err, iam.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if principal.Kind != iam.PrincipalWorkload {
		return nil
	}
	workload, err := workloads.Get(ctx, organizationID, principal.ID)
	if errors.Is(err, iam.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if workload.Active() {
		if err := workload.Suspend(); err != nil {
			return fmt.Errorf("suspend workload %s: %w", workload.ID(), err)
		}
		if err := workloads.Write(ctx, workload); err != nil {
			return fmt.Errorf("suspend workload %s: %w", workload.ID(), err)
		}
		if err := writer.Events(ctx, iam.AggregateWorkload, workload.ID(), workload); err != nil {
			return err
		}
	}
	live, err := credentials.ListByPrincipal(ctx, organizationID, workload.ID())
	if err != nil {
		return err
	}
	for _, credential := range live {
		if credential.Revoked() {
			continue
		}
		credential.Revoke()
		if err := credentials.Write(ctx, credential); err != nil {
			return fmt.Errorf("revoke credential %s: %w", credential.ID(), err)
		}
		if err := writer.Events(ctx, iam.AggregateWorkloadCredential, credential.ID(), credential); err != nil {
			return err
		}
	}
	return nil
}
