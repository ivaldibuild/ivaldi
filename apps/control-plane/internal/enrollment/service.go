package enrollment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/workloadauth"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/outbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/transaction"
)

var errNotWorker = errors.New("a worker credential is required")

type ServiceOption func(*options)

type options struct {
	workloads     iam.WorkloadRepository
	tokens        iam.WorkloadEnrollmentTokenRepository
	credentials   iam.WorkloadCredentialRepository
	principals    iam.PrincipalRepository
	clusters      Clusters
	pools         WorkerPools
	kubernetes    workloadauth.KubernetesVerifier
	authz         authorization.Authorizer
	writer        change.Writer
	enrolTTL      time.Duration
	credentialTTL time.Duration
	grace         time.Duration
	logger        logging.Logger
	install       InstallDetails
}

func WithWorkloadRepo(r iam.WorkloadRepository) ServiceOption {
	return func(o *options) { o.workloads = r }
}
func WithEnrollmentTokenRepo(r iam.WorkloadEnrollmentTokenRepository) ServiceOption {
	return func(o *options) { o.tokens = r }
}
func WithCredentialRepo(r iam.WorkloadCredentialRepository) ServiceOption {
	return func(o *options) { o.credentials = r }
}
func WithPrincipalRepo(r iam.PrincipalRepository) ServiceOption {
	return func(o *options) { o.principals = r }
}
func WithWorkerPools(r WorkerPools) ServiceOption {
	return func(o *options) { o.pools = r }
}
func WithClusters(r Clusters) ServiceOption {
	return func(o *options) { o.clusters = r }
}

// WithLogger logs what the service cannot report to its caller, such as a
// refused enrolment it failed to record. It defaults to discarding.
func WithLogger(l logging.Logger) ServiceOption {
	return func(o *options) { o.logger = l }
}
func WithKubernetesVerifier(v workloadauth.KubernetesVerifier) ServiceOption {
	return func(o *options) { o.kubernetes = v }
}
func WithAuthorizer(a authorization.Authorizer) ServiceOption {
	return func(o *options) { o.authz = a }
}
func WithTransactor(tx transaction.Transactor) ServiceOption {
	return func(o *options) { o.writer.Tx = tx }
}
func WithOutboxRecorder(r outbox.Recorder) ServiceOption {
	return func(o *options) { o.writer.Outbox = r }
}
func WithAuditRecorder(r audit.Recorder) ServiceOption {
	return func(o *options) { o.writer.Audit = r }
}
func WithEnrollmentTokenTTL(d time.Duration) ServiceOption {
	return func(o *options) { o.enrolTTL = d }
}
func WithCredentialTTL(d time.Duration) ServiceOption {
	return func(o *options) { o.credentialTTL = d }
}
func WithGracePeriod(d time.Duration) ServiceOption {
	return func(o *options) { o.grace = d }
}

// WithInstall sets what the onboarding guide shows for installing the runtime agent.
func WithInstall(d InstallDetails) ServiceOption {
	return func(o *options) { o.install = d }
}

// NewService returns the enrollment Service, authorizing administrative
// operations and validating its dependencies.
func NewService(opts ...ServiceOption) (Service, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	switch {
	case o.workloads == nil:
		return nil, errors.New("enrollment: WorkloadRepo is required")
	case o.tokens == nil:
		return nil, errors.New("enrollment: EnrollmentTokenRepo is required")
	case o.credentials == nil:
		return nil, errors.New("enrollment: CredentialRepo is required")
	case o.principals == nil:
		return nil, errors.New("enrollment: PrincipalRepo is required")
	case o.clusters == nil:
		return nil, errors.New("enrollment: Clusters is required")
	case o.pools == nil:
		return nil, errors.New("enrollment: WorkerPools is required")
	case o.authz == nil:
		return nil, errors.New("enrollment: Authorizer is required")
	}
	if err := o.writer.Check(); err != nil {
		return nil, fmt.Errorf("enrollment: %w", err)
	}
	if o.enrolTTL <= 0 {
		o.enrolTTL = DefaultEnrollmentTokenTTL
	}
	if o.credentialTTL <= 0 {
		o.credentialTTL = DefaultCredentialTTL
	}
	if o.grace <= 0 {
		o.grace = DefaultGracePeriod
	}
	if o.logger == nil {
		o.logger = logging.Nop()
	}
	return &authorized{next: &service{options: o}, authz: o.authz}, nil
}

