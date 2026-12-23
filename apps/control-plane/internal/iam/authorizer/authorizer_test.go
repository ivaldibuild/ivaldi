package authorizer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

type fakeAccess struct {
	access      iam.Access
	byPrincipal map[string]iam.Access
	err         error
	asked       []iam.AccessQuery
}

func (f *fakeAccess) Access(_ context.Context, q iam.AccessQuery) (iam.Access, error) {
	f.asked = append(f.asked, q)
	if f.byPrincipal != nil {
		return f.byPrincipal[q.PrincipalID], f.err
	}
	return f.access, f.err
}

func role(key string) string {
	id, _ := iam.BuiltInRoleID(key)
	return id
}

func active(roles ...string) iam.Access {
	return iam.Access{OrganizationActive: true, PrincipalStatus: iam.PrincipalActive, ResourceFound: true, RoleIDs: roles}
}

func request(permission string) authorization.Request {
	return authorization.Request{
		Actor:          identity.Actor{PrincipalID: "prn_ada", Kind: identity.ActorUser},
		Permission:     permission,
		OrganizationID: "org_acme",
		ResourceID:     "env_prod",
		Action:         "environment.update",
	}
}

// fakePlatform holds the platform workloads platform requests come from.
type fakePlatform map[string]*iam.Workload

func (f fakePlatform) GetPlatform(_ context.Context, principalID string) (*iam.Workload, error) {
	w, ok := f[principalID]
	if !ok {
		return nil, iam.ErrNotFound
	}
	return w, nil
}

// fakeSessions holds the agent Sessions that act, by principal ID.
type fakeSessions map[string]*iam.AgentSession

func (f fakeSessions) Get(_ context.Context, _, principalID string) (*iam.AgentSession, error) {
	s, ok := f[principalID]
	if !ok {
		return nil, iam.ErrNotFound
	}
	return s, nil
}

// fakeResources gives every resource the path env_prod, wsp_platform, org_acme.
type fakeResources struct{}

func (fakeResources) ResourceAncestors(_ context.Context, _, resourceID string) ([]string, error) {
	return []string{resourceID, "wsp_platform", "org_acme"}, nil
}

func newAuthorizer(t *testing.T, access *fakeAccess) authorization.Authorizer {
	t.Helper()
	return newAuthorizerWith(t, access, fakePlatform{})
}

func newAuthorizerWith(t *testing.T, access *fakeAccess, platform fakePlatform) authorization.Authorizer {
	t.Helper()
	return newSessionAuthorizer(t, access, platform, fakeSessions{})
}

