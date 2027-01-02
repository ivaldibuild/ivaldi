// Package linkedaccounts lets people connect their accounts at providers,
// such as GitHub, under /v1/me/linked-accounts, and recognizes them by those
// accounts for other capabilities.
package linkedaccounts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/outbox"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/transaction"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// stateName binds sealed state to its purpose, so no other sealed value can
// be replayed as one.
const stateName = "iam/linked-account"

// StatePrefix starts the state of every flow started here. The GitHub App's
// one callback page also finishes installs, and tells the two apart by it.
const StatePrefix = "account."

// StateSealer seals the state a flow carries through the provider.
type StateSealer interface {
	Encode(name string, v any, ttl time.Duration) (string, error)
	Decode(name, value string, v any) error
}

// state is who started a flow, in which Organization, for which provider.
type state struct {
	OrganizationID string                    `json:"o"`
	PrincipalID    string                    `json:"p"`
	Provider       iam.LinkedAccountProvider `json:"k"`
}

type Option func(*options)

type options struct {
	repos     Repositories
	verifiers map[iam.LinkedAccountProvider]vcs.AccountVerifier
	states    StateSealer
	authz     authorization.Authorizer
	writer    change.Writer
}

func WithRepositories(r Repositories) Option {
	return func(o *options) { o.repos = r }
}

// WithVerifier offers a provider. A nil verifier leaves it out, and
// connecting an account there fails with ErrProviderUnsupported.
func WithVerifier(provider iam.LinkedAccountProvider, v vcs.AccountVerifier) Option {
	return func(o *options) {
		if v != nil {
			o.verifiers[provider] = v
		}
	}
}

func WithStateSealer(s StateSealer) Option {
	return func(o *options) { o.states = s }
}

func WithAuthorizer(a authorization.Authorizer) Option {
	return func(o *options) { o.authz = a }
}

// WithTransactor, WithOutboxRecorder, and WithAuditRecorder commit each
// change with its events and audit record.
func WithTransactor(tx transaction.Transactor) Option {
	return func(o *options) { o.writer.Tx = tx }
}
func WithOutboxRecorder(r outbox.Recorder) Option {
	return func(o *options) { o.writer.Outbox = r }
}
func WithAuditRecorder(r audit.Recorder) Option {
	return func(o *options) { o.writer.Audit = r }
}

// NewService returns the LinkedAccountService, which asks the authorizer
// before every operation. Every option but WithVerifier is required.
func NewService(opts ...Option) (iam.LinkedAccountService, error) {
	o := options{verifiers: map[iam.LinkedAccountProvider]vcs.AccountVerifier{}}
	for _, opt := range opts {
		opt(&o)
	}
	err := o.repos.check()
	switch {
	case err != nil:
	case o.states == nil:
		err = errors.New("a StateSealer is required")
	case o.authz == nil:
		err = errors.New("an Authorizer is required")
	default:
		err = o.writer.Check()
	}
	if err != nil {
		return nil, fmt.Errorf("linked account service: %w", err)
	}
	return &authorized{next: &service{options: o}, authz: o.authz}, nil
}

// service carries out the operations once they are authorized, on the
// actor's own links only.
type service struct {
	options
}

func (s *service) ListLinkedAccounts(ctx context.Context, actor identity.Actor, organizationID string) ([]*iam.LinkedAccount, error) {
	return s.repos.LinkedAccounts.ListByPrincipal(ctx, organizationID, actor.PrincipalID)
}

func (s *service) verifier(provider iam.LinkedAccountProvider) (vcs.AccountVerifier, error) {
	v, ok := s.verifiers[provider]
	if !ok {
		return nil, fmt.Errorf("%w: %s", iam.ErrProviderUnsupported, provider)
	}
	return v, nil
}

func (s *service) StartLinkedAccount(_ context.Context, actor identity.Actor, organizationID string, provider iam.LinkedAccountProvider) (*iam.LinkedAccountStart, error) {
	verifier, err := s.verifier(provider)
	if err != nil {
		return nil, err
	}
	sealed, err := s.states.Encode(stateName, state{
		OrganizationID: organizationID, PrincipalID: actor.PrincipalID, Provider: provider,
	}, iam.LinkedAccountTTL)
	if err != nil {
		return nil, fmt.Errorf("seal state: %w", err)
	}
	return &iam.LinkedAccountStart{
		URL:       verifier.VerifyAccountURL(StatePrefix + sealed),
		ExpiresAt: clock.Now().Add(iam.LinkedAccountTTL),
	}, nil
}