type service struct{ options }

func (s *service) Create(ctx context.Context, actor identity.Actor, in CreateInput) (*IssuedEnrolment, error) {
	if !in.Method.Valid() {
		return nil, delivery.NewErrInvalidInput("credential method must be bearer, mtls, or kubernetes")
	}
	// A projected-token enrolment can only be redeemed when this control
	// plane trusts the cluster's OIDC issuer, so a token it could never
	// redeem is refused now rather than failing silently in the cluster.
	if in.Method == MethodKubernetes && !slices.Contains(s.install.CredentialKinds, string(MethodKubernetes)) {
		return nil, delivery.NewErrInvalidInput("this control plane trusts no Kubernetes OIDC issuer, so the runtime agent must use a bearer token; set runners.kubernetes_issuers to enable projected tokens")
	}
	issued, err := s.issue(ctx, actor, iam.NewWorkloadEnrollmentTokenProps{
		OrganizationID: in.OrganizationID, Pool: "cluster:" + in.ClusterID, ClusterID: &in.ClusterID, CredentialKind: in.Method.Kind(),
	})
	if err != nil {
		return nil, err
	}
	return &IssuedEnrolment{
		ClusterID: in.ClusterID, Method: in.Method, Token: issued.secret,
		Pool: issued.pool, ExpiresAt: issued.expires, Install: s.install,
	}, nil
}

func (s *service) CreateWorker(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*IssuedWorkerEnrolment, error) {
	issued, err := s.issue(ctx, actor, iam.NewWorkloadEnrollmentTokenProps{
		OrganizationID: organizationID, Pool: poolID, CredentialKind: iam.CredentialBearerToken,
	})
	if err != nil {
		return nil, err
	}
	return &IssuedWorkerEnrolment{WorkerPoolID: poolID, Method: MethodBearer, Token: issued.secret, ExpiresAt: issued.expires}, nil
}

// A shared lock keeps the pool active through the transaction while
// allowing different workers in the pool to enrol or renew together.
func (s *service) activePool(ctx context.Context, org, poolID string) (*runner.WorkerPool, error) {
	pool, err := s.pools.GetWorkerPoolForShare(ctx, org, poolID)
	if err != nil {
		return nil, err
	}
	if pool.Archived() {
		return nil, runner.ErrArchived
	}
	return pool, nil
}

func (s *service) activeCluster(ctx context.Context, org, clusterID string) (*delivery.Cluster, error) {
	cluster, err := s.clusters.GetClusterForUpdate(ctx, org, clusterID)
	if err != nil {
		return nil, err
	}
	if cluster.Archived() {
		return nil, fmt.Errorf("%w: cluster %s", delivery.ErrArchived, cluster.ID())
	}
	return cluster, nil
}

type issuedToken struct {
	secret, pool string
	expires      time.Time
}

func (s *service) issue(ctx context.Context, actor identity.Actor, props iam.NewWorkloadEnrollmentTokenProps) (*issuedToken, error) {
	secret, err := iam.NewWorkloadEnrollmentTokenSecret()
	if err != nil {
		return nil, err
	}
	props.TokenHash = secret.Hash
	props.ExpiresAt = clock.Now().Add(s.enrolTTL)
	props.CreatedByPrincipalID = actor.PrincipalID
	err = s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if props.ClusterID != nil {
			if _, err := s.activeCluster(ctx, props.OrganizationID, *props.ClusterID); err != nil {
				return err
			}
		} else if _, err := s.activePool(ctx, props.OrganizationID, props.Pool); err != nil {
			return err
		}
		token, err := iam.NewWorkloadEnrollmentToken(props, nil)
		if err != nil {
			return err
		}
		if err := s.tokens.Write(ctx, token); err != nil {
			return err
		}
		if err := s.writer.Events(ctx, iam.AggregateWorkloadEnrollmentToken, token.ID(), token); err != nil {
			return err
		}
		return s.writer.AuditRecord(ctx, audit.Event{
			Type: iam.EventWorkloadEnrollmentCreated, OrganizationID: props.OrganizationID,
			ResourceID: token.ID(), Actor: actor, After: token.Snapshot(),
		})
	})
	if err != nil {
		return nil, err
	}
	return &issuedToken{secret: secret.Secret, pool: props.Pool, expires: props.ExpiresAt}, nil
}