func newSessionAuthorizer(t *testing.T, access *fakeAccess, platform fakePlatform, sessions fakeSessions) authorization.Authorizer {
	t.Helper()
	logger := logging.NewMockLogger()
	logger.On("Debug", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
	a, err := New(WithAccessRepo(access), WithPlatformWorkloads(platform), WithAgentSessions(sessions),
		WithResourceAncestry(fakeResources{}), WithLogger(logger))
	require.NoError(t, err)
	return a
}

func TestNewRequiresItsDependencies(t *testing.T) {
	all := []Option{
		WithAccessRepo(&fakeAccess{}), WithPlatformWorkloads(fakePlatform{}), WithAgentSessions(fakeSessions{}),
		WithResourceAncestry(fakeResources{}), WithLogger(logging.NewMockLogger()),
	}
	for i := range all {
		opts := append(append([]Option(nil), all[:i]...), all[i+1:]...)
		_, err := New(opts...)
		assert.Error(t, err, "without option %d", i)
	}
	_, err := New(all...)
	assert.NoError(t, err)
}

func TestBuiltInRoles(t *testing.T) {
	cases := []struct {
		role       string
		permission string
		allowed    bool
	}{
		{iam.RoleOwner, "environment.manage", true},
		{iam.RoleOwner, iam.PermissionOrganizationDelete, true},
		{iam.RoleAdmin, "environment.manage", true},
		{iam.RoleAdmin, iam.PermissionOrganizationDelete, false},
		{iam.RoleAdmin, iam.PermissionOwnerManage, false},
		{iam.RoleMember, "environment.read", true},
		{iam.RoleMember, "environment.manage", false},
		{iam.RoleMember, "session.create", true},
		{iam.RoleViewer, "environment.read", true},
		{iam.RoleViewer, "session.create", false},
	}
	for _, tc := range cases {
		t.Run(tc.role+" "+tc.permission, func(t *testing.T) {
			access := &fakeAccess{access: active(role(tc.role))}
			d, err := newAuthorizer(t, access).Authorize(context.Background(), request(tc.permission))
			require.NoError(t, err)
			assert.Regexp(t, `^dcn_[0-9A-Z]{26}$`, d.ID)
			if tc.allowed {
				assert.Equal(t, authorization.OutcomeAllow, d.Outcome)
			} else {
				assert.Equal(t, authorization.OutcomeDeny, d.Outcome)
				assert.NotEmpty(t, d.Reason)
			}
		})
	}
}

func TestAnyGrantedRoleIsEnough(t *testing.T) {
	access := &fakeAccess{access: active(role(iam.RoleViewer), role(iam.RoleAdmin))}
	d, err := newAuthorizer(t, access).Authorize(context.Background(), request("environment.manage"))
	require.NoError(t, err)
	assert.Equal(t, authorization.OutcomeAllow, d.Outcome)

	q := access.asked[0]
	assert.Equal(t, "org_acme", q.OrganizationID)
	assert.Equal(t, "prn_ada", q.PrincipalID)
	assert.Equal(t, "env_prod", q.ResourceID)
	assert.False(t, q.At.IsZero())
}

func TestDenials(t *testing.T) {
	owner := role(iam.RoleOwner)
	cases := map[string]struct {
		access iam.Access
		edit   func(*authorization.Request)
	}{
		"no grants":             {access: active()},
		"a custom role":         {access: active("rol_01JZ0000000000000000000001")},
		"an inactive org":       {access: iam.Access{PrincipalStatus: iam.PrincipalActive, ResourceFound: true, RoleIDs: []string{owner}}},
		"not a member":          {access: iam.Access{OrganizationActive: true, ResourceFound: true, RoleIDs: []string{owner}}},
		"a suspended principal": {access: iam.Access{OrganizationActive: true, PrincipalStatus: iam.PrincipalSuspended, ResourceFound: true, RoleIDs: []string{owner}}},
		"an unknown resource":   {access: iam.Access{OrganizationActive: true, PrincipalStatus: iam.PrincipalActive, RoleIDs: []string{owner}}},
		"an unknown session":    {access: active(owner), edit: func(r *authorization.Request) { r.Actor.Kind = identity.ActorAgentSession }},
		"the system":            {access: active(owner), edit: func(r *authorization.Request) { r.Actor.Kind = identity.ActorSystem }},
		"a claimed approval":    {access: active(owner), edit: func(r *authorization.Request) { r.ApprovalID = "dcn_earlier" }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := request("environment.manage")
			if tc.edit != nil {
				tc.edit(&req)
			}
			d, err := newAuthorizer(t, &fakeAccess{access: tc.access}).Authorize(context.Background(), req)
			require.NoError(t, err)
			assert.Equal(t, authorization.OutcomeDeny, d.Outcome)
			assert.NotEmpty(t, d.Reason)
			assert.NotEmpty(t, d.ID)

			_, err = authorization.Require(context.Background(), newAuthorizer(t, &fakeAccess{access: tc.access}), req)
			assert.ErrorIs(t, err, authorization.ErrDenied)
		})
	}
}

