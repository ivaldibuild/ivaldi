package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

const (
	orgID      = "org_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	otherOrgID = "org_01ARZ3NDEKTSV4RRFFQ69G5FAW"
)

var (
	ada   = identity.Actor{PrincipalID: "prn_01ARZ3NDEKTSV4RRFFQ69G5FAV", Kind: identity.ActorUser}
	grace = identity.Actor{PrincipalID: "prn_01ARZ3NDEKTSV4RRFFQ69G5FAW", Kind: identity.ActorUser}
)

type allow struct{}

func (allow) Authorize(context.Context, authorization.Request) (authorization.Decision, error) {
	return authorization.Decision{ID: "dcn_test", Outcome: authorization.OutcomeAllow}, nil
}

type writer struct{}

func (writer) WithinTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }
func (writer) Record(context.Context, ...events.Envelope) error                   { return nil }

type auditor struct{}

func (auditor) Record(context.Context, audit.Event) error { return nil }

type connectionStore struct {
	created []*versioncontrol.Connection
	// connected are the webhook route keys that already have a Connection.
	connected map[string]bool
}

func (s *connectionStore) CreateConnection(_ context.Context, c *versioncontrol.Connection) error {
	s.created = append(s.created, c)
	return nil
}
func (s *connectionStore) GetConnection(context.Context, string, string) (*versioncontrol.Connection, error) {
	return nil, versioncontrol.ErrNotFound
}
func (s *connectionStore) GetConnectionForUpdate(context.Context, string, string) (*versioncontrol.Connection, error) {
	return nil, versioncontrol.ErrNotFound
}
func (s *connectionStore) GetConnectionByWebhookRouteKey(_ context.Context, routeKey string) (*versioncontrol.Connection, error) {
	if s.connected[routeKey] {
		return &versioncontrol.Connection{}, nil
	}
	return nil, versioncontrol.ErrNotFound
}
func (s *connectionStore) GetConnectionByWebhookRouteKeyForUpdate(context.Context, string) (*versioncontrol.Connection, error) {
	return nil, versioncontrol.ErrNotFound
}
func (s *connectionStore) ListConnections(context.Context, string, bool) ([]*versioncontrol.Connection, error) {
	return nil, nil
}
func (s *connectionStore) UpdateConnection(context.Context, *versioncontrol.Connection) error {
	return nil
}

// sealer keeps sealed values in memory, standing in for IAM's codec.
type sealer struct {
	values map[string][]byte
}

func (s *sealer) Encode(name string, v any, _ time.Duration) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	token := fmt.Sprintf("%s#%d", name, len(s.values))
	s.values[token] = b
	return token, nil
}

func (s *sealer) Decode(name, value string, v any) error {
	b, ok := s.values[value]
	if !ok || !strings.HasPrefix(value, name+"#") {
		return errors.New("invalid state")
	}
	return json.Unmarshal(b, v)
}

// installer confirms only the installations its person can access.
type installer struct {
	accessible map[string]string
	// access is what the person is to each installation's account; owner
	// when it says nothing.
	access   map[string]vcs.Access
	verified int
}

func (i *installer) accessTo(installationID string) vcs.Access {
	if access, ok := i.access[installationID]; ok {
		return access
	}
	return vcs.AccessOwner
}

func (i *installer) InstallURL(state string) string {
	return "https://github.com/apps/ivaldi/installations/new?state=" + state
}

func (i *installer) AuthorizeURL(state string) string {
	return "https://github.com/login/oauth/authorize?state=" + state
}

func (i *installer) Installations(_ context.Context, code string) ([]vcs.Installation, error) {
	i.verified++
	if code != "good-code" {
		return nil, vcs.ErrUnauthorized
	}
	var out []vcs.Installation
	for _, id := range slices.Sorted(maps.Keys(i.accessible)) {
		out = append(out, vcs.Installation{
			Provider: vcs.ProviderGitHub, HostURL: "https://github.com", InstallationID: id, AccountName: i.accessible[id], Access: i.accessTo(id),
		})
	}
	return out, nil
}

func (i *installer) VerifyInstallation(_ context.Context, code, installationID string) (vcs.Installation, error) {
	i.verified++
	account, ok := i.accessible[installationID]
	if code != "good-code" || !ok {
		return vcs.Installation{}, vcs.ErrUnauthorized
	}
	return vcs.Installation{
		Provider: vcs.ProviderGitHub, HostURL: "https://github.com", InstallationID: installationID, AccountName: account, Access: i.accessTo(installationID),
	}, nil
}