func (s *service) Redeem(ctx context.Context, in RedeemInput) (*Redeemed, error) {
	out, err := s.redeem(ctx, in, iam.ComponentRuntimeAgent)
	if err != nil {
		return nil, err
	}
	return &Redeemed{ClusterID: out.ownerID, CredentialDetails: out.CredentialDetails}, nil
}

func (s *service) RedeemWorker(ctx context.Context, token string) (*WorkerRedeemed, error) {
	out, err := s.redeem(ctx, RedeemInput{Token: token, Method: MethodBearer}, iam.ComponentWorker)
	if err != nil {
		return nil, err
	}
	return &WorkerRedeemed{WorkerPoolID: out.ownerID, CredentialDetails: out.CredentialDetails}, nil
}

type redemption struct {
	ownerID string
	CredentialDetails
}

func (s *service) redeem(ctx context.Context, in RedeemInput, component iam.WorkloadComponent) (*redemption, error) {
	if !in.Method.Valid() {
		return nil, delivery.NewErrInvalidInput("credential method must be bearer, mtls, or kubernetes")
	}
	if !iam.IsWorkloadEnrollmentToken(in.Token) {
		return nil, delivery.NewErrInvalidInput("not an enrollment token")
	}
	// Verifying a Kubernetes token can fetch the issuer's keys over the
	// network, so it happens before the transaction takes its row locks.
	kube, err := s.verifyKubernetes(ctx, in)
	if err != nil {
		return nil, err
	}
	// A refused redeem rolls back, so the refusal is recorded outside the
	// transaction that refused it, on the Cluster being enrolled.
	outer := ctx
	var conflict *identityInUseError
	var organizationID, clusterID, tokenID string
	var out redemption
	err = s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		token, err := s.tokens.GetByHashForUpdate(ctx, iam.HashWorkloadEnrollmentToken(in.Token))
		if err != nil {
			return err
		}
		switch {
		case token.Used():
			return fmt.Errorf("%w: enrollment token %s", iam.ErrAlreadyUsed, token.ID())
		case token.Expired():
			return fmt.Errorf("%w: enrollment token %s", iam.ErrExpired, token.ID())
		case component == iam.ComponentWorker && (token.ClusterID() != nil || !id.Valid(runner.WorkerPool{}.Prefix(), token.Pool())):
			return delivery.NewErrInvalidInput("enrollment token is not bound to a worker pool")
		case component == iam.ComponentRuntimeAgent && token.ClusterID() == nil:
			return delivery.NewErrInvalidInput("enrollment token is not bound to a cluster")
		case token.CredentialKind() != in.Method.Kind():
			return delivery.NewErrInvalidInput("enrollment token is for another credential method")
		}
		organizationID, tokenID = token.OrganizationID(), token.ID()
		var cluster *delivery.Cluster
		var displayName string
		if component == iam.ComponentWorker {
			pool, err := s.activePool(ctx, organizationID, token.Pool())
			if err != nil {
				return err
			}
			out.ownerID = pool.ID()
			displayName = "Worker for " + pool.Slug()
		} else {
			clusterID = *token.ClusterID()
			cluster, err = s.activeCluster(ctx, organizationID, clusterID)
			if err != nil {
				return err
			}
			out.ownerID = clusterID
			displayName = "Runtime agent for " + cluster.DisplayName()
		}
		workload, err := iam.NewWorkload(iam.NewWorkloadProps{
			PrincipalProps: iam.PrincipalProps{OrganizationID: organizationID, DisplayName: displayName},
			Component:      component, Pool: token.Pool(),
		}, nil)
		if err != nil {
			return err
		}
		credential, issued, err := s.newCredential(token, workload, in, kube)
		if err != nil {
			return err
		}
		if cluster != nil {
			if err := s.revokeSameIdentity(ctx, organizationID, cluster, credential); err != nil {
				errors.As(err, &conflict)
				return err
			}
		}
		if err := s.workloads.Write(ctx, workload); err != nil {
			return err
		}
		if err := s.credentials.Write(ctx, credential); err != nil {
			return err
		}
		if err := token.Redeem(workload); err != nil {
			return err
		}
		if err := s.tokens.Write(ctx, token); err != nil {
			return err
		}
		// A Cluster replaces its sole runtime agent. Workers in a pool coexist.
		if cluster != nil {
			if err := s.revokeOldRuntimeAgent(ctx, organizationID, cluster); err != nil {
				return err
			}
			if err := cluster.AssignRuntimeAgent(workload.ID()); err != nil {
				return err
			}
			if err := s.clusters.UpdateCluster(ctx, cluster); err != nil {
				return err
			}
		}
		if err := s.events(ctx, workload, credential, token, cluster); err != nil {
			return err
		}
		if err := s.auditRecord(ctx, identity.Actor{PrincipalID: workload.ID(), Kind: identity.ActorWorkload},
			iam.EventWorkloadEnrollmentRedeemed, organizationID, token.ID(), credential.Snapshot()); err != nil {
			return err
		}
		out.CredentialDetails = CredentialDetails{
			OrganizationID:      organizationID,
			WorkloadPrincipalID: workload.ID(), CredentialID: credential.ID(),
			CredentialKind: credential.Kind(), ExpiresAt: credential.NotAfter(),
		}
		if issued != nil {
			out.WorkloadToken = &issued.Secret
		}
		return nil
	})
	if err != nil {
		if conflict != nil {
			s.recordRuntimeAgentFailure(outer, organizationID, clusterID, tokenID, conflict.reason())
		}
		return nil, err
	}
	return &out, nil
}

