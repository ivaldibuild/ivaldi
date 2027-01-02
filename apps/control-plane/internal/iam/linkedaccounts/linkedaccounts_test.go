package linkedaccounts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/hasher/hashertest"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/authhttp/session"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/migrations"
	iampg "github.com/ivaldibuild/ivaldi-control-plane/internal/iam/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/signin"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/database/databasetest"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

var ctx = context.Background()

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// gitHub is a provider where each authorization code is the numeric ID of
// the account that authorized; any other code is refused.
type gitHub struct{ host string }

func (g gitHub) VerifyAccountURL(state string) string { return "https://gh.test/?state=" + state }

func (g gitHub) VerifyAccount(_ context.Context, code string) (vcs.Account, error) {
	if code == "" || strings.Trim(code, "0123456789") != "" {
		return vcs.Account{}, vcs.ErrUnauthorized
	}
	return vcs.Account{Provider: vcs.ProviderGitHub, HostURL: g.host, ExternalID: code, Username: "user-" + code}, nil
}

type allow struct{}

func (allow) Authorize(_ context.Context, req authorization.Request) (authorization.Decision, error) {
	return authorization.Decision{ID: "dec-" + req.Action, Outcome: authorization.OutcomeAllow}, nil
}

type auditLog struct{ records *[]audit.Event }

func (a auditLog) Record(_ context.Context, e audit.Event) error {
	*a.records = append(*a.records, e)
	return nil
}

type outboxLog struct{ names *[]string }

func (o outboxLog) Record(_ context.Context, envs ...events.Envelope) error {
	for _, e := range envs {
		*o.names = append(*o.names, e.Type)
	}
	return nil
}

// world is the Acme Organization in a real database, with Ada and Grace.
type world struct {
	db         *gorm.DB
	repos      Repositories
	svc        iam.LinkedAccountService
	lookup     iam.LinkedAccountLookup
	org        string
	ada, grace *iam.User
	audit      []audit.Event
	events     []string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	db := databasetest.New(t, migrations.FS)
	w := &world{db: db, repos: Repositories{
		LinkedAccounts:     iampg.NewLinkedAccountRepository(db),
		AccountIdentities:  iampg.NewAccountIdentityRepository(db),
		ExternalIdentities: iampg.NewExternalIdentityRepository(db),
		IdentityProviders:  iampg.NewIdentityProviderRepository(db),
		Users:              iampg.NewUserRepository(db),
	}}
	org := must(iam.NewOrganization(iam.NewOrganizationProps{Slug: "acme", DisplayName: "Acme"}, nil))
	require.NoError(t, iampg.NewOrganizationRepository(db).Write(ctx, org))
	w.org = org.ID()
	w.ada, w.grace = w.user(t, "ada"), w.user(t, "grace")

	w.svc = must(NewService(
		WithRepositories(w.repos),
		WithVerifier(iam.LinkedAccountGitHub, gitHub{"https://github.com"}),
		WithStateSealer(must(session.NewCodec([][32]byte{{1}}))),
		WithAuthorizer(allow{}),
		WithTransactor(database.NewTransactor(db)),
		WithOutboxRecorder(outboxLog{&w.events}),
		WithAuditRecorder(auditLog{&w.audit}),
	))
	w.lookup = must(NewLookup(w.repos, iampg.NewContactReader(db)))
	return w
}

func (w *world) user(t *testing.T, name string) *iam.User {
	t.Helper()
	account := must(iam.NewAccount(iam.NewAccountProps{Email: name + "@example.com", DisplayName: name}, nil))
	require.NoError(t, iampg.NewAccountRepository(w.db).Write(ctx, account))
	user := must(iam.NewUser(iam.NewUserProps{
		PrincipalProps: iam.PrincipalProps{OrganizationID: w.org, DisplayName: name},
		AccountID:      account.ID(),
	}, nil))
	require.NoError(t, w.repos.Users.Write(ctx, user))
	return user
}

func actor(u *iam.User) identity.Actor {
	return identity.Actor{PrincipalID: u.ID(), Kind: identity.ActorUser}
}

// start returns the state of a flow the user starts.
func (w *world) start(t *testing.T, u *iam.User) string {
	t.Helper()
	start, err := w.svc.StartLinkedAccount(ctx, actor(u), w.org, iam.LinkedAccountGitHub)
	require.NoError(t, err)
	_, state, _ := strings.Cut(start.URL, "state=")
	require.True(t, strings.HasPrefix(state, StatePrefix), "the web app tells the flow apart by its state")
	return state
}

func (w *world) finish(u *iam.User, state, code string) (*iam.LinkedAccount, error) {
	return w.svc.ConnectLinkedAccount(ctx, actor(u), iam.ConnectLinkedAccountInput{
		OrganizationID: w.org, Provider: iam.LinkedAccountGitHub, State: state, Code: code,
	})
}

