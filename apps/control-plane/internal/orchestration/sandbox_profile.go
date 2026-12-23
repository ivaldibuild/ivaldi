package orchestration

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

var ErrConflict = errors.New("orchestration conflict")

const PermissionSandboxProfileManage = "sandbox_profile.manage"

type SandboxResources struct {
	CPUMillis int32 `json:"cpu_millis,omitempty" minimum:"0"`
	MemoryMiB int32 `json:"memory_mib,omitempty" minimum:"0"`
	DiskGiB   int32 `json:"disk_gib,omitempty" minimum:"0"`
}

type SandboxProfile struct {
	ID             string           `json:"id"`
	OrganizationID string           `json:"organization_id"`
	ProjectID      string           `json:"project_id"`
	Name           string           `json:"name"`
	Base           string           `json:"base"`
	Resources      SandboxResources `json:"resources" gorm:"serializer:json"`
	Setup          []string         `json:"setup" gorm:"serializer:json"`
	Egress         []string         `json:"egress" gorm:"serializer:json"`
	MaxDuration    string           `json:"max_duration"`
	CreatedAt      time.Time        `json:"created_at" gorm:"autoCreateTime:false"`
	UpdatedAt      time.Time        `json:"updated_at" gorm:"autoUpdateTime:false"`
	ArchivedAt     *time.Time       `json:"archived_at"`
}

func (SandboxProfile) Prefix() string { return "sbp" }

type ProfileInput struct {
	Name        string           `json:"name" minLength:"1" maxLength:"255"`
	Base        string           `json:"base" minLength:"1" maxLength:"1024"`
	Resources   SandboxResources `json:"resources,omitempty"`
	Setup       []string         `json:"setup,omitempty" maxItems:"128"`
	Egress      []string         `json:"egress,omitempty" maxItems:"256"`
	MaxDuration string           `json:"max_duration,omitempty" doc:"Go duration, defaults to 4h and cannot exceed 24h"`
}

type ProfilePatch struct {
	Name        *string           `json:"name,omitempty" minLength:"1" maxLength:"255"`
	Base        *string           `json:"base,omitempty" minLength:"1" maxLength:"1024"`
	Resources   *SandboxResources `json:"resources,omitempty"`
	Setup       *[]string         `json:"setup,omitempty" maxItems:"128"`
	Egress      *[]string         `json:"egress,omitempty" maxItems:"256"`
	MaxDuration *string           `json:"max_duration,omitempty"`
}

func NewSandboxProfile(org, project string, in ProfileInput) (*SandboxProfile, error) {
	if in.MaxDuration == "" {
		in.MaxDuration = "4h"
	}
	now := clock.Now()
	p := &SandboxProfile{ID: id.New("sbp"), OrganizationID: org, ProjectID: project, Name: in.Name, Base: in.Base,
		Resources: in.Resources, Setup: append([]string{}, in.Setup...), Egress: append([]string{}, in.Egress...), MaxDuration: in.MaxDuration, CreatedAt: now, UpdatedAt: now}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *SandboxProfile) Patch(in ProfilePatch) (bool, error) {
	if p.ArchivedAt != nil {
		return false, ErrConflict
	}
	next := *p
	if in.Name != nil {
		next.Name = *in.Name
	}
	if in.Base != nil {
		next.Base = *in.Base
	}
	if in.Resources != nil {
		next.Resources = *in.Resources
	}
	if in.Setup != nil {
		next.Setup = append([]string{}, (*in.Setup)...)
	}
	if in.Egress != nil {
		next.Egress = append([]string{}, (*in.Egress)...)
	}
	if in.MaxDuration != nil {
		next.MaxDuration = *in.MaxDuration
	}
	if err := next.validate(); err != nil {
		return false, err
	}
	// Compare after validation trims strings and normalizes durations.
	if next.Name == p.Name && next.Base == p.Base && next.Resources == p.Resources &&
		next.MaxDuration == p.MaxDuration && slices.Equal(next.Setup, p.Setup) && slices.Equal(next.Egress, p.Egress) {
		return false, nil
	}
	next.UpdatedAt = clock.Now()
	*p = next
	return true, nil
}

func (p *SandboxProfile) validate() error {
	p.Name = strings.TrimSpace(p.Name)
	p.Base = strings.TrimSpace(p.Base)
	if p.Name == "" || len(p.Name) > 255 || p.Base == "" || len(p.Base) > 1024 {
		return NewErrInvalidInput("a Sandbox Profile needs a name and base")
	}
	d, err := time.ParseDuration(p.MaxDuration)
	if err != nil || d < time.Second || d > 24*time.Hour || d%time.Second != 0 {
		return NewErrInvalidInput("max_duration must be a positive whole number of seconds up to 24h")
	}
	p.MaxDuration = d.String()
	if p.Resources.CPUMillis < 0 || p.Resources.MemoryMiB < 0 || p.Resources.DiskGiB < 0 {
		return NewErrInvalidInput("sandbox resources cannot be negative")
	}
	if len(p.Setup) > 128 || len(p.Egress) > 256 {
		return NewErrInvalidInput("too many setup commands or egress hosts")
	}
	for _, cmd := range p.Setup {
		if strings.TrimSpace(cmd) == "" || len(cmd) > 16384 {
			return NewErrInvalidInput("invalid setup command")
		}
	}
	for _, host := range p.Egress {
		if host == "" || len(host) > 253 || strings.ContainsAny(host, " /:*?#@\t\r\n") {
			return NewErrInvalidInput("egress must contain host names")
		}
	}
	return nil
}

func (p *SandboxProfile) SetArchived(archive bool) bool {
	if archive == (p.ArchivedAt != nil) {
		return false
	}
	now := clock.Now()
	p.UpdatedAt = now
	p.ArchivedAt = nil
	if archive {
		p.ArchivedAt = &now
	}
	return true
}