// identityInUseError refuses a redeem whose workload identity already serves
// another active Cluster. It names the other Cluster only in the record kept
// for the operator, never in the response: the caller holds only a token.
type identityInUseError struct {
	clusterSlug string
}

func (e *identityInUseError) Error() string {
	return fmt.Sprintf("%s: this workload identity already serves another cluster", delivery.ErrIdentityInUse)
}

func (e *identityInUseError) Is(target error) bool { return target == delivery.ErrIdentityInUse }

func (e *identityInUseError) reason() string {
	return "identity_in_use: this workload identity already serves cluster " + e.clusterSlug
}

// recordRuntimeAgentFailure notes a refused redeem on the Cluster being enrolled and
// audits it, in its own transaction so the refusal survives the rollback. It
// is best effort: the redeem already failed, and its error is what the caller
// sees, so a failure here is logged rather than returned.
func (s *service) recordRuntimeAgentFailure(ctx context.Context, organizationID, clusterID, tokenID, reason string) {
	err := s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		cluster, err := s.clusters.GetClusterForUpdate(ctx, organizationID, clusterID)
		if err != nil {
			return err
		}
		if err := cluster.RecordRuntimeAgentFailure(reason); err != nil {
			return err
		}
		if err := s.clusters.UpdateCluster(ctx, cluster); err != nil {
			return err
		}
		// The caller holds only a token, so Ivaldi itself is the actor.
		return s.auditRecord(ctx, identity.Actor{Kind: identity.ActorSystem},
			iam.EventWorkloadEnrollmentRefused, organizationID, tokenID, refusedEnrolment{
				ClusterID: clusterID, Failure: cluster.RuntimeAgentLastFailure(),
			})
	})
	if err != nil {
		s.logger.Error("record a refused enrolment",
			logging.F("organization_id", organizationID),
			logging.F("cluster_id", clusterID),
			logging.F("error", err.Error()))
	}
}

// refusedEnrolment is the audit record of a refused redeem.
type refusedEnrolment struct {
	ClusterID string                        `json:"cluster_id"`
	Failure   *delivery.RuntimeAgentFailure `json:"failure"`
}

// verifyKubernetes verifies the projected service-account token of a
// Kubernetes enrolment. It returns nil for the other methods.
func (s *service) verifyKubernetes(ctx context.Context, in RedeemInput) (*workloadauth.KubernetesIdentity, error) {
	if in.Method != MethodKubernetes {
		return nil, nil
	}
	if s.kubernetes == nil {
		return nil, delivery.NewErrInvalidInput("kubernetes workload identity is not configured")
	}
	if in.KubernetesToken == "" {
		return nil, delivery.NewErrInvalidInput("kubernetes enrolment needs a projected service-account token")
	}
	kube, err := s.kubernetes.Verify(ctx, in.KubernetesToken)
	if err != nil {
		return nil, err
	}
	return &kube, nil
}

