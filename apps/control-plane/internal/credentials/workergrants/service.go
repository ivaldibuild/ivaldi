package workergrants

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials/federation"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/delivery"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/secretstore"
	"github.com/ivaldibuild/ivaldi/pkg/transaction"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Workers says which worker a caller is. runner/inbox provides it.
type Workers interface {
	// Worker returns runner.ErrNotWorker for a caller that is not an active
	// worker.
	Worker(ctx context.Context, caller identity.Caller) (*iam.Workload, error)
}

// PoolKeys lists a pool's keys without authorizing. runner's repository
// provides it.
type PoolKeys interface {
	ListWorkerPoolKeys(ctx context.Context, organizationID, poolID string) ([]*runner.WorkerPoolKey, error)
}

// Service grants a worker access to its pool's keys.
type Service interface {
	Grant(ctx context.Context, caller identity.Caller) (workerapi.PoolKeys, error)
}

// Deps are the service's dependencies. Without an Issuer no federated store is
// granted, and without a Broker and a Keeper no brokered one is.
type Deps struct {
	Workers Workers
	Keys    PoolKeys
	Stores  delivery.SecretStores
	// Brokered loads the stores that credentials are minted for.
	Brokered credentials.SecretStoreRepository
	Grants   credentials.WorkerGrantRepository
	Issuer   federation.Issuer
	Broker   credentials.Broker
	Keeper   credentials.CredentialKeeper
	Tx       transaction.Transactor
	Audit    audit.Recorder
}

func NewService(d Deps) (Service, error) {
	if d.Workers == nil || d.Keys == nil || d.Stores == nil || d.Brokered == nil || d.Grants == nil || d.Tx == nil || d.Audit == nil {
		return nil, errors.New("worker grants: workers, keys, stores, grants, a transactor and an audit recorder are required")
	}
	return &service{d}, nil
}

type service struct{ Deps }

// storeGrant is what one store answered. An expected refusal is part of the
// store's answer; err is not the store's.
type storeGrant struct {
	store  workerapi.PoolKeyStore
	record *credentials.WorkerGrant   // nil when refused
	minted *credentials.RevokeRequest // nil unless something was minted
	err    error
}

// Grant grants each store on its own: one that is archived or down must not
// keep a worker from the keys in the others. They are asked at the same time,
// because the worker waits for all of them.
func (s *service) Grant(ctx context.Context, caller identity.Caller) (workerapi.PoolKeys, error) {
	worker, err := s.Workers.Worker(ctx, caller)
	if err != nil {
		return workerapi.PoolKeys{}, err
	}
	keys, err := s.Keys.ListWorkerPoolKeys(ctx, caller.OrganizationID, worker.Pool())
	if err != nil {
		return workerapi.PoolKeys{}, err
	}
	out := workerapi.PoolKeys{Revision: runner.KeysRevision(keys)}
	var storeIDs []string
	paths := map[string][]string{}
	for _, k := range keys {
		at := k.Location()
		out.Keys = append(out.Keys, workerapi.PoolKey{
			Purpose: k.Purpose(),
			Name:    k.Name(),
			StoreID: at.SecretStoreID,
			Path:    at.Path,
			Field:   at.Field,
			Version: at.Version,
			BaseURL: at.BaseURL,
			Header:  at.Header,
		})
		if paths[at.SecretStoreID] == nil {
			storeIDs = append(storeIDs, at.SecretStoreID)
		}
		paths[at.SecretStoreID] = append(paths[at.SecretStoreID], at.Path)
	}
	refs, err := s.Stores.LookupSecretStores(ctx, caller.OrganizationID, storeIDs)
	if err != nil {
		return workerapi.PoolKeys{}, err
	}

	granted := make([]storeGrant, len(storeIDs))
	var asking sync.WaitGroup
	for i, id := range storeIDs {
		asking.Go(func() { granted[i] = s.grantStore(ctx, worker, id, refs, paths[id]) })
	}
	asking.Wait()

	var records []*credentials.WorkerGrant
	var minted []credentials.RevokeRequest
	for _, g := range granted {
		err = errors.Join(err, g.err)
		out.Stores = append(out.Stores, g.store)
		if g.record != nil {
			records = append(records, g.record)
		}
		if g.minted != nil {
			minted = append(minted, *g.minted)
		}
	}
	if err == nil {
		err = s.record(ctx, caller, records)
	}
	if err != nil {
		// Nothing granted is answered, so nothing minted may outlive it.
		s.revoke(ctx, minted)
		return workerapi.PoolKeys{}, err
	}
	return out, nil
}

