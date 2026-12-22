// Package enrollment issues and redeems single-use tokens for runtime agents
// and workers, and renews their IAM workload credentials.
package enrollment

import (
	"context"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// CredentialMethod is how an enrolled workload authenticates.
type CredentialMethod string

const (
	MethodBearer     CredentialMethod = "bearer"
	MethodMTLS       CredentialMethod = "mtls"
	MethodKubernetes CredentialMethod = "kubernetes"
)

func (m CredentialMethod) Kind() iam.WorkloadCredentialKind {
	switch m {
	case MethodMTLS:
		return iam.CredentialMTLSCertificate
	case MethodKubernetes:
		return iam.CredentialKubernetesServiceAccount
	default:
		return iam.CredentialBearerToken
	}
}

func (m CredentialMethod) Valid() bool {
	switch m {
	case MethodBearer, MethodMTLS, MethodKubernetes:
		return true
	}
	return false
}

// CreateInput asks for a Cluster enrolment token.
type CreateInput struct {
	OrganizationID string
	ClusterID      string
	Method         CredentialMethod
}

// IssuedEnrolment is a new single-use enrolment token, and how to install
// the runtime agent that redeems it.
type IssuedEnrolment struct {
	ClusterID string           `json:"cluster_id"`
	Method    CredentialMethod `json:"method"`
	Token     string           `json:"token"`
	Pool      string           `json:"pool"`
	ExpiresAt time.Time        `json:"expires_at"`
	Install   InstallDetails   `json:"install"`
}

// InstallDetails is what the onboarding guide shows to connect a cluster. It
// names the control plane and the runtime agent chart, and the credential methods
// this control plane accepts.
type InstallDetails struct {
	ServerURL       string   `json:"server_url"`
	Chart           string   `json:"chart"`
	ChartVersion    string   `json:"chart_version"`
	CredentialKinds []string `json:"credential_kinds" enum:"bearer,mtls,kubernetes"`
}

// RedeemInput exchanges an enrolment token for a workload credential.
type RedeemInput struct {
	Token                 string
	Method                CredentialMethod
	KubernetesToken       string
	ClientCertificateFP   string
	ClientCertificateEnds time.Time
}

// Redeemed is the credential a workload got at enrolment. It names the
// Cluster and Organization so the runtime agent can keep them in its state Secret.
type Redeemed struct {
	ClusterID string `json:"cluster_id"`
	CredentialDetails
}

type IssuedWorkerEnrolment struct {
	WorkerPoolID string           `json:"worker_pool_id"`
	Method       CredentialMethod `json:"method"`
	Token        string           `json:"token"`
	ExpiresAt    time.Time        `json:"expires_at"`
}

type WorkerRedeemed struct {
	WorkerPoolID string `json:"worker_pool_id"`
	CredentialDetails
}

type CredentialDetails struct {
	OrganizationID      string                     `json:"organization_id"`
	WorkloadPrincipalID string                     `json:"workload_principal_id"`
	CredentialID        string                     `json:"credential_id"`
	CredentialKind      iam.WorkloadCredentialKind `json:"credential_kind"`
	WorkloadToken       *string                    `json:"workload_token,omitempty"`
	ExpiresAt           *time.Time                 `json:"expires_at"`
}

// Renewed is the renewed credential, with a new token only for bearer.
type Renewed struct {
	CredentialID      string                     `json:"credential_id"`
	CredentialKind    iam.WorkloadCredentialKind `json:"credential_kind"`
	WorkloadToken     *string                    `json:"workload_token,omitempty"`
	ExpiresAt         *time.Time                 `json:"expires_at"`
	PreviousExpiresAt *time.Time                 `json:"previous_expires_at"`
}

// RuntimeAgentStatus describes the runtime agent enrolled for a Cluster.
type RuntimeAgentStatus struct {
	ClusterID               string                      `json:"cluster_id"`
	RuntimeAgentPrincipalID *string                     `json:"runtime_agent_principal_id"`
	Component               iam.WorkloadComponent       `json:"component"`
	CredentialKind          *iam.WorkloadCredentialKind `json:"credential_kind"`
	CredentialExpiresAt     *time.Time                  `json:"credential_expires_at"`
	Status                  string                      `json:"status"`
	LastSeenAt              *time.Time                  `json:"last_seen_at"`
	RedeemedAt              *time.Time                  `json:"redeemed_at"`
	RuntimeAgentVersion     string                      `json:"runtime_agent_version,omitempty"`
	KubernetesVersion       string                      `json:"kubernetes_version,omitempty"`
	// LastFailure is the last refused enrolment for the Cluster, so the
	// person enrolling can see why without reading server logs.
	LastFailure *delivery.RuntimeAgentFailure `json:"last_failure,omitempty"`
}

// Clusters is the delivery capability's Cluster repository, narrowed to what
// enrolment needs. A Cluster's runtime agent is the only thing enrolment assigns.
type Clusters interface {
	GetCluster(ctx context.Context, organizationID, clusterID string) (*delivery.Cluster, error)
	GetClusterForUpdate(ctx context.Context, organizationID, clusterID string) (*delivery.Cluster, error)
	GetClusterByRuntimeAgentPrincipalID(ctx context.Context, organizationID, principalID string) (*delivery.Cluster, error)
	UpdateCluster(ctx context.Context, c *delivery.Cluster) error
}

type WorkerPools interface {
	GetWorkerPoolForUpdate(ctx context.Context, organizationID, poolID string) (*runner.WorkerPool, error)
}

// Service manages workload enrolment and credential renewal.
type Service interface {
	CreateWorker(ctx context.Context, actor identity.Actor, organizationID, poolID string) (*IssuedWorkerEnrolment, error)
	RedeemWorker(ctx context.Context, token string) (*WorkerRedeemed, error)
	RenewWorker(ctx context.Context, caller identity.Caller) (*Renewed, error)
	Create(ctx context.Context, actor identity.Actor, in CreateInput) (*IssuedEnrolment, error)
	Redeem(ctx context.Context, in RedeemInput) (*Redeemed, error)
	Renew(ctx context.Context, caller identity.Caller) (*Renewed, error)
	Status(ctx context.Context, actor identity.Actor, organizationID, clusterID string) (*RuntimeAgentStatus, error)
}