func (s *service) newCredential(token *iam.WorkloadEnrollmentToken, workload *iam.Workload, in RedeemInput, kube *workloadauth.KubernetesIdentity) (*iam.WorkloadCredential, *iam.IssuedWorkloadToken, error) {
	now := clock.Now()
	switch in.Method {
	case MethodBearer:
		issued, err := iam.NewWorkloadTokenSecret()
		if err != nil {
			return nil, nil, err
		}
		cred, err := iam.NewWorkloadCredential(iam.NewWorkloadCredentialProps{
			OrganizationID: token.OrganizationID(), PrincipalID: workload.ID(),
			Kind: iam.CredentialBearerToken, Identifier: issued.Prefix, SecretHash: issued.Hash,
			NotAfter: ptr(now.Add(s.credentialTTL)),
		}, nil)
		return cred, &issued, err
	case MethodMTLS:
		if in.ClientCertificateFP == "" || in.ClientCertificateEnds.IsZero() {
			return nil, nil, delivery.NewErrInvalidInput("mTLS enrolment needs a client certificate")
		}
		expires := now.Add(s.credentialTTL)
		if in.ClientCertificateEnds.Before(expires) {
			expires = in.ClientCertificateEnds
		}
		cred, err := iam.NewWorkloadCredential(iam.NewWorkloadCredentialProps{
			OrganizationID: token.OrganizationID(), PrincipalID: workload.ID(),
			Kind: iam.CredentialMTLSCertificate, Identifier: in.ClientCertificateFP,
			NotAfter: &expires,
		}, nil)
		return cred, nil, err
	case MethodKubernetes:
		if kube == nil {
			return nil, nil, delivery.NewErrInvalidInput("kubernetes enrolment needs a verified service-account token")
		}
		cred, err := iam.NewWorkloadCredential(iam.NewWorkloadCredentialProps{
			OrganizationID: token.OrganizationID(), PrincipalID: workload.ID(),
			Kind: iam.CredentialKubernetesServiceAccount, Identifier: workloadauth.KubernetesIdentifier(*kube),
			NotAfter: ptr(now.Add(s.credentialTTL)),
		}, nil)
		return cred, nil, err
	}
	return nil, nil, delivery.NewErrInvalidInput("unknown credential method")
}

func (s *service) Renew(ctx context.Context, caller identity.Caller) (*Renewed, error) {
	return s.renew(ctx, caller, iam.ComponentRuntimeAgent)
}

func (s *service) RenewWorker(ctx context.Context, caller identity.Caller) (*Renewed, error) {
	return s.renew(ctx, caller, iam.ComponentWorker)
}

