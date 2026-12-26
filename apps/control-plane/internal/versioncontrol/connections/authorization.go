package connections

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// authorized asks the authorizer before each operation and passes its
// decision to next in the context. It implements the whole interface, so a
// new operation does not compile until it says how it is authorized.
//
// Connections are not IAM resources, so every operation is checked on the
// Organization: connection.read to read, connection.manage to change.
type authorized struct {
	next  versioncontrol.ConnectionService
	authz authorization.Authorizer
}

var _ versioncontrol.ConnectionService = (*authorized)(nil)

func (a *authorized) decide(ctx context.Context, actor identity.Actor, permission, organizationID, action string, proposal any) (context.Context, error) {
	d, err := authorization.Require(ctx, a.authz, authorization.Request{
		Actor: actor, Permission: permission, OrganizationID: organizationID,
		ResourceID: organizationID, Action: action, Proposal: proposal,
	})
	if err != nil {
		return nil, err
	}
	return authorization.WithDecision(ctx, "", d), nil
}

func (a *authorized) read(ctx context.Context, actor identity.Actor, organizationID, action string) error {
	_, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionRead, organizationID, action, nil)
	return err
}

func (a *authorized) CreateConnection(ctx context.Context, actor identity.Actor, in versioncontrol.CreateConnectionInput) (*versioncontrol.Connection, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, in.OrganizationID, versioncontrol.ActionConnectionCreate, in)
	if err != nil {
		return nil, err
	}
	return a.next.CreateConnection(ctx, actor, in)
}

func (a *authorized) GetConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*versioncontrol.Connection, error) {
	if err := a.read(ctx, actor, organizationID, versioncontrol.ActionConnectionRead); err != nil {
		return nil, err
	}
	return a.next.GetConnection(ctx, actor, organizationID, connectionID)
}

func (a *authorized) ListConnections(ctx context.Context, actor identity.Actor, organizationID string, includeArchived bool) ([]*versioncontrol.Connection, error) {
	if err := a.read(ctx, actor, organizationID, versioncontrol.ActionConnectionList); err != nil {
		return nil, err
	}
	return a.next.ListConnections(ctx, actor, organizationID, includeArchived)
}

func (a *authorized) ListRepositories(ctx context.Context, actor identity.Actor, organizationID, connectionID string) ([]versioncontrol.AvailableRepository, error) {
	if err := a.read(ctx, actor, organizationID, versioncontrol.ActionConnectionListRepositories); err != nil {
		return nil, err
	}
	return a.next.ListRepositories(ctx, actor, organizationID, connectionID)
}

func (a *authorized) ArchiveConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*versioncontrol.Connection, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, organizationID, versioncontrol.ActionConnectionArchive, connectionID)
	if err != nil {
		return nil, err
	}
	return a.next.ArchiveConnection(ctx, actor, organizationID, connectionID)
}

func (a *authorized) SuspendConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*versioncontrol.Connection, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, organizationID, versioncontrol.ActionConnectionSuspend, connectionID)
	if err != nil {
		return nil, err
	}
	return a.next.SuspendConnection(ctx, actor, organizationID, connectionID)
}

func (a *authorized) RevokeConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*versioncontrol.Connection, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, organizationID, versioncontrol.ActionConnectionRevoke, connectionID)
	if err != nil {
		return nil, err
	}
	return a.next.RevokeConnection(ctx, actor, organizationID, connectionID)
}

func (a *authorized) ReactivateConnection(ctx context.Context, actor identity.Actor, organizationID, connectionID string) (*versioncontrol.Connection, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, organizationID, versioncontrol.ActionConnectionReactivate, connectionID)
	if err != nil {
		return nil, err
	}
	return a.next.ReactivateConnection(ctx, actor, organizationID, connectionID)
}

func (a *authorized) StartInstallation(ctx context.Context, actor identity.Actor, organizationID string, provider vcs.ProviderKind) (*versioncontrol.InstallationStart, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, organizationID, versioncontrol.ActionConnectionInstall, provider)
	if err != nil {
		return nil, err
	}
	return a.next.StartInstallation(ctx, actor, organizationID, provider)
}

// ListInstallations is part of connecting an account, so it needs the same
// permission as starting to.
func (a *authorized) ListInstallations(ctx context.Context, actor identity.Actor, in versioncontrol.ListInstallationsInput) (*versioncontrol.InstallationChoices, error) {
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, in.OrganizationID, versioncontrol.ActionConnectionInstall, in.Provider)
	if err != nil {
		return nil, err
	}
	return a.next.ListInstallations(ctx, actor, in)
}

// installationProposal is what connecting an installation proposes: never
// the authorization code, state, or proof, which are credentials.
type installationProposal struct {
	Provider       vcs.ProviderKind `json:"provider"`
	InstallationID string           `json:"installation_id"`
}

func (a *authorized) ConnectInstallation(ctx context.Context, actor identity.Actor, in versioncontrol.ConnectInstallationInput) (*versioncontrol.Connection, error) {
	proposal := installationProposal{in.Provider, in.InstallationID}
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, in.OrganizationID, versioncontrol.ActionConnectionCreate, proposal)
	if err != nil {
		return nil, err
	}
	return a.next.ConnectInstallation(ctx, actor, in)
}

func (a *authorized) CompleteInstallation(ctx context.Context, actor identity.Actor, in versioncontrol.CompleteInstallationInput) (*versioncontrol.Connection, error) {
	proposal := installationProposal{in.Provider, in.InstallationID}
	ctx, err := a.decide(ctx, actor, versioncontrol.PermissionConnectionManage, in.OrganizationID, versioncontrol.ActionConnectionCreate, proposal)
	if err != nil {
		return nil, err
	}
	return a.next.CompleteInstallation(ctx, actor, in)
}