// ConnectLinkedAccount checks that the state is the actor's own before it
// spends the code. Otherwise someone could send another person the link they
// started, and have that person's GitHub account connected to themselves.
func (s *service) ConnectLinkedAccount(ctx context.Context, actor identity.Actor, in iam.ConnectLinkedAccountInput) (*iam.LinkedAccount, error) {
	verifier, err := s.verifier(in.Provider)
	if err != nil {
		return nil, err
	}
	var started state
	sealed, ok := strings.CutPrefix(in.State, StatePrefix)
	want := state{OrganizationID: in.OrganizationID, PrincipalID: actor.PrincipalID, Provider: in.Provider}
	if !ok || s.states.Decode(stateName, sealed, &started) != nil || started != want {
		return nil, iam.NewErrInvalidInput("connecting the account expired or was started by someone else; start it again")
	}
	verified, err := verifier.VerifyAccount(ctx, in.Code)
	switch {
	case errors.Is(err, vcs.ErrUnauthorized):
		return nil, iam.NewErrInvalidInput("the provider refused the authorization; start again")
	case err != nil:
		return nil, fmt.Errorf("%w: %w", iam.ErrProviderUnavailable, err)
	}
	link, err := iam.NewLinkedAccount(iam.NewLinkedAccountProps{
		OrganizationID: in.OrganizationID,
		PrincipalID:    actor.PrincipalID,
		Provider:       in.Provider,
		Host:           verified.HostURL,
		ExternalUserID: verified.ExternalID,
		Username:       verified.Username,
	}, nil)
	if err != nil {
		return nil, err
	}
	return s.connect(ctx, actor, link)
}

func (s *service) connect(ctx context.Context, actor identity.Actor, link *iam.LinkedAccount) (*iam.LinkedAccount, error) {
	err := s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		mine, err := s.repos.LinkedAccounts.ListByPrincipal(ctx, link.OrganizationID(), link.PrincipalID())
		if err != nil {
			return err
		}
		for _, l := range mine {
			if l.Provider() != link.Provider() || l.Host() != link.Host() {
				continue
			}
			if l.ExternalUserID() != link.ExternalUserID() {
				return iam.ErrAnotherAccountLinked
			}
			link = l
			return nil
		}
		holders, err := s.repos.holders(ctx, account{
			organizationID: link.OrganizationID(), provider: link.Provider(),
			host: link.Host(), externalUserID: link.ExternalUserID(),
		})
		if err != nil {
			return err
		}
		for _, holder := range holders {
			if holder != link.PrincipalID() {
				return iam.ErrAccountTaken
			}
		}
		if err := s.repos.LinkedAccounts.Write(ctx, link); err != nil {
			return err
		}
		if err := s.writer.Events(ctx, iam.AggregateLinkedAccount, link.ID(), link); err != nil {
			return err
		}
		return s.writer.AuditRecord(ctx, audit.Event{
			Type: iam.EventLinkedAccountConnected, OrganizationID: link.OrganizationID(), ResourceID: link.ID(),
			Actor: actor, After: link.Snapshot(),
		})
	})
	if err != nil {
		return nil, err
	}
	return link, nil
}

func (s *service) DisconnectLinkedAccount(ctx context.Context, actor identity.Actor, organizationID, linkedAccountID string) error {
	return s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		link, err := s.repos.LinkedAccounts.GetForUpdate(ctx, organizationID, linkedAccountID)
		if err != nil {
			return err
		}
		if link.PrincipalID() != actor.PrincipalID {
			return fmt.Errorf("linked account: %w", iam.ErrNotFound)
		}
		link.Disconnect()
		if err := s.repos.LinkedAccounts.Delete(ctx, link); err != nil {
			return err
		}
		if err := s.writer.Events(ctx, iam.AggregateLinkedAccount, link.ID(), link); err != nil {
			return err
		}
		return s.writer.AuditRecord(ctx, audit.Event{
			Type: iam.EventLinkedAccountDisconnected, OrganizationID: organizationID, ResourceID: link.ID(),
			Actor: actor, Before: link.Snapshot(),
		})
	})
}