func (s *service) renew(ctx context.Context, caller identity.Caller, component iam.WorkloadComponent) (*Renewed, error) {
	if caller.Actor.Kind != identity.ActorWorkload || caller.CredentialID == "" {
		return nil, fmt.Errorf("%w: a workload credential is required", identity.ErrInvalidToken)
	}
	var out *Renewed
	err := s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		workload, err := s.workloads.Get(ctx, caller.OrganizationID, caller.Actor.PrincipalID)
		if err != nil {
			return err
		}
		if !workload.Active() {
			return fmt.Errorf("%w: workload is %s", iam.ErrStatus, workload.Status())
		}
		if component == iam.ComponentWorker {
			if workload.Component() != iam.ComponentWorker {
				return errNotWorker
			}
			if _, err := s.activePool(ctx, caller.OrganizationID, workload.Pool()); err != nil {
				return err
			}
		} else {
			if workload.Component() != iam.ComponentRuntimeAgent {
				return delivery.ErrNotRuntimeAgent
			}
			if _, err := s.clusters.GetClusterByRuntimeAgentPrincipalID(ctx, caller.OrganizationID, workload.ID()); err != nil {
				if errors.Is(err, delivery.ErrNotFound) {
					return fmt.Errorf("%w: workload is not a cluster's assigned runtime agent", delivery.ErrNotRuntimeAgent)
				}
				return err
			}
		}
		// Serialize rotation on this credential. A second renewal must see
		// the first successor in ReplacedBy, even during the grace period.
		credential, err := s.credentials.GetForUpdate(ctx, caller.OrganizationID, caller.CredentialID)
		if err != nil {
			return err
		}
		if credential.PrincipalID() != caller.Actor.PrincipalID {
			return fmt.Errorf("%w: credential does not belong to the workload", identity.ErrInvalidToken)
		}
		if err := credential.CheckUsable(); err != nil {
			return err
		}
		// A superseded credential is accepted only for its grace period so
		// in-flight requests finish; it must not mint another successor.
		if credential.ReplacedBy() != nil {
			return fmt.Errorf("%w: workload credential %s was already renewed", iam.ErrStatus, credential.ID())
		}
		if component == iam.ComponentWorker && credential.Kind() != iam.CredentialBearerToken {
			return identity.ErrInvalidToken
		}
		previous := credential.NotAfter()
		now := clock.Now()
		// renewed is the credential the workload uses from now on. Its
		// snapshot, not the response, is audited: the response carries the
		// plaintext bearer token.
		renewed := credential
		switch credential.Kind() {
		case iam.CredentialBearerToken:
			issued, err := iam.NewWorkloadTokenSecret()
			if err != nil {
				return err
			}
			next, err := iam.NewWorkloadCredential(iam.NewWorkloadCredentialProps{
				OrganizationID: caller.OrganizationID, PrincipalID: workload.ID(),
				Kind: iam.CredentialBearerToken, Identifier: issued.Prefix, SecretHash: issued.Hash,
				NotAfter: ptr(now.Add(s.credentialTTL)),
			}, nil)
			if err != nil {
				return err
			}
			if err := s.credentials.Write(ctx, next); err != nil {
				return err
			}
			if err := credential.Supersede(next.ID(), now.Add(s.grace)); err != nil {
				return err
			}
			if err := s.credentials.Write(ctx, credential); err != nil {
				return err
			}
			if err := s.writer.Events(ctx, iam.AggregateWorkloadCredential, next.ID(), next); err != nil {
				return err
			}
			if err := s.writer.Events(ctx, iam.AggregateWorkloadCredential, credential.ID(), credential); err != nil {
				return err
			}
			renewed = next
			out = &Renewed{CredentialID: next.ID(), CredentialKind: next.Kind(), WorkloadToken: &issued.Secret,
				ExpiresAt: next.NotAfter(), PreviousExpiresAt: previous}
		case iam.CredentialMTLSCertificate:
			expires := now.Add(s.credentialTTL)
			if !caller.CredentialExpiresAt.IsZero() && caller.CredentialExpiresAt.Before(expires) {
				expires = caller.CredentialExpiresAt
			}
			if err := credential.Extend(expires); err != nil {
				return err
			}
			if err := s.credentials.Write(ctx, credential); err != nil {
				return err
			}
			if err := s.writer.Events(ctx, iam.AggregateWorkloadCredential, credential.ID(), credential); err != nil {
				return err
			}
			out = &Renewed{CredentialID: credential.ID(), CredentialKind: credential.Kind(),
				ExpiresAt: credential.NotAfter(), PreviousExpiresAt: previous}
		case iam.CredentialKubernetesServiceAccount:
			if err := credential.Extend(now.Add(s.credentialTTL)); err != nil {
				return err
			}
			if err := s.credentials.Write(ctx, credential); err != nil {
				return err
			}
			if err := s.writer.Events(ctx, iam.AggregateWorkloadCredential, credential.ID(), credential); err != nil {
				return err
			}
			out = &Renewed{CredentialID: credential.ID(), CredentialKind: credential.Kind(),
				ExpiresAt: credential.NotAfter(), PreviousExpiresAt: previous}
		default:
			return delivery.NewErrInvalidInput("this credential kind cannot be renewed")
		}
		return s.auditRecord(ctx, caller.Actor, iam.EventWorkloadCredentialRenewed,
			caller.OrganizationID, renewed.ID(), renewed.Snapshot())
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) Status(ctx context.Context, _ identity.Actor, organizationID, clusterID string) (*RuntimeAgentStatus, error) {
	cluster, err := s.clusters.GetCluster(ctx, organizationID, clusterID)
	if err != nil {
		return nil, err
	}
	out := &RuntimeAgentStatus{
		ClusterID:               cluster.ID(),
		RuntimeAgentPrincipalID: cluster.RuntimeAgentPrincipalID(),
		LastSeenAt:              cluster.LastReportedAt(),
		LastFailure:             cluster.RuntimeAgentLastFailure(),
	}
	capabilities := cluster.RuntimeAgentCapabilities()
	if v, ok := capabilities["agent_version"].(string); ok {
		out.RuntimeAgentVersion = v
	}
	if v, ok := capabilities["kubernetes_version"].(string); ok {
		out.KubernetesVersion = v
	}
	if cluster.RuntimeAgentPrincipalID() == nil {
		out.Status = "unassigned"
		return out, nil
	}
	workload, err := s.workloads.Get(ctx, organizationID, *cluster.RuntimeAgentPrincipalID())
	if err != nil {
		return nil, err
	}
	out.Component = workload.Component()
	enrolledAt := workload.EnrolledAt()
	out.RedeemedAt = &enrolledAt
	// The runtime agent's own last-seen time wins over the Cluster's last heartbeat:
	// the verifier stamps it on every authenticated request (renewals and
	// reports too), so it is the truest sign of contact. The heartbeat is the
	// fallback for a runtime agent that has not been stamped yet.
	if workload.LastSeenAt() != nil {
		out.LastSeenAt = workload.LastSeenAt()
	}
	if workload.Status() != iam.PrincipalActive {
		out.Status = string(workload.Status())
		return out, nil
	}
	credentials, err := s.credentials.ListByPrincipal(ctx, organizationID, workload.ID())
	if err != nil {
		return nil, err
	}
	for i := len(credentials) - 1; i >= 0; i-- {
		c := credentials[i]
		if c.Revoked() {
			continue
		}
		if c.NotAfter() != nil && !clock.Now().Before(*c.NotAfter()) {
			continue
		}
		kind := c.Kind()
		out.CredentialKind = &kind
		out.CredentialExpiresAt = c.NotAfter()
		out.Status = "active"
		return out, nil
	}
	out.Status = "expired"
	return out, nil
}

