package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// Verifier checks the Session binding and live participant status even for API
// operations that only authenticate the caller. Other JWTs pass through.
type Verifier struct {
	AccessTokens identity.Verifier
	Sessions     iam.AgentSessionRepository
}

func (v Verifier) Verify(ctx context.Context, raw string) (*identity.Claims, error) {
	claims, err := v.AccessTokens.Verify(ctx, raw)
	if err != nil || claims.Kind != identity.ActorAgentSession {
		return claims, err
	}
	session, err := v.Sessions.Get(ctx, claims.OrganizationID, claims.Subject)
	if errors.Is(err, iam.ErrNotFound) {
		return nil, identity.ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("read Session identity: %w", err)
	}
	if session.SessionID() != claims.SessionID {
		return nil, identity.ErrInvalidToken
	}
	if err := session.CheckUsable(); err != nil {
		if errors.Is(err, iam.ErrExpired) {
			return nil, identity.ErrTokenExpired
		}
		return nil, identity.ErrInvalidToken
	}
	if err := v.Sessions.CheckParticipants(ctx, session); err != nil {
		if errors.Is(err, iam.ErrStatus) {
			return nil, identity.ErrInvalidToken
		}
		return nil, fmt.Errorf("check Session participants: %w", err)
	}
	return claims, nil
}
