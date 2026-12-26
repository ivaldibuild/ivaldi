// Package sessions manages IAM identities and credentials for orchestration.
// Orchestration authorizes the start, owns the worker lease and calls Revoke
// in the transaction that finishes the Session. Pass the caller as actor
// and the authorization decision in the context for each operation.
// A system-initiated revocation has no caller decision.
package sessions

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/token"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

type Service struct {
	sessions  iam.AgentSessionRepository
	issuer    token.Issuer
	audiences []string
	writer    change.Writer
}

func NewService(repo iam.AgentSessionRepository, issuer token.Issuer, api string, additional []string, w change.Writer) (*Service, error) {
	if repo == nil || issuer == nil || api == "" {
		return nil, errors.New("sessions: repository, token issuer and API audience are required")
	}
	if err := w.Check(); err != nil {
		return nil, err
	}
	audiences := []string{api}
	if len(additional) == 0 {
		additional = []string{api + "/mcp"}
	}
	for _, aud := range additional {
		if !slices.Contains(audiences, aud) {
			audiences = append(audiences, aud)
		}
	}
	return &Service{sessions: repo, issuer: issuer, audiences: audiences, writer: w}, nil
}

// Create persists the new identity and scope in the caller's transaction.
func (s *Service) Create(ctx context.Context, actor identity.Actor, in iam.NewAgentSessionProps) (*iam.AgentSession, error) {
	session, err := iam.NewAgentSession(in, nil)
	if err != nil {
		return nil, err
	}
	if err := session.CheckUsable(); err != nil {
		return nil, err
	}
	err = s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.sessions.CheckParticipants(ctx, session); err != nil {
			return err
		}
		if err := s.sessions.Create(ctx, session); err != nil {
			return err
		}
		if err := s.writer.Events(ctx, iam.AggregateAgentSession, session.ID(), session); err != nil {
			return err
		}
		return s.writer.AuditRecord(ctx, audit.Event{
			Type: iam.EventAgentSessionCreated, OrganizationID: session.OrganizationID(),
			ResourceID: session.ID(), Actor: actor, After: session.Snapshot(),
		})
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}

// Issue supplies both the initial credential and its replacements. Only the
// stored Session determines the subject, Session ID and expiration bound.
func (s *Service) Issue(ctx context.Context, actor identity.Actor, org, principalID string) (token.Token, error) {
	session, err := s.sessions.Get(ctx, org, principalID)
	if err != nil {
		return token.Token{}, err
	}
	if err := session.CheckUsable(); err != nil {
		return token.Token{}, err
	}
	if err := s.sessions.CheckParticipants(ctx, session); err != nil {
		return token.Token{}, err
	}
	return s.issue(ctx, actor, iam.EventAgentSessionTokenIssued, token.Subject{
		OrganizationID:   session.OrganizationID(),
		PrincipalID:      session.ID(),
		Kind:             identity.ActorAgentSession,
		Audience:         s.audiences,
		SessionID:        session.SessionID(),
		SessionExpiresAt: session.ExpiresAt(),
	})
}

// issue signs a token and audits it.
func (s *Service) issue(ctx context.Context, actor identity.Actor, event string, subject token.Subject) (token.Token, error) {
	issued, err := s.issuer.Issue(ctx, subject)
	if err != nil {
		return token.Token{}, err
	}
	// Only record the token ID and its binding. The bearer value stays secret.
	err = s.writer.AuditRecord(ctx, audit.Event{
		Type: event, OrganizationID: subject.OrganizationID, ResourceID: subject.PrincipalID, Actor: actor,
		After: struct {
			SessionID string    `json:"session_id"`
			TokenID   string    `json:"token_id"`
			ExpiresAt time.Time `json:"expires_at"`
		}{subject.SessionID, issued.ID, issued.ExpiresAt},
	})
	if err != nil {
		return token.Token{}, err
	}
	return issued, nil
}

// Revoke invalidates every token issued for the Session, including those
// held by workers that have lost their lease. Repeated calls are harmless.
func (s *Service) Revoke(ctx context.Context, actor identity.Actor, org, principalID string) error {
	return s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		session, err := s.sessions.Get(ctx, org, principalID)
		if err != nil || session.Revoked() {
			return err
		}
		before := session.Snapshot()
		session.Revoke()
		changed, err := s.sessions.Revoke(ctx, session)
		if err != nil || !changed {
			return err
		}
		if err := s.writer.Events(ctx, iam.AggregateAgentSession, session.ID(), session); err != nil {
			return err
		}
		e := audit.Event{
			Type: iam.EventAgentSessionRevoked, OrganizationID: org, ResourceID: session.ID(),
			Actor: actor, Before: before, After: session.Snapshot(),
		}
		// Orchestration can end a Session on lease expiry without a caller.
		if actor.IsSystem() {
			return s.writer.Audit.Record(ctx, e)
		}
		return s.writer.AuditRecord(ctx, e)
	})
}
