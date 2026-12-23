package sessions

import (
	"context"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/versioncontrol"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func (s *Service) source(ctx context.Context, run *o.Session, id string) (*versioncontrol.Source, error) {
	src, err := s.d.Sources.GetSource(ctx, run.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	if src.ProjectID() != run.ProjectID || src.Archived() || src.UpstreamArchivedAt() != nil {
		return nil, errInvalidSpec
	}
	return src, nil
}

type installation struct {
	endpoint     vcs.Endpoint
	sources      []string
	repositories []string
}

// Only persisted Sources select the repositories and installation.
func (s *Service) installations(ctx context.Context, run *o.Session) (map[string]*installation, error) {
	groups := make(map[string]*installation)
	for _, id := range run.Sources {
		if s.d.Connections == nil || s.d.GitTokens == nil {
			return nil, o.ErrConflict
		}
		src, err := s.source(ctx, run, id)
		if err != nil {
			return nil, err
		}
		group := groups[src.ConnectionID()]
		if group == nil {
			conn, err := s.d.Connections.GetConnection(ctx, run.OrganizationID, src.ConnectionID())
			if err != nil {
				return nil, err
			}
			if err := conn.CheckControlPlaneLookup(); err != nil {
				return nil, err
			}
			group = &installation{endpoint: conn.Endpoint()}
			groups[src.ConnectionID()] = group
		}
		group.sources = append(group.sources, id)
		group.repositories = append(group.repositories, src.ExternalRepositoryID())
	}
	return groups, nil
}

func (s *Service) Credentials(ctx context.Context, who identity.Caller, id string) (*w.SessionCredentials, error) {
	var groups map[string]*installation
	result := &w.SessionCredentials{Git: []w.GitCredential{}}
	// IAM checks that the Session and its participants can still act before
	// we request any repository credentials.
	err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		current, err := s.owned(ctx, who, id, true)
		if err != nil {
			return err
		}
		if current.Status.Terminal() {
			return o.ErrConflict
		}
		groups, err = s.installations(ctx, current)
		if err != nil {
			return err
		}
		issued, err := s.d.Identities.Issue(workerDecision(ctx), who.Actor, current.OrganizationID, current.PrincipalID)
		if err != nil {
			return err
		}
		result.Token = issued.Value
		result.ExpiresAt = issued.ExpiresAt
		return nil
	})
	if err != nil {
		return nil, err
	}
	// GitHub calls must not block heartbeats or cancellation on the Session lock.
	for _, group := range groups {
		token, expiry, err := s.d.GitTokens.ScopedInstallationToken(ctx, group.endpoint, group.repositories)
		if err != nil {
			return nil, err
		}
		if err := s.d.Writer.AuditRecord(workerDecision(ctx), audit.Event{Type: "session.git_token_issued", Actor: who.Actor, OrganizationID: who.OrganizationID, ResourceID: id,
			After: struct {
				Sources   []string  `json:"sources"`
				ExpiresAt time.Time `json:"expires_at"`
			}{group.sources, expiry}}); err != nil {
			return nil, err
		}
		result.Git = append(result.Git, w.GitCredential{Sources: group.sources, Token: token, ExpiresAt: expiry})
	}
	if len(groups) > 0 {
		// A cancellation or lease expiry can race with the provider call.
		current, err := s.owned(ctx, who, id, false)
		if err != nil {
			return nil, err
		}
		if current.Status.Terminal() {
			return nil, o.ErrConflict
		}
	}
	return result, nil
}