func (w *world) find(host, externalUserID string) (string, error) {
	return w.lookup.UserByAccount(ctx, w.org, iam.LinkedAccountGitHub, host, externalUserID)
}

// signsInWith gives the user an identity of a GitHub identity provider.
func (w *world) signsInWith(t *testing.T, u *iam.User, baseURL, subject string) {
	t.Helper()
	idp := must(iam.NewIdentityProvider(iam.NewIdentityProviderProps{
		OrganizationID: w.org, Protocol: iam.ProtocolGitHub, Name: "GitHub",
		Config: iam.IdentityProviderConfig{ClientID: "c", BaseURL: baseURL, AllowedOrganizations: []string{"acme"}},
	}, nil))
	require.NoError(t, w.repos.IdentityProviders.Write(ctx, idp))
	require.NoError(t, w.repos.ExternalIdentities.Write(ctx, must(iam.NewExternalIdentity(iam.NewExternalIdentityProps{
		OrganizationID: w.org, PrincipalID: u.ID(), IdentityProviderID: idp.ID(), Subject: subject,
	}, nil))))
}

func TestConnectAndDisconnect(t *testing.T) {
	w := newWorld(t)
	_, err := w.find("github.com", "42")
	require.ErrorIs(t, err, iam.ErrNotFound)

	link, err := w.finish(w.ada, w.start(t, w.ada), "42")
	require.NoError(t, err)
	assert.Equal(t, "user-42", link.Username())
	assert.Equal(t, "github.com", link.Host())

	for _, host := range []string{"github.com", "https://github.com"} {
		found, err := w.find(host, "42")
		require.NoError(t, err)
		assert.Equal(t, w.ada.ID(), found)
	}
	_, err = w.find("ghe.example.com", "42")
	assert.ErrorIs(t, err, iam.ErrNotFound, "the same ID on another host is another account")

	again, err := w.finish(w.ada, w.start(t, w.ada), "42")
	require.NoError(t, err)
	assert.Equal(t, link.Snapshot(), again.Snapshot(), "connecting it again changes nothing")

	_, err = w.finish(w.ada, w.start(t, w.ada), "43")
	assert.ErrorIs(t, err, iam.ErrAnotherAccountLinked)
	_, err = w.finish(w.grace, w.start(t, w.grace), "42")
	assert.ErrorIs(t, err, iam.ErrAccountTaken)

	graces, err := w.svc.ListLinkedAccounts(ctx, actor(w.grace), w.org)
	require.NoError(t, err)
	assert.Empty(t, graces)
	assert.ErrorIs(t, w.svc.DisconnectLinkedAccount(ctx, actor(w.grace), w.org, link.ID()), iam.ErrNotFound,
		"nobody disconnects someone else's account")

	require.NoError(t, w.svc.DisconnectLinkedAccount(ctx, actor(w.ada), w.org, link.ID()))
	_, err = w.find("github.com", "42")
	assert.ErrorIs(t, err, iam.ErrNotFound)

	assert.Equal(t, []string{"iam.v1.linked_account.connected", "iam.v1.linked_account.disconnected"}, w.events)
	require.Len(t, w.audit, 2)
	assert.Equal(t, iam.EventLinkedAccountConnected, w.audit[0].Type)
	assert.Equal(t, iam.EventLinkedAccountDisconnected, w.audit[1].Type)
	assert.Equal(t, w.ada.ID(), w.audit[1].Actor.PrincipalID)

	_, err = w.finish(w.grace, w.start(t, w.grace), "42")
	assert.NoError(t, err, "a disconnected account can be connected by whoever holds it")
}

func TestConnectRefusesWhatTheActorDidNotProve(t *testing.T) {
	w := newWorld(t)
	_, err := w.finish(w.grace, w.start(t, w.ada), "42")
	assert.ErrorIs(t, err, iam.ErrInvalid, "a flow someone else started")
	_, err = w.finish(w.ada, StatePrefix+"forged", "42")
	assert.ErrorIs(t, err, iam.ErrInvalid)
	_, err = w.finish(w.ada, w.start(t, w.ada), "stolen")
	assert.ErrorIs(t, err, iam.ErrInvalid, "a code GitHub refuses")

	state := w.start(t, w.ada)
	clock.Fix(t, time.Now().Add(iam.LinkedAccountTTL+time.Minute))
	_, err = w.finish(w.ada, state, "42")
	assert.ErrorIs(t, err, iam.ErrInvalid, "an expired flow")

	session := identity.Actor{PrincipalID: w.ada.ID(), Kind: identity.ActorAgentSession}
	_, err = w.svc.StartLinkedAccount(ctx, session, w.org, iam.LinkedAccountGitHub)
	assert.ErrorIs(t, err, authorization.ErrDenied)
}