func TestErrors(t *testing.T) {
	t.Run("a malformed request", func(t *testing.T) {
		access := &fakeAccess{access: active(role(iam.RoleOwner))}
		req := request("environment.manage")
		req.ResourceID = ""
		_, err := newAuthorizer(t, access).Authorize(context.Background(), req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "resource ID is required")
		assert.Empty(t, access.asked)
	})
	t.Run("reading access fails", func(t *testing.T) {
		boom := errors.New("database down")
		_, err := newAuthorizer(t, &fakeAccess{err: boom}).Authorize(context.Background(), request("environment.read"))
		assert.ErrorIs(t, err, boom)
	})
}

// agentSession is a delegated Session limited to scope.
func agentSession(t *testing.T, scope string, expiresIn time.Duration, revoked bool) *iam.AgentSession {
	t.Helper()
	created := time.Now().Add(-time.Hour)
	props := iam.NewAgentSessionProps{
		PrincipalProps: iam.PrincipalProps{OrganizationID: "org_01ARZ3NDEKTSV4RRFFQ69G5FAV", DisplayName: "Fix the build", Status: iam.PrincipalActive, CreatedAt: &created, UpdatedAt: &created},
		SessionID:      "ses_1", WorkItemID: "wki_1", AgentPrincipalID: "prn_01ARZ3NDEKTSV4RRFFQ69G5FAA", DelegatorPrincipalID: "prn_01ARZ3NDEKTSV4RRFFQ69G5FAD",
		ExpiresAt: time.Now().Add(expiresIn), ScopeResourceIDs: []string{scope},
	}
	if revoked {
		props.RevokedAt = &created
	}
	s, err := iam.NewAgentSession(props, new("prn_01ARZ3NDEKTSV4RRFFQ69G5FAS"))
	require.NoError(t, err)
	return s
}

func TestAgentSessions(t *testing.T) {
	admin := active(role(iam.RoleAdmin))
	viewer := active(role(iam.RoleViewer))
	suspended := admin
	suspended.PrincipalStatus = iam.PrincipalSuspended
	usable := agentSession(t, "wsp_platform", time.Hour, false)
	cases := map[string]struct {
		session          *iam.AgentSession
		agent, delegator iam.Access
		sessionID        string
		allowed          bool
	}{
		"both hold the permission in scope": {usable, admin, admin, "ses_1", true},
		"agent lacks permission":            {usable, viewer, admin, "ses_1", false},
		"delegator lacks permission":        {usable, admin, viewer, "ses_1", false},
		"suspended agent":                   {usable, suspended, admin, "ses_1", false},
		"suspended delegator":               {usable, admin, suspended, "ses_1", false},
		"missing session ID":                {usable, admin, admin, "", false},
		"wrong session ID":                  {usable, admin, admin, "ses_2", false},
		"outside scope":                     {agentSession(t, "wsp_other", time.Hour, false), admin, admin, "ses_1", false},
		"expired":                           {agentSession(t, "wsp_platform", -time.Minute, false), admin, admin, "ses_1", false},
		"revoked":                           {agentSession(t, "wsp_platform", time.Hour, true), admin, admin, "ses_1", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			access := &fakeAccess{byPrincipal: map[string]iam.Access{
				tc.session.AgentPrincipalID():     tc.agent,
				tc.session.DelegatorPrincipalID(): tc.delegator,
			}}
			sessions := fakeSessions{tc.session.ID(): tc.session}
			req := request("environment.manage")
			req.Actor = identity.Actor{PrincipalID: tc.session.ID(), Kind: identity.ActorAgentSession, SessionID: tc.sessionID}
			d, err := newSessionAuthorizer(t, access, fakePlatform{}, sessions).Authorize(t.Context(), req)
			require.NoError(t, err)
			if tc.allowed {
				assert.Equal(t, authorization.OutcomeAllow, d.Outcome)
				require.Len(t, access.asked, 2)
				assert.ElementsMatch(t, []string{usable.AgentPrincipalID(), usable.DelegatorPrincipalID()},
					[]string{access.asked[0].PrincipalID, access.asked[1].PrincipalID})
			} else {
				assert.Equal(t, authorization.OutcomeDeny, d.Outcome)
				assert.NotEmpty(t, d.Reason)
			}
		})
	}
}
