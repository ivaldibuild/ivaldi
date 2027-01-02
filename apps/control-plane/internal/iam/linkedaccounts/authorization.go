package linkedaccounts

import (
	"context"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// authorized asks the authorizer before each operation and passes its
// decision to next in the context. Every operation needs linked_account.read
// on the Organization, which every member holds, and next touches only the
// actor's own links. Only a person has any: an agent Session may not say
// which accounts are its delegator's.
type authorized struct {
	next  iam.LinkedAccountService
	authz authorization.Authorizer
}

var _ iam.LinkedAccountService = (*authorized)(nil)

func (a *authorized) require(ctx context.Context, actor identity.Actor, organizationID, action string) (context.Context, error) {
	if !actor.IsUser() {
		return nil, fmt.Errorf("%w: only a user has linked accounts", authorization.ErrDenied)
	}
	d, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, Permission: iam.PermissionLinkedAccountRead, OrganizationID: organizationID,
		ResourceID: organizationID, Action: action,
	})
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

func (a *authorized) ListLinkedAccounts(ctx context.Context, actor identity.Actor, organizationID string) ([]*iam.LinkedAccount, error) {
	ctx, err := a.require(ctx, actor, organizationID, iam.ActionLinkedAccountList)
	if err != nil {
		return nil, err
	}
	return a.next.ListLinkedAccounts(ctx, actor, organizationID)
}

func (a *authorized) StartLinkedAccount(ctx context.Context, actor identity.Actor, organizationID string, provider iam.LinkedAccountProvider) (*iam.LinkedAccountStart, error) {
	ctx, err := a.require(ctx, actor, organizationID, iam.ActionLinkedAccountConnect)
	if err != nil {
		return nil, err
	}
	return a.next.StartLinkedAccount(ctx, actor, organizationID, provider)
}

func (a *authorized) ConnectLinkedAccount(ctx context.Context, actor identity.Actor, in iam.ConnectLinkedAccountInput) (*iam.LinkedAccount, error) {
	ctx, err := a.require(ctx, actor, in.OrganizationID, iam.ActionLinkedAccountConnect)
	if err != nil {
		return nil, err
	}
	return a.next.ConnectLinkedAccount(ctx, actor, in)
}

func (a *authorized) DisconnectLinkedAccount(ctx context.Context, actor identity.Actor, organizationID, linkedAccountID string) error {
	ctx, err := a.require(ctx, actor, organizationID, iam.ActionLinkedAccountDisconnect)
	if err != nil {
		return err
	}
	return a.next.DisconnectLinkedAccount(ctx, actor, organizationID, linkedAccountID)
}