func TestLookupFindsPeopleWhoSignInWithGitHub(t *testing.T) {
	w := newWorld(t)
	require.NoError(t, w.repos.AccountIdentities.Write(ctx, must(iam.NewAccountIdentity(iam.NewAccountIdentityProps{
		AccountID: w.ada.AccountID(), Provider: iam.PlatformGitHub, Subject: "42",
	}, nil))))
	w.signsInWith(t, w.grace, "", "50")
	w.signsInWith(t, w.grace, "https://ghe.example.com", "42")

	for _, tt := range []struct {
		host, id string
		want     *iam.User
	}{
		{"github.com", "42", w.ada},
		{"github.com", "50", w.grace},
		{"ghe.example.com", "42", w.grace},
	} {
		found, err := w.find(tt.host, tt.id)
		require.NoError(t, err)
		assert.Equal(t, tt.want.ID(), found, tt)
	}
	_, err := w.find("ghe.example.com", "50")
	assert.ErrorIs(t, err, iam.ErrNotFound)

	_, err = w.finish(w.ada, w.start(t, w.ada), "50")
	assert.ErrorIs(t, err, iam.ErrAccountTaken, "an account someone else signs in with")
}

func TestLookupLeavesOutInactiveUsers(t *testing.T) {
	w := newWorld(t)
	_, err := w.finish(w.ada, w.start(t, w.ada), "42")
	require.NoError(t, err)
	require.NoError(t, w.ada.Suspend())
	require.NoError(t, w.repos.Users.Write(ctx, w.ada))

	_, err = w.find("github.com", "42")
	assert.ErrorIs(t, err, iam.ErrNotFound)
	_, err = w.finish(w.grace, w.start(t, w.grace), "42")
	assert.ErrorIs(t, err, iam.ErrAccountTaken, "a suspended person keeps their account")
}

func TestALinkedAccountDoesNotSignIn(t *testing.T) {
	w := newWorld(t)
	_, err := w.finish(w.ada, w.start(t, w.ada), "42")
	require.NoError(t, err)

	auth, err := signin.New(
		signin.WithLogger(logging.NewMockLogger()),
		signin.WithOrganizationRepo(iampg.NewOrganizationRepository(w.db)),
		signin.WithAccountRepo(iampg.NewAccountRepository(w.db)),
		signin.WithPasswordCredentialRepo(iampg.NewPasswordCredentialRepository(w.db)),
		signin.WithUserRepo(w.repos.Users),
		signin.WithIdentityProviderRepo(w.repos.IdentityProviders),
		signin.WithExternalIdentityRepo(w.repos.ExternalIdentities),
		signin.WithAccountIdentityRepo(w.repos.AccountIdentities),
		signin.WithGrantRepo(iampg.NewGrantRepository(w.db)),
		signin.WithPasswordHasher(hashertest.NewFake()),
		signin.WithTransactor(database.NewTransactor(w.db)),
		signin.WithOutboxRecorder(outboxLog{&w.events}),
	)
	require.NoError(t, err)
	_, err = auth.AuthenticatePlatform(ctx, iam.PlatformGitHub, iam.ExternalProfile{
		Subject: "42", Email: "ada@users.example.com", EmailVerified: true,
	})
	assert.ErrorIs(t, err, iam.ErrSignUpRequired)
}

// verifier accepts the token "ada".
type verifier struct{ w *world }

func (v verifier) Verify(_ context.Context, token string) (*identity.Claims, error) {
	if token != "ada" {
		return nil, identity.ErrInvalidToken
	}
	return &identity.Claims{Subject: v.w.ada.ID(), Kind: identity.ActorUser, OrganizationID: v.w.org}, nil
}

func TestOverHTTP(t *testing.T) {
	w := newWorld(t)
	server, err := api.New(&config.Config{Port: new(0), ExternalURL: "https://ivaldi.example.com"}, "test", logging.NewMockLogger(),
		api.WithRoutes(NewController(w.svc)), api.WithVerifier(verifier{w}))
	require.NoError(t, err)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, api.BasePath+"/me/linked-accounts"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer ada")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
	}
	connect := func(code string) *httptest.ResponseRecorder {
		return call(http.MethodPost, "", `{"provider":"github","state":"`+w.start(t, w.ada)+`","code":"`+code+`"}`)
	}

	assert.Contains(t, call(http.MethodGet, "", "").Body.String(), `"data":[]`)
	assert.Equal(t, http.StatusOK, call(http.MethodPost, "/authorizations", `{"provider":"github"}`).Code)
	assert.Equal(t, http.StatusCreated, connect("42").Code)
	assert.Equal(t, http.StatusConflict, connect("43").Code)
	assert.Equal(t, http.StatusUnprocessableEntity, connect("stolen").Code)

	links, err := w.svc.ListLinkedAccounts(ctx, actor(w.ada), w.org)
	require.NoError(t, err)
	require.Len(t, links, 1)
	assert.Equal(t, http.StatusNoContent, call(http.MethodDelete, "/"+links[0].ID(), "").Code)
	assert.Equal(t, http.StatusNotFound, call(http.MethodDelete, "/"+links[0].ID(), "").Code)
}
