package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	auditmigrations "github.com/ivaldibuild/ivaldi-control-plane/internal/audit/migrations"
	auditpg "github.com/ivaldibuild/ivaldi-control-plane/internal/audit/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/authorizer"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/migrations"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/sessions"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/token"
	outboxmigrations "github.com/ivaldibuild/ivaldi-control-plane/internal/outbox/migrations"
	outboxpg "github.com/ivaldibuild/ivaldi-control-plane/internal/outbox/postgres"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// workloadCredentials authenticates workloads by name, and passes every other
// credential on.
type workloadCredentials struct {
	identity.Verifier
	workloads map[string]string
}

func (c workloadCredentials) Verify(ctx context.Context, raw string) (*identity.Claims, error) {
	if id, ok := c.workloads[raw]; ok {
		return &identity.Claims{Subject: id, Kind: identity.ActorWorkload}, nil
	}
	return c.Verifier.Verify(ctx, raw)
}

func TestSessionCredentials(t *testing.T) {
	const api, gateway = "https://api.example.com", "https://gateway.example.com/mcp"
	w := newAccessWorld(t, outboxmigrations.FS, auditmigrations.FS)
	agent := newAgent(w.org, "builder")
	agents := NewAgentRepository(w.db)
	require.NoError(t, agents.Write(w.ctx, agent))
	repo := NewAgentSessionRepository(w.db)
	keys := must(token.NewEphemeralKeyRing())
	tx := database.NewTransactor(w.db)
	svc := must(sessions.NewService(repo, must(token.NewIssuer(keys, api, 15*time.Minute)),
		api, []string{api, gateway}, change.Writer{Tx: tx, Outbox: outboxpg.NewRepository(w.db), Audit: auditpg.NewRecorder(w.db)}))
	creator := identity.Actor{Kind: identity.ActorUser, PrincipalID: w.ada}
	worker := identity.Actor{Kind: identity.ActorWorkload, PrincipalID: "prn_worker"}
	allowed := func() context.Context {
		return authorization.WithDecision(w.ctx, "", authorization.Decision{ID: authorization.NewDecisionID(), Outcome: authorization.OutcomeAllow})
	}
	in := iam.NewAgentSessionProps{
		PrincipalProps: iam.PrincipalProps{OrganizationID: w.org, DisplayName: "Fix the build"},
		SessionID:      "ses_1", WorkItemID: "wki_1", AgentPrincipalID: agent.ID(), DelegatorPrincipalID: w.ada,
		ScopeResourceIDs: []string{w.ws}, ExpiresAt: t0.Add(20 * time.Minute),
	}
	_, err := svc.Create(w.ctx, creator, in)
	require.ErrorIs(t, err, change.ErrUnauthorized)
	require.Zero(t, w.count(t, "SELECT count(*) FROM iam.agent_sessions"))
	require.Zero(t, w.count(t, "SELECT count(*) FROM outbox.events"))
	session := must(svc.Create(allowed(), creator, in))
	require.Equal(t, 1, w.count(t, `SELECT count(*) FROM audit.records
		WHERE type = 'agent_session.created' AND resource_id = ? AND actor_principal_id = ?
		  AND decision_id IS NOT NULL AND after->>'agent_principal_id' = ?`, session.ID(), w.ada, agent.ID()))
	loaded, err := repo.Get(w.ctx, w.org, session.ID())
	require.NoError(t, err)
	require.Equal(t, session.Snapshot(), loaded.Snapshot())
	_, err = svc.Issue(allowed(), worker, w.writeOrg(t, "other").ID(), session.ID())
	require.ErrorIs(t, err, iam.ErrNotFound)

	verify := func(aud string) identity.Verifier {
		return sessions.Verifier{Sessions: repo, AccessTokens: must(identity.NewVerifier(identity.VerifierConfig{
			Issuer: api, Audience: aud, Keys: identity.NewStaticKeySource(keys.PublicKeys()...), Now: clock.Now,
		}))}
	}
	v := verify(api)
	denied, err := svc.Issue(w.ctx, worker, w.org, session.ID())
	require.ErrorIs(t, err, change.ErrUnauthorized)
	require.Empty(t, denied)
	first, err := svc.Issue(allowed(), worker, w.org, session.ID())
	require.NoError(t, err)
	claims, err := v.Verify(w.ctx, first.Value)
	require.NoError(t, err)
	require.Equal(t, w.org, claims.OrganizationID)
	require.Equal(t, identity.Actor{Kind: identity.ActorAgentSession, PrincipalID: session.ID(), SessionID: session.SessionID()}, claims.Actor())
	require.Equal(t, []string{api, gateway}, claims.Audience)
	require.Equal(t, 15*time.Minute, claims.ExpiresAt.Sub(claims.IssuedAt))
	_, err = verify(gateway).Verify(w.ctx, first.Value)
	require.NoError(t, err)
	_, err = verify("another").Verify(w.ctx, first.Value)
	require.ErrorIs(t, err, identity.ErrInvalidToken)
	wrong := *claims
	wrong.SessionID = "ses_other"
	_, err = v.Verify(w.ctx, must(keys.Sign(wrong)))
	require.ErrorIs(t, err, identity.ErrInvalidToken)

	authz := must(authorizer.New(authorizer.WithAccessRepo(w.access), authorizer.WithAgentSessions(repo),
		authorizer.WithResourceAncestry(NewResourceRepository(w.db)), authorizer.WithPlatformWorkloads(NewWorkloadRepository(w.db)), authorizer.WithLogger(logging.Nop())))
	canRead := func(resource string) authorization.Outcome {
		d, err := authz.Authorize(w.ctx, authorization.Request{Actor: claims.Actor(), OrganizationID: w.org, ResourceID: resource, Permission: "environment.read", Action: "environment.read"})
		require.NoError(t, err)
		return d.Outcome
	}
	w.grant(t, iam.RoleAdmin, w.org, &w.ada, nil, nil)
	require.Equal(t, authorization.OutcomeDeny, canRead(w.env))
	group := w.group(t, "builders", agent.ID())
	w.grant(t, iam.RoleViewer, w.org, nil, &group, nil)
	require.Equal(t, authorization.OutcomeAllow, canRead(w.env))
	require.Equal(t, authorization.OutcomeDeny, canRead("missing"))
	require.Equal(t, authorization.OutcomeDeny, canRead(w.org), "both grants cover the Organization, but the Session does not")
	gatewayWorkload := must(iam.NewPlatformWorkload("gateway", iam.ComponentGateway))
	require.NoError(t, NewWorkloadRepository(w.db).Write(w.ctx, gatewayWorkload))
	exchange := must(sessions.NewTokenExchange(svc, workloadCredentials{Verifier: v, workloads: map[string]string{
		"gateway": gatewayWorkload.ID(),
		"worker":  "prn_worker",
	}}, authz))
	trade := func(client, subject string) (*iam.TokenExchangeResponse, string) {
		t.Helper()
		out, err := exchange.ExchangeSessionToken(w.ctx, client, iam.TokenExchangeRequest{SubjectToken: subject, SubjectTokenType: iam.TokenTypeAccessToken})
		if err == nil {
			return out, ""
		}
		var refusal *iam.OAuthError
		require.ErrorAs(t, err, &refusal)
		return nil, refusal.Code
	}
	traded, _ := trade("gateway", first.Value)
	require.InDelta(t, 300, traded.ExpiresIn, 1)
	tradedClaims := must(v.Verify(w.ctx, traded.AccessToken))
	require.Equal(t, claims.Actor(), tradedClaims.Actor())
	require.Equal(t, []string{api}, tradedClaims.Audience)
	notASession := *claims
	notASession.Kind = identity.ActorUser
	for name, c := range map[string]struct{ client, subject, code string }{
		"an unknown client":         {"nobody", first.Value, iam.OAuthInvalidClient},
		"a client not allowed to":   {"worker", first.Value, iam.OAuthUnauthorizedClient},
		"a token already traded":    {"gateway", traded.AccessToken, iam.OAuthInvalidGrant},
		"a person's token":          {"gateway", must(keys.Sign(notASession)), iam.OAuthInvalidGrant},
		"an internal credential":    {"gateway", identity.WorkloadKeyCredential("x"), iam.OAuthInvalidGrant},
		"a token that was not ours": {"gateway", "x", iam.OAuthInvalidGrant},
	} {
		_, code := trade(c.client, c.subject)
		require.Equal(t, c.code, code, name)
	}
	require.Equal(t, 1, w.count(t, `SELECT count(*) FROM audit.records WHERE type = 'agent_session.token_exchanged'
		AND actor_principal_id = ? AND decision_id IS NOT NULL AND after->>'token_id' = ?`, gatewayWorkload.ID(), tradedClaims.ID))
	checkSuspended := func() {
		t.Helper()
		_, err := v.Verify(w.ctx, first.Value)
		require.ErrorIs(t, err, identity.ErrInvalidToken)
		_, err = svc.Issue(allowed(), worker, w.org, session.ID())
		require.ErrorIs(t, err, iam.ErrStatus)
	}
	require.NoError(t, agent.Suspend())
	require.NoError(t, agents.Write(w.ctx, agent))
	require.Equal(t, authorization.OutcomeDeny, canRead(w.env))
	checkSuspended()
	require.NoError(t, agent.Reactivate())
	require.NoError(t, agents.Write(w.ctx, agent))

	delegator := must(w.users.Get(w.ctx, w.org, w.ada))
	require.NoError(t, delegator.Suspend())
	require.NoError(t, w.users.Write(w.ctx, delegator))
	checkSuspended()
	require.NoError(t, delegator.Reactivate())
	require.NoError(t, w.users.Write(w.ctx, delegator))

	org := w.loadOrg(t, w.org)
	require.NoError(t, org.Suspend())
	require.NoError(t, w.orgs.Write(w.ctx, org))
	checkSuspended()
	require.NoError(t, org.Reactivate())
	require.NoError(t, w.orgs.Write(w.ctx, org))

	at(t, 10*time.Minute)
	refreshed, err := svc.Issue(allowed(), worker, w.org, session.ID())
	require.NoError(t, err)
	require.NotEqual(t, first.ID, refreshed.ID)
	require.Equal(t, session.ExpiresAt().Truncate(time.Second), refreshed.ExpiresAt)
	for _, tok := range []token.Token{first, refreshed} {
		require.Equal(t, 1, w.count(t, `SELECT count(*) FROM audit.records
			WHERE type = 'agent_session.token_issued' AND organization_id = ? AND resource_id = ?
			  AND actor_principal_id = ? AND decision_id IS NOT NULL
			  AND after->>'session_id' = ? AND after->>'token_id' = ?
			  AND (after->>'expires_at')::timestamptz = ? AND strpos(after::text, ?) = 0`,
			w.org, session.ID(), worker.PrincipalID, session.SessionID(), tok.ID, tok.ExpiresAt, tok.Value))
	}
	rollback := errors.New("undo finish")
	err = tx.WithinTx(w.ctx, func(ctx context.Context) error {
		require.NoError(t, svc.Revoke(ctx, identity.Actor{Kind: identity.ActorSystem}, w.org, session.ID()))
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	require.Zero(t, w.count(t, "SELECT count(*) FROM audit.records WHERE type = 'agent_session.revoked'"))
	_, err = v.Verify(w.ctx, refreshed.Value)
	require.NoError(t, err)
	require.NoError(t, svc.Revoke(allowed(), creator, w.org, session.ID()))
	require.NoError(t, svc.Revoke(allowed(), creator, w.org, session.ID()))
	require.Equal(t, 1, w.count(t, "SELECT count(*) FROM outbox.events WHERE type = 'iam.v1.agent_session.revoked'"))
	require.Equal(t, 1, w.count(t, `SELECT count(*) FROM audit.records
		WHERE type = 'agent_session.revoked' AND resource_id = ? AND actor_principal_id = ?
		  AND decision_id IS NOT NULL AND before->>'revoked_at' IS NULL AND after->>'revoked_at' IS NOT NULL`, session.ID(), w.ada))
	require.Equal(t, 4, w.count(t, "SELECT count(*) FROM audit.records WHERE type <> 'agent_session.token_exchanged'"))
	_, code := trade("gateway", refreshed.Value)
	require.Equal(t, iam.OAuthInvalidGrant, code, "the Session has ended")
	for _, tok := range []token.Token{first, refreshed} {
		_, err = v.Verify(w.ctx, tok.Value)
		require.ErrorIs(t, err, identity.ErrInvalidToken)
	}
	_, err = svc.Issue(allowed(), worker, w.org, session.ID())
	require.ErrorIs(t, err, iam.ErrRevoked)
	require.Equal(t, authorization.OutcomeDeny, canRead(w.env))
}

func TestSessionRequiresAgentInSameOrganization(t *testing.T) {
	w := newAccessWorld(t)
	other := w.writeOrg(t, "other")
	otherAgent := newAgent(other.ID(), "other-agent")
	require.NoError(t, NewAgentRepository(w.db).Write(w.ctx, otherAgent))
	user := w.writeUser(t, w.loadOrg(t, w.org), w.writeAccount(t, "bob@example.com"))
	for _, id := range []string{user.ID(), otherAgent.ID()} {
		session := must(iam.NewAgentSession(iam.NewAgentSessionProps{
			PrincipalProps:   iam.PrincipalProps{OrganizationID: w.org, DisplayName: "Test"},
			AgentPrincipalID: id, DelegatorPrincipalID: w.ada, SessionID: "ses_1", WorkItemID: "wki_1", ScopeResourceIDs: []string{w.ws}, ExpiresAt: t0.Add(time.Hour),
		}, nil))
		require.ErrorIs(t, NewAgentSessionRepository(w.db).Create(w.ctx, session), iam.ErrNotFound)
		_, err := NewPrincipalRepository(w.db).Get(w.ctx, w.org, session.ID())
		require.ErrorIs(t, err, iam.ErrNotFound)
	}
}

func TestSessionBindingRollback(t *testing.T) {
	w := newAccessWorld(t)
	down := must(migrations.FS.ReadFile("000034_bind_sessions_to_agents.down.sql"))
	up := must(migrations.FS.ReadFile("000034_bind_sessions_to_agents.up.sql"))
	require.NoError(t, w.db.Exec(string(down)).Error)
	require.NoError(t, w.db.Exec(string(up)).Error)

	agent := newAgent(w.org, "builder")
	require.NoError(t, NewAgentRepository(w.db).Write(w.ctx, agent))
	repo := NewAgentSessionRepository(w.db)
	session := must(iam.NewAgentSession(iam.NewAgentSessionProps{
		PrincipalProps:   iam.PrincipalProps{OrganizationID: w.org, DisplayName: "Test"},
		AgentPrincipalID: agent.ID(), DelegatorPrincipalID: w.ada, SessionID: "ses_1", WorkItemID: "wki_1",
		ScopeResourceIDs: []string{w.ws}, ExpiresAt: t0.Add(time.Hour),
	}, nil))
	require.NoError(t, repo.Create(w.ctx, session))
	require.ErrorContains(t, w.db.Exec(string(down)).Error, "while Session identities exist")
	loaded, err := repo.Get(w.ctx, w.org, session.ID())
	require.NoError(t, err)
	require.Equal(t, agent.ID(), loaded.AgentPrincipalID())
}
