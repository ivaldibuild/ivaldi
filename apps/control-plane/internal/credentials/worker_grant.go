package credentials

import (
	"context"
	"fmt"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
)

// WorkerGrant records access the control plane granted a worker to a Secret
// Store that holds its Worker Pool's keys. Like a SecretStoreGrant, it names
// what was granted and never holds it, and has an audit record rather than an
// event. It is not revoked when the worker is done, and expires.
type WorkerGrant struct {
	aggregate.Root
	state WorkerGrantSnapshot
}

type WorkerGrantSnapshot struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	WorkerPoolID   string     `json:"worker_pool_id"`
	WorkerID       string     `json:"worker_id"`
	StoreID        string     `json:"secret_store_id" gorm:"column:secret_store_id"`
	Mode           AccessMode `json:"mode" enum:"federated,brokered"`
	// TokenID identifies what was granted, never the credential itself.
	TokenID   string    `json:"token_id"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// WorkerGrantRepository stores grants made to workers.
type WorkerGrantRepository interface {
	CreateWorkerGrants(ctx context.Context, grants []*WorkerGrant) error
}

// NewWorkerGrant fills in the grant's ID and when it was made.
func NewWorkerGrant(s WorkerGrantSnapshot) (*WorkerGrant, error) {
	switch {
	case s.OrganizationID == "", s.WorkerPoolID == "", s.WorkerID == "", s.StoreID == "":
		return nil, NewErrInvalidInput("a worker's grant names its organization, worker pool, worker, and secret store")
	case s.Mode != AccessFederated && s.Mode != AccessBrokered:
		return nil, NewErrInvalidInput(fmt.Sprintf("access in %q mode is not granted", s.Mode))
	case s.TokenID == "", s.ExpiresAt.IsZero():
		return nil, NewErrInvalidInput("a grant names what it granted, and expires")
	}
	root, err := aggregate.NewRoot(WorkerGrant{}.Prefix(), nil)
	if err != nil {
		return nil, NewErrInvalidInput(err.Error())
	}
	s.ID, s.CreatedAt = root.ID(), clock.Now()
	return &WorkerGrant{Root: root, state: s}, nil
}

func (WorkerGrant) Prefix() string                   { return "wkg" }
func (g *WorkerGrant) Snapshot() WorkerGrantSnapshot { return g.state }
