// Package sessions manages IAM identities and credentials for orchestration.
// Orchestration authorizes the start, owns the worker lease and calls Revoke
// in the transaction that finishes the Session.
package sessions

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/token"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

type Service struct {
	sessions   iam.AgentSessionRepository
	principals iam.PrincipalRepository
	issuer     token.Issuer
	audiences  []string
	writer     change.Writer
}

func NewService(repo iam.AgentSessionRepository, principals iam.PrincipalRepository, issuer token.Issuer, api string, additional []string, w change.Writer) (*Service, error) {
	if repo == nil || principals == nil || issuer == nil || api == "" {
		return nil, errors.New("sessions: repositories, token issuer and API audience are required")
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
	return &Service{sessions: repo, principals: principals, issuer: issuer, audiences: audiences, writer: w}, nil
}

// Create persists the new identity and scope in the caller's transaction.
func (s *Service) Create(ctx context.Context, in iam.NewAgentSessionProps) (*iam.AgentSession, error) {
	session, err := iam.NewAgentSession(in, nil)
	if err != nil {
		return nil, err
	}
	if err := session.CheckUsable(); err != nil {
		return nil, err
	}
	err = s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.checkParticipants(ctx, session); err != nil {
			return err
		}
		if err := s.sessions.Create(ctx, session); err != nil {
			return err
		}
		return s.writer.Events(ctx, iam.AggregateAgentSession, session.ID(), session)
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}

// Issue supplies both the initial credential and its replacements. Only the
// stored Session determines the subject, Session ID and expiration bound.
func (s *Service) Issue(ctx context.Context, org, principalID string) (token.Token, error) {
	session, err := s.sessions.Get(ctx, org, principalID)
	if err != nil {
		return token.Token{}, err
	}
	if err := session.CheckUsable(); err != nil {
		return token.Token{}, err
	}
	if err := s.checkParticipants(ctx, session); err != nil {
		return token.Token{}, err
	}
	return s.issuer.Issue(ctx, token.Subject{
		OrganizationID: session.OrganizationID(), PrincipalID: session.ID(), Kind: identity.ActorAgentSession,
		Audience: s.audiences, SessionID: session.SessionID(), SessionExpiresAt: session.ExpiresAt(),
	})
}

func (s *Service) checkParticipants(ctx context.Context, session *iam.AgentSession) error {
	agent, err := s.principals.Get(ctx, session.OrganizationID(), session.AgentPrincipalID())
	if err != nil {
		return err
	}
	if agent.Kind != iam.PrincipalAgent || agent.Status != iam.PrincipalActive {
		return fmt.Errorf("%w: a Session needs an active Agent", iam.ErrStatus)
	}
	delegator, err := s.principals.Get(ctx, session.OrganizationID(), session.DelegatorPrincipalID())
	if err != nil {
		return err
	}
	if (delegator.Kind != iam.PrincipalUser && delegator.Kind != iam.PrincipalServiceAccount) || delegator.Status != iam.PrincipalActive {
		return fmt.Errorf("%w: a Session needs an active user or service account as delegator", iam.ErrStatus)
	}
	return nil
}

// Revoke invalidates every token issued for the Session, including those
// held by workers that have lost their lease. Repeated calls are harmless.
func (s *Service) Revoke(ctx context.Context, org, principalID string) error {
	return s.writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		session, err := s.sessions.Get(ctx, org, principalID)
		if err != nil || session.Revoked() {
			return err
		}
		session.Revoke()
		changed, err := s.sessions.Revoke(ctx, session)
		if err != nil || !changed {
			return err
		}
		return s.writer.Events(ctx, iam.AggregateAgentSession, session.ID(), session)
	})
}