// revokeSameIdentity revokes the Organization's live credentials that identify
// the same certificate or Kubernetes service account, so re-enrolment can
// register the identity again. Bearer tokens are already unique. An identity
// that already serves another active Cluster is refused instead of revoked:
// silently cutting that Cluster off would leave it naming a runtime agent that can
// no longer authenticate.
func (s *service) revokeSameIdentity(ctx context.Context, organizationID string, enrolling *delivery.Cluster, next *iam.WorkloadCredential) error {
	if next.Kind() == iam.CredentialBearerToken {
		return nil
	}
	previous, err := s.credentials.ListActiveByIdentity(ctx, organizationID, next.Kind(), next.Identifier())
	if err != nil {
		return err
	}
	for _, credential := range previous {
		other, err := s.clusters.GetClusterByRuntimeAgentPrincipalID(ctx, organizationID, credential.PrincipalID())
		switch {
		case err == nil && other.ID() != enrolling.ID():
			return &identityInUseError{clusterSlug: other.Slug()}
		case err != nil && !errors.Is(err, delivery.ErrNotFound):
			return err
		}
		credential.Revoke()
		if err := s.credentials.Write(ctx, credential); err != nil {
			return err
		}
		if err := s.writer.Events(ctx, iam.AggregateWorkloadCredential, credential.ID(), credential); err != nil {
			return err
		}
	}
	return nil
}

// revokeOldRuntimeAgent suspends the Cluster's previous runtime agent and revokes its
// credentials, so only the runtime agent that just enrolled can report.
func (s *service) revokeOldRuntimeAgent(ctx context.Context, organizationID string, cluster *delivery.Cluster) error {
	if cluster.RuntimeAgentPrincipalID() == nil {
		return nil
	}
	return revokePrincipal(ctx, s.principals, s.workloads, s.credentials, s.writer, organizationID, *cluster.RuntimeAgentPrincipalID())
}

func (s *service) events(ctx context.Context, workload *iam.Workload, credential *iam.WorkloadCredential, token *iam.WorkloadEnrollmentToken, cluster *delivery.Cluster) error {
	if err := s.writer.Events(ctx, iam.AggregateWorkload, workload.ID(), workload); err != nil {
		return err
	}
	if err := s.writer.Events(ctx, iam.AggregateWorkloadCredential, credential.ID(), credential); err != nil {
		return err
	}
	if err := s.writer.Events(ctx, iam.AggregateWorkloadEnrollmentToken, token.ID(), token); err != nil {
		return err
	}
	if cluster != nil {
		return s.writer.Events(ctx, delivery.AggregateCluster, cluster.ID(), cluster)
	}
	return nil
}

func (s *service) auditRecord(ctx context.Context, actor identity.Actor, eventType, organizationID, resourceID string, after any) error {
	return s.writer.Audit.Record(ctx, audit.Event{
		Type: eventType, OrganizationID: organizationID, ResourceID: resourceID, Actor: actor, After: after,
	})
}

func ptr[T any](v T) *T { return &v }
