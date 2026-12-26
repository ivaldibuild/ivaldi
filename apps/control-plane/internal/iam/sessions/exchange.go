package sessions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam/token"
	"github.com/ivaldibuild/ivaldi/pkg/authorization"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// exchangedTokenTTL is how long a token that a Session's token was traded for
// lasts. The gateway trades again when it needs another.
const exchangedTokenTTL = 5 * time.Minute

type tokenExchange struct {
	sessions   *Service
	verifier   identity.Verifier
	authorizer authorization.Authorizer
}

// NewTokenExchange lets a platform workload that holds
// iam.PermissionSessionTokenExchange trade a Session's token for one that only
// the API accepts. The verifier is the API's chain: it authenticates the
// workload, and refuses the token of a Session that has ended.
func NewTokenExchange(s *Service, v identity.Verifier, a authorization.Authorizer) (iam.SessionTokenExchange, error) {
	if s == nil || v == nil || a == nil {
		return nil, errors.New("sessions: the token exchange needs the Session service, a verifier and an authorizer")
	}
	return &tokenExchange{sessions: s, verifier: v, authorizer: a}, nil
}

func (e *tokenExchange) ExchangeSessionToken(ctx context.Context, clientCredential string, req iam.TokenExchangeRequest) (*iam.TokenExchangeResponse, error) {
	client, err := e.verifier.Verify(ctx, clientCredential)
	if refused(err) {
		return nil, &iam.OAuthError{Code: iam.OAuthInvalidClient, Description: "the client's credential is not valid"}
	}
	if err != nil {
		return nil, fmt.Errorf("verify the token exchange's client: %w", err)
	}
	decision, err := e.authorizer.Authorize(ctx, authorization.Request{
		Actor:      client.Actor(),
		Permission: iam.PermissionSessionTokenExchange,
		ResourceID: authorization.PlatformResource,
		Action:     iam.PermissionSessionTokenExchange,
	})
	if err != nil {
		return nil, fmt.Errorf("authorize the token exchange: %w", err)
	}
	if decision.Outcome != authorization.OutcomeAllow {
		return nil, &iam.OAuthError{Code: iam.OAuthUnauthorizedClient, Description: "the client may not exchange Session tokens"}
	}

	subject, err := e.subject(ctx, req)
	if err != nil {
		return nil, err
	}
	expires := clock.Now().Add(exchangedTokenTTL)
	if subject.ExpiresAt.Before(expires) {
		expires = subject.ExpiresAt
	}
	issued, err := e.sessions.issue(
		authorization.WithDecision(ctx, "", decision), client.Actor(), iam.EventAgentSessionTokenExchanged,
		token.Subject{
			OrganizationID:   subject.OrganizationID,
			PrincipalID:      subject.Subject,
			Kind:             identity.ActorAgentSession,
			Audience:         e.sessions.audiences[:1],
			SessionID:        subject.SessionID,
			SessionExpiresAt: expires,
		})
	if errors.Is(err, identity.ErrTokenExpired) {
		return nil, invalidSubject
	}
	if err != nil {
		return nil, err
	}
	return &iam.TokenExchangeResponse{
		AccessToken:     issued.Value,
		IssuedTokenType: iam.TokenTypeAccessToken,
		TokenType:       "Bearer",
		ExpiresIn:       int(issued.ExpiresAt.Sub(clock.Now()).Seconds()),
	}, nil
}

var invalidSubject = &iam.OAuthError{Code: iam.OAuthInvalidGrant, Description: "the subject token is not a live Session's token for this client"}

// subject verifies the token being traded. It must name one of the additional
// audiences, which are the gateway's, so an exchanged token cannot be traded
// again.
func (e *tokenExchange) subject(ctx context.Context, req iam.TokenExchangeRequest) (*identity.Claims, error) {
	if req.SubjectToken == "" || req.SubjectTokenType != iam.TokenTypeAccessToken {
		return nil, &iam.OAuthError{Code: iam.OAuthInvalidRequest, Description: "subject_token must be an access token, with its subject_token_type"}
	}
	if identity.HasInternalCredentialPrefix(req.SubjectToken) {
		return nil, invalidSubject
	}
	claims, err := e.verifier.Verify(ctx, req.SubjectToken)
	if refused(err) {
		return nil, invalidSubject
	}
	if err != nil {
		return nil, fmt.Errorf("verify the subject token: %w", err)
	}
	if claims.Kind != identity.ActorAgentSession || !slices.ContainsFunc(e.sessions.audiences[1:], claims.HasAudience) {
		return nil, invalidSubject
	}
	return claims, nil
}

func refused(err error) bool {
	return errors.Is(err, identity.ErrInvalidToken) || errors.Is(err, identity.ErrTokenExpired)
}
