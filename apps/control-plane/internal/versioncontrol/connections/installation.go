package connections

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// installStateName binds sealed install state to its purpose, so no other
// sealed value can be replayed as one.
const installStateName = "versioncontrol/installation"

// installProofName does the same for the installations a person was
// confirmed to have access to.
const installProofName = "versioncontrol/installation-choices"

// installState is what an install flow carries through the provider: who
// started it, for which Organization and provider.
type installState struct {
	OrganizationID string           `json:"o"`
	PrincipalID    string           `json:"p"`
	Provider       vcs.ProviderKind `json:"k"`
}

// installProof is which installations the provider confirmed a person can
// access, bound to them, the Organization, and the provider.
type installProof struct {
	installState
	Installations []vcs.Installation `json:"i"`
}

// boundTo reports whether the actor started this flow, for this Organization
// and provider.
func (st installState) boundTo(actor identity.Actor, organizationID string, provider vcs.ProviderKind) bool {
	return actor.PrincipalID != "" &&
		st.PrincipalID == actor.PrincipalID &&
		st.OrganizationID == organizationID &&
		st.Provider == provider
}

func (s *service) checkState(actor identity.Actor, organizationID string, provider vcs.ProviderKind, sealed string) error {
	var state installState
	if err := s.states.Decode(installStateName, sealed, &state); err != nil || !state.boundTo(actor, organizationID, provider) {
		return versioncontrol.NewErrInvalidInput("the install expired or was started by someone else; start it again")
	}
	return nil
}

func (s *service) installer(provider vcs.ProviderKind) (vcs.Installer, error) {
	installer, ok := s.installers[provider]
	if !ok {
		return nil, fmt.Errorf("%w: %s", versioncontrol.ErrProviderUnsupported, provider)
	}
	return installer, nil
}

func (s *service) StartInstallation(_ context.Context, actor identity.Actor, organizationID string, provider vcs.ProviderKind) (*versioncontrol.InstallationStart, error) {
	installer, err := s.installer(provider)
	if err != nil {
		return nil, err
	}
	if actor.PrincipalID == "" {
		return nil, versioncontrol.NewErrInvalidInput("an install is started by a principal")
	}
	state, err := s.states.Encode(installStateName, installState{
		OrganizationID: organizationID, PrincipalID: actor.PrincipalID, Provider: provider,
	}, versioncontrol.InstallationTTL)
	if err != nil {
		return nil, fmt.Errorf("seal install state: %w", err)
	}
	return &versioncontrol.InstallationStart{
		URL:          installer.InstallURL(state),
		AuthorizeURL: installer.AuthorizeURL(state),
		ExpiresAt:    clock.Now().Add(versioncontrol.InstallationTTL),
	}, nil
}

// CompleteInstallation checks that the state is the actor's own, for this
// Organization, so no one can complete another person's install. Then the
// provider confirms the actor can access the installation, so no one can
// claim an installation by its ID.
func (s *service) CompleteInstallation(ctx context.Context, actor identity.Actor, in versioncontrol.CompleteInstallationInput) (*versioncontrol.Connection, error) {
	installer, err := s.installer(in.Provider)
	if err != nil {
		return nil, err
	}
	if err := s.checkState(actor, in.OrganizationID, in.Provider, in.State); err != nil {
		return nil, err
	}
	installation, err := installer.VerifyInstallation(ctx, in.Code, in.InstallationID)
	if err != nil {
		return nil, translateInstallError(err, "the provider did not confirm that you can access installation "+in.InstallationID)
	}
	return s.connectInstallation(ctx, actor, in.OrganizationID, installation)
}

// ListInstallations checks that the state is the actor's own before it spends
// the code, then seals what the provider confirmed so the actor can choose.
func (s *service) ListInstallations(ctx context.Context, actor identity.Actor, in versioncontrol.ListInstallationsInput) (*versioncontrol.InstallationChoices, error) {
	installer, err := s.installer(in.Provider)
	if err != nil {
		return nil, err
	}
	if err := s.checkState(actor, in.OrganizationID, in.Provider, in.State); err != nil {
		return nil, err
	}
	installations, err := installer.Installations(ctx, in.Code)
	if err != nil {
		return nil, translateInstallError(err, "the provider refused the authorization; start again")
	}
	choices := make([]versioncontrol.InstallationChoice, 0, len(installations))
	for _, installation := range installations {
		connected, err := s.installationConnected(ctx, installation)
		if err != nil {
			return nil, err
		}
		choices = append(choices, versioncontrol.InstallationChoice{Installation: installation, Connected: connected})
	}
	proof, err := s.states.Encode(installProofName, installProof{
		installState: installState{
			OrganizationID: in.OrganizationID,
			PrincipalID:    actor.PrincipalID,
			Provider:       in.Provider,
		},
		Installations: installations,
	}, versioncontrol.InstallationChoiceTTL)
	if err != nil {
		return nil, fmt.Errorf("seal installation choices: %w", err)
	}
	return &versioncontrol.InstallationChoices{
		Installations: choices,
		Proof:         proof,
		ExpiresAt:     clock.Now().Add(versioncontrol.InstallationChoiceTTL),
	}, nil
}

func (s *service) installationConnected(ctx context.Context, installation vcs.Installation) (bool, error) {
	routeKey := vcs.ProviderKey(installation.Provider, installation.HostURL, installation.InstallationID)
	_, err := s.connections.GetConnectionByWebhookRouteKey(ctx, routeKey)
	if errors.Is(err, versioncontrol.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find the installation's connection: %w", err)
	}
	return true, nil
}

// ConnectInstallation connects only an installation in the actor's own proof,
// so naming another installation's ID gets nowhere.
func (s *service) ConnectInstallation(ctx context.Context, actor identity.Actor, in versioncontrol.ConnectInstallationInput) (*versioncontrol.Connection, error) {
	var proof installProof
	if err := s.states.Decode(installProofName, in.Proof, &proof); err != nil || !proof.boundTo(actor, in.OrganizationID, in.Provider) {
		return nil, versioncontrol.NewErrInvalidInput("the choice expired or was someone else's; start again")
	}
	for _, installation := range proof.Installations {
		if installation.InstallationID == in.InstallationID {
			return s.connectInstallation(ctx, actor, in.OrganizationID, installation)
		}
	}
	return nil, versioncontrol.NewErrInvalidInput("the provider did not confirm that you can access installation " + in.InstallationID)
}

func (s *service) connectInstallation(ctx context.Context, actor identity.Actor, organizationID string, installation vcs.Installation) (*versioncontrol.Connection, error) {
	c, err := versioncontrol.NewInstalledConnection(organizationID, &actor.PrincipalID, installation)
	if err != nil {
		return nil, err
	}
	if err := s.create(ctx, actor, c); err != nil {
		return nil, err
	}
	return c, nil
}

// translateInstallError turns a provider error into a domain one; refused is
// what to tell a person the provider turned down.
func translateInstallError(err error, refused string) error {
	switch {
	case errors.Is(err, vcs.ErrUnauthorized):
		return versioncontrol.NewErrInvalidInput(refused)
	case errors.Is(err, vcs.ErrUnsupportedProvider):
		return fmt.Errorf("%w: %w", versioncontrol.ErrProviderUnsupported, err)
	default:
		return fmt.Errorf("%w: %w", versioncontrol.ErrProviderUnavailable, err)
	}
}