func newService(t *testing.T, store *connectionStore, inst *installer) versioncontrol.ConnectionService {
	t.Helper()
	service, err := NewConnectionService(
		WithConnectionRepo(store),
		WithInstaller(vcs.ProviderGitHub, inst),
		WithStateSealer(&sealer{values: map[string][]byte{}}),
		WithConnectedRepositories(connectedKeys(nil)),
		WithAuthorizer(allow{}),
		WithTransactor(writer{}),
		WithOutboxRecorder(writer{}),
		WithAuditRecorder(auditor{}),
	)
	require.NoError(t, err)
	return service
}

func stateOf(t *testing.T, start *versioncontrol.InstallationStart) string {
	t.Helper()
	const prefix = "https://github.com/apps/ivaldi/installations/new?state="
	require.Contains(t, start.URL, prefix)
	return start.URL[len(prefix):]
}

func TestCompleteInstallationConnectsAVerifiedInstallation(t *testing.T) {
	store := &connectionStore{}
	service := newService(t, store, &installer{accessible: map[string]string{"42": "acme"}})
	ctx := context.Background()

	start, err := service.StartInstallation(ctx, ada, orgID, vcs.ProviderGitHub)
	require.NoError(t, err)
	c, err := service.CompleteInstallation(ctx, ada, versioncontrol.CompleteInstallationInput{
		OrganizationID: orgID, Provider: vcs.ProviderGitHub, State: stateOf(t, start), Code: "good-code", InstallationID: "42",
	})
	require.NoError(t, err)

	assert.Len(t, store.created, 1)
	assert.Equal(t, "42", c.ExternalAccountID())
	assert.Equal(t, "acme", *c.ExternalAccountName(), "the account name comes from the provider")
	assert.Equal(t, versioncontrol.AuthKindAppInstallation, c.AuthKind())
	assert.Equal(t, "github:github.com:42", *c.WebhookRouteKey(), "the route key keeps the installation to one Organization")
}

func TestCompleteInstallationRefusesWhatThePersonCannotProve(t *testing.T) {
	ctx := context.Background()
	inst := &installer{accessible: map[string]string{"42": "acme"}}
	store := &connectionStore{}
	service := newService(t, store, inst)
	start, err := service.StartInstallation(ctx, ada, orgID, vcs.ProviderGitHub)
	require.NoError(t, err)
	state := stateOf(t, start)

	for name, tc := range map[string]struct {
		actor identity.Actor
		in    versioncontrol.CompleteInstallationInput
	}{
		"someone else's install": {grace, versioncontrol.CompleteInstallationInput{
			OrganizationID: orgID, Provider: vcs.ProviderGitHub, State: state, Code: "good-code", InstallationID: "42",
		}},
		"another Organization": {ada, versioncontrol.CompleteInstallationInput{
			OrganizationID: otherOrgID, Provider: vcs.ProviderGitHub, State: state, Code: "good-code", InstallationID: "42",
		}},
		"a forged state": {ada, versioncontrol.CompleteInstallationInput{
			OrganizationID: orgID, Provider: vcs.ProviderGitHub, State: "forged", Code: "good-code", InstallationID: "42",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := service.CompleteInstallation(ctx, tc.actor, tc.in)
			assert.ErrorIs(t, err, versioncontrol.ErrInvalid)
		})
	}
	assert.Zero(t, inst.verified, "the provider is not asked about a state that is not the caller's")

	t.Run("an installation the person cannot access", func(t *testing.T) {
		_, err := service.CompleteInstallation(ctx, ada, versioncontrol.CompleteInstallationInput{
			OrganizationID: orgID, Provider: vcs.ProviderGitHub, State: state, Code: "good-code", InstallationID: "43",
		})
		assert.ErrorIs(t, err, versioncontrol.ErrInvalid)
	})
	assert.Empty(t, store.created)
}

