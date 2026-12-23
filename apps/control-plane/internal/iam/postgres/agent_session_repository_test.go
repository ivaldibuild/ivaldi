package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	auditpg "github.com/ivaldibuild/ivaldi-control-plane/internal/audit/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/authorizer"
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

func TestSessionCredentials(t *testing.T) {
	const api, gateway = "https://api.example.com", "https://gateway.example.com/mcp"
	w := newAccessWorld(t, outboxmigrations.FS)
	agent := newAgent(w.org, "builder")
	agents := NewAgentRepository(w.db)
	require.NoError(t, agents.Write(w.ctx, agent))
	repo := NewAgentSessionRepository(w.db)
	keys := must(token.NewEphemeralKeyRing())
	tx := database.NewTransactor(w.db)
	svc := must(sessions.NewService(repo, NewPrincipalRepository(w.db), must(token.NewIssuer(keys, api, 15*time.Minute)),
		api, []string{api, gateway}, change.Writer{Tx: tx, Outbox: outboxpg.NewRepository(w.db), Audit: auditpg.NewRecorder(w.db)}))
	session := must(svc.Create(w.ctx, iam.NewAgentSessionProps{
		PrincipalProps: iam.PrincipalProps{OrganizationID: w.org, DisplayName: "Fix the build"},
		SessionID:      "ses_1", WorkItemID: "wki_1", AgentPrincipalID: agent.ID(), DelegatorPrincipalID: w.ada,
		ScopeResourceIDs: []string{w.ws}, ExpiresAt: t0.Add(20 * time.Minute),
	}))
	loaded, err := repo.Get(w.ctx, w.org, session.ID())
	require.NoError(t, err)
	require.Equal(t, session.Snapshot(), loaded.Snapshot())
	_, err = svc.Issue(w.ctx, w.writeOrg(t, "other").ID(), session.ID())
	require.ErrorIs(t, err, iam.ErrNotFound)

	verify := func(aud string) identity.Verifier {
		return sessions.Verifier{Sessions: repo, AccessTokens: must(identity.NewVerifier(identity.VerifierConfig{
			Issuer: api, Audience: aud, Keys: identity.NewStaticKeySource(keys.PublicKeys()...), Now: clock.Now,
		}))}
	}
	v := verify(api)
	first, err := svc.Issue(w.ctx, w.org, session.ID())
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
	require.NoError(t, agent.Suspend())
	require.NoError(t, agents.Write(w.ctx, agent))
	require.Equal(t, authorization.OutcomeDeny, canRead(w.env))
	_, err = svc.Issue(w.ctx, w.org, session.ID())
	require.ErrorIs(t, err, iam.ErrStatus)
	require.NoError(t, agent.Reactivate())
	require.NoError(t, agents.Write(w.ctx, agent))

	at(t, 10*time.Minute)
	refreshed, err := svc.Issue(w.ctx, w.org, session.ID())
	require.NoError(t, err)
	require.NotEqual(t, first.ID, refreshed.ID)
	require.Equal(t, session.ExpiresAt().Truncate(time.Second), refreshed.ExpiresAt)
	rollback := errors.New("undo finish")
	err = tx.WithinTx(w.ctx, func(ctx context.Context) error {
		require.NoError(t, svc.Revoke(ctx, w.org, session.ID()))
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = v.Verify(w.ctx, refreshed.Value)
	require.NoError(t, err)
	require.NoError(t, svc.Revoke(w.ctx, w.org, session.ID()))
	require.NoError(t, svc.Revoke(w.ctx, w.org, session.ID()))
	require.Equal(t, 1, w.count(t, "SELECT count(*) FROM outbox.events WHERE type = 'iam.v1.agent_session.revoked'"))
	for _, tok := range []token.Token{first, refreshed} {
		_, err = v.Verify(w.ctx, tok.Value)
		require.ErrorIs(t, err, identity.ErrInvalidToken)
	}
	_, err = svc.Issue(w.ctx, w.org, session.ID())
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