func (s *service) grantStore(ctx context.Context, worker *iam.Workload, storeID string, refs map[string]delivery.SecretStoreRef, paths []string) (out storeGrant) {
	ref, ok := refs[storeID]
	out.store.Settings = ref.Settings
	if !ok {
		out.store.Settings = secretstore.StoreSettings{ID: storeID}
		out.store.Refused = runner.ErrStoreNotFound.Error()
		return out
	}
	if out.store.Refused = unusable(ref); out.store.Refused != "" {
		return out
	}

	grant := credentials.WorkerGrantSnapshot{
		OrganizationID: worker.OrganizationID(),
		WorkerPoolID:   worker.Pool(),
		WorkerID:       worker.ID(),
		StoreID:        storeID,
		Mode:           credentials.AccessMode(ref.Settings.Access.Mode),
	}
	switch grant.Mode {
	case credentials.AccessFederated:
		token, err := s.Issuer.IssueForWorker(federation.WorkerGrant{
			OrganizationID: grant.OrganizationID,
			WorkspaceID:    ref.WorkspaceID,
			WorkerPoolID:   grant.WorkerPoolID,
			WorkerID:       grant.WorkerID,
			StoreID:        storeID,
		})
		if err != nil {
			out.err = err
			return out
		}
		out.store.JWT = token.Value
		grant.TokenID, grant.ExpiresAt = token.ID, token.ExpiresAt
	case credentials.AccessBrokered:
		minted, revoke, err := s.mint(ctx, grant, paths)
		switch {
		case errors.Is(err, credentials.ErrStoreRefused),
			errors.Is(err, credentials.ErrStoreUnavailable),
			errors.Is(err, credentials.ErrNoCredential):
			out.store.Refused = err.Error()
			out.store.Transient = errors.Is(err, credentials.ErrStoreUnavailable)
			return out
		case err != nil:
			out.err = err
			return out
		}
		out.minted = &revoke
		credential := workerapi.StoreCredential(minted.Credential)
		out.store.Credential = &credential
		grant.TokenID, grant.ExpiresAt = minted.ProviderID, minted.ExpiresAt
	}
	out.store.ExpiresAt = &grant.ExpiresAt
	out.record, out.err = credentials.NewWorkerGrant(grant)
	return out
}

func (s *service) mint(ctx context.Context, grant credentials.WorkerGrantSnapshot, paths []string) (credentials.Minted, credentials.RevokeRequest, error) {
	stores, err := s.Brokered.GetSecretStores(ctx, grant.OrganizationID, []string{grant.StoreID})
	if err != nil {
		return credentials.Minted{}, credentials.RevokeRequest{}, err
	}
	if len(stores) == 0 {
		return credentials.Minted{}, credentials.RevokeRequest{}, fmt.Errorf("%w: secret store %s", credentials.ErrNotFound, grant.StoreID)
	}
	reader := credentials.Reader{Kind: credentials.ReaderWorker, ID: grant.WorkerID}
	return credentials.Mint(ctx, s.Broker, s.Keeper, stores[0], reader, paths)
}

// revoke revokes what a failed call minted, where the store can. A failure is
// left to the credential's expiry: the worker was given nothing.
func (s *service) revoke(ctx context.Context, minted []credentials.RevokeRequest) {
	for _, r := range minted {
		_, _ = s.Broker.Revoke(context.WithoutCancel(ctx), r)
	}
}

func (s *service) record(ctx context.Context, caller identity.Caller, records []*credentials.WorkerGrant) error {
	if len(records) == 0 {
		return nil
	}
	// The worker is authenticated by its workload credential, not a grant of
	// IAM's, but each record still carries the decision that allowed it.
	ctx = authorization.WithDecision(ctx, "", authorization.Decision{
		ID:      authorization.NewDecisionID(),
		Outcome: authorization.OutcomeAllow,
		Reason:  "an active worker asked for the secret stores that hold its worker pool's keys",
	})
	w := change.Writer{Tx: s.Tx, Audit: s.Audit}
	return s.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.Grants.CreateWorkerGrants(ctx, records); err != nil {
			return fmt.Errorf("record worker grants: %w", err)
		}
		for _, r := range records {
			granted := r.Snapshot()
			err := w.AuditRecord(ctx, audit.Event{
				Type:           credentials.EventSecretStoreAccessGranted,
				OrganizationID: granted.OrganizationID,
				ResourceID:     granted.WorkerPoolID,
				Actor:          caller.Actor,
				After:          granted,
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}