func TestConnectingAnAppThatIsAlreadyInstalled(t *testing.T) {
	ctx := context.Background()
	inst := &installer{accessible: map[string]string{"42": "acme", "44": "northwind"}}
	store := &connectionStore{connected: map[string]bool{"github:github.com:44": true}}
	service := newService(t, store, inst)
	start, err := service.StartInstallation(ctx, ada, orgID, vcs.ProviderGitHub)
	require.NoError(t, err)
	state := stateOf(t, start)
	assert.Equal(t, "https://github.com/login/oauth/authorize?state="+state, start.AuthorizeURL)

	list := versioncontrol.ListInstallationsInput{
		OrganizationID: orgID,
		Provider:       vcs.ProviderGitHub,
		State:          state,
		Code:           "good-code",
	}
	_, err = service.ListInstallations(ctx, grace, list)
	assert.ErrorIs(t, err, versioncontrol.ErrInvalid, "the state is someone else's")
	assert.Zero(t, inst.verified, "the provider is not asked about a state that is not the caller's")

	refused := list
	refused.Code = "stolen-code"
	_, err = service.ListInstallations(ctx, ada, refused)
	assert.ErrorIs(t, err, versioncontrol.ErrInvalid, "the provider refused the code")

	choices, err := service.ListInstallations(ctx, ada, list)
	require.NoError(t, err)
	require.Len(t, choices.Installations, 2)
	assert.Equal(t, "acme", choices.Installations[0].Installation.AccountName)
	assert.False(t, choices.Installations[0].Connected)
	assert.True(t, choices.Installations[1].Connected, "northwind already has a Connection")

	choose := versioncontrol.ConnectInstallationInput{
		OrganizationID: orgID,
		Provider:       vcs.ProviderGitHub,
		Proof:          choices.Proof,
		InstallationID: "42",
	}
	for name, tc := range map[string]struct {
		actor  identity.Actor
		change func(*versioncontrol.ConnectInstallationInput)
	}{
		"someone else's proof":                   {grace, func(*versioncontrol.ConnectInstallationInput) {}},
		"another Organization":                   {ada, func(in *versioncontrol.ConnectInstallationInput) { in.OrganizationID = otherOrgID }},
		"an installation that was not listed":    {ada, func(in *versioncontrol.ConnectInstallationInput) { in.InstallationID = "43" }},
		"the install state instead of the proof": {ada, func(in *versioncontrol.ConnectInstallationInput) { in.Proof = state }},
	} {
		t.Run(name, func(t *testing.T) {
			in := choose
			tc.change(&in)
			_, err := service.ConnectInstallation(ctx, tc.actor, in)
			assert.ErrorIs(t, err, versioncontrol.ErrInvalid)
		})
	}
	assert.Empty(t, store.created)

	c, err := service.ConnectInstallation(ctx, ada, choose)
	require.NoError(t, err)
	assert.Len(t, store.created, 1)
	assert.Equal(t, "42", c.ExternalAccountID())
	assert.Equal(t, "acme", *c.ExternalAccountName())
	assert.Equal(t, "github:github.com:42", *c.WebhookRouteKey())
}

func TestOnlyAnOwnerConnectsAnAccount(t *testing.T) {
	ctx := context.Background()
	for _, access := range []vcs.Access{vcs.AccessMember, vcs.AccessUnverified, ""} {
		t.Run("access "+string(access), func(t *testing.T) {
			store := &connectionStore{}
			service := newService(t, store, &installer{
				accessible: map[string]string{"42": "acme"},
				access:     map[string]vcs.Access{"42": access},
			})
			start, err := service.StartInstallation(ctx, ada, orgID, vcs.ProviderGitHub)
			require.NoError(t, err)
			state := stateOf(t, start)

			_, err = service.CompleteInstallation(ctx, ada, versioncontrol.CompleteInstallationInput{
				OrganizationID: orgID,
				Provider:       vcs.ProviderGitHub,
				State:          state,
				Code:           "good-code",
				InstallationID: "42",
			})
			assert.ErrorIs(t, err, versioncontrol.ErrInvalid, "after an install")

			choices, err := service.ListInstallations(ctx, ada, versioncontrol.ListInstallationsInput{
				OrganizationID: orgID,
				Provider:       vcs.ProviderGitHub,
				State:          state,
				Code:           "good-code",
			})
			require.NoError(t, err)
			_, err = service.ConnectInstallation(ctx, ada, versioncontrol.ConnectInstallationInput{
				OrganizationID: orgID,
				Provider:       vcs.ProviderGitHub,
				Proof:          choices.Proof,
				InstallationID: "42",
			})
			assert.ErrorIs(t, err, versioncontrol.ErrInvalid, "after choosing it")
			assert.Empty(t, store.created)
		})
	}
}

func TestCreateConnectionRefusesAnAppInstallation(t *testing.T) {
	store := &connectionStore{}
	service := newService(t, store, &installer{})
	_, err := service.CreateConnection(context.Background(), ada, versioncontrol.CreateConnectionInput{
		OrganizationID: orgID, Provider: vcs.ProviderGitHub, HostURL: "https://github.com",
		AuthKind: versioncontrol.AuthKindAppInstallation, ExternalAccountID: "42", LookupFrom: vcs.LookupFromControlPlane,
	})
	assert.ErrorIs(t, err, versioncontrol.ErrInvalid)
	assert.Empty(t, store.created)
}
