package sessions

import (
	"context"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/audit"
	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

func (s *Service) GetProfile(ctx context.Context, who identity.Caller, id string) (*o.SandboxProfile, error) {
	p, err := s.d.Store.Profile(ctx, who.OrganizationID, id, false)
	if err != nil {
		return nil, err
	}
	if _, err := s.allow(ctx, who, p.ProjectID, o.PermissionSessionRead, "sandbox_profile.read"); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Service) ListProfiles(ctx context.Context, who identity.Caller, project string, archived bool, page pagination.Query) (*pagination.Result[o.SandboxProfile], error) {
	if _, err := s.allow(ctx, who, project, o.PermissionSessionRead, "sandbox_profile.list"); err != nil {
		return nil, err
	}
	return s.d.Store.Profiles(ctx, who.OrganizationID, project, archived, page)
}

func (s *Service) CreateProfile(ctx context.Context, who identity.Caller, project string, in o.ProfileInput) (*o.SandboxProfile, error) {
	ctx, err := s.allow(ctx, who, project, o.PermissionSandboxProfileManage, "sandbox_profile.create")
	if err != nil {
		return nil, err
	}
	p, err := o.NewSandboxProfile(who.OrganizationID, project, in)
	if err != nil {
		return nil, err
	}
	err = s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.activeProject(ctx, who.OrganizationID, project); err != nil {
			return err
		}
		if err := s.d.Store.InsertProfile(ctx, p); err != nil {
			return err
		}
		return s.d.Writer.AuditRecord(ctx, audit.Event{Type: "sandbox_profile.created", OrganizationID: who.OrganizationID, ResourceID: p.ID, Actor: who.Actor, After: p})
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Service) UpdateProfile(ctx context.Context, who identity.Caller, id string, patch o.ProfilePatch) (*o.SandboxProfile, error) {
	return s.changeProfile(ctx, who, id, "sandbox_profile.update", "sandbox_profile.updated", func(p *o.SandboxProfile) (bool, error) {
		return true, p.Patch(patch)
	})
}

func (s *Service) ArchiveProfile(ctx context.Context, who identity.Caller, id string, archive bool) (*o.SandboxProfile, error) {
	action, event := "sandbox_profile.archive", "sandbox_profile.archived"
	if !archive {
		action, event = "sandbox_profile.restore", "sandbox_profile.restored"
	}
	return s.changeProfile(ctx, who, id, action, event, func(p *o.SandboxProfile) (bool, error) { return p.SetArchived(archive), nil })
}

func (s *Service) changeProfile(ctx context.Context, who identity.Caller, id, action, event string, apply func(*o.SandboxProfile) (bool, error)) (*o.SandboxProfile, error) {
	var p *o.SandboxProfile
	err := s.d.Writer.Tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		p, err = s.d.Store.Profile(ctx, who.OrganizationID, id, true)
		if err != nil {
			return err
		}
		ctx, err = s.allow(ctx, who, p.ProjectID, o.PermissionSandboxProfileManage, action)
		if err != nil {
			return err
		}
		if err := s.activeProject(ctx, who.OrganizationID, p.ProjectID); err != nil {
			return err
		}
		before := *p
		if changed, err := apply(p); err != nil || !changed {
			return err
		}
		if err := s.d.Store.UpdateProfile(ctx, p); err != nil {
			return err
		}
		return s.d.Writer.AuditRecord(ctx, audit.Event{Type: event, OrganizationID: who.OrganizationID, ResourceID: id, Actor: who.Actor, Before: before, After: p})
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}
