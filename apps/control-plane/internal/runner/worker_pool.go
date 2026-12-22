// Package runner owns the Worker Pools that run Sessions for an Organization.
package runner

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/slug"
)

var (
	ErrInvalid   = errors.New("invalid worker pool")
	ErrNotFound  = errors.New("worker pool not found")
	ErrSlugTaken = errors.New("worker pool slug already in use")
	ErrArchived  = errors.New("worker pool is archived")
	providerName = regexp.MustCompile(`^[a-z0-9]+([.-][a-z0-9]+)*$`)
)

const (
	AggregateWorkerPool     = "runner.WorkerPool"
	EventWorkerPoolCreated  = "worker_pool.created"
	EventWorkerPoolUpdated  = "worker_pool.updated"
	EventWorkerPoolArchived = "worker_pool.archived"
	EventWorkerPoolRestored = "worker_pool.restored"
)

func init() { id.MustRegister(WorkerPool{}.Prefix(), AggregateWorkerPool) }

// WorkerPool's stable ID binds its workers and the Projects that select it.
// Renaming a pool never moves workers or changes their sandbox provider.
type WorkerPool struct {
	aggregate.Root
	state WorkerPoolSnapshot
}

type WorkerPoolSnapshot struct {
	ID              string     `json:"id"`
	OrganizationID  string     `json:"organization_id"`
	Slug            string     `json:"slug"`
	DisplayName     string     `json:"display_name"`
	SandboxProvider string     `json:"sandbox_provider"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	ArchivedAt      *time.Time `json:"archived_at"`
}

type CreateWorkerPoolInput struct {
	OrganizationID  string
	Slug            string
	DisplayName     string
	SandboxProvider string
}

func NewWorkerPool(in CreateWorkerPoolInput) (*WorkerPool, error) {
	if in.Slug == "" {
		in.Slug = slug.Create(in.DisplayName)
	}
	now := clock.Now()
	return newWorkerPool(WorkerPoolSnapshot{
		OrganizationID: in.OrganizationID, Slug: in.Slug, DisplayName: in.DisplayName,
		SandboxProvider: in.SandboxProvider, CreatedAt: now, UpdatedAt: now,
	}, nil)
}

func LoadWorkerPool(s WorkerPoolSnapshot) (*WorkerPool, error) {
	return newWorkerPool(s, &s.ID)
}

func newWorkerPool(s WorkerPoolSnapshot, storedID *string) (*WorkerPool, error) {
	root, err := aggregate.NewRoot(WorkerPool{}.Prefix(), storedID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if !id.Valid("org", s.OrganizationID) {
		return nil, fmt.Errorf("%w: invalid organization ID", ErrInvalid)
	}
	if err := slug.Validate(s.Slug); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := validateName(s.DisplayName); err != nil {
		return nil, err
	}
	if len(s.SandboxProvider) > 63 || !providerName.MatchString(s.SandboxProvider) {
		return nil, fmt.Errorf("%w: sandbox provider must be a lowercase provider name such as boat or exe.dev", ErrInvalid)
	}
	s.ID = root.ID()
	s.ArchivedAt = clock.CopyTime(s.ArchivedAt)
	p := &WorkerPool{Root: root, state: s}
	if p.IsNew() {
		p.record(EventWorkerPoolCreated)
	}
	return p, nil
}

func validateName(name string) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 255 {
		return fmt.Errorf("%w: display name must be 1-255 characters", ErrInvalid)
	}
	return nil
}

func (WorkerPool) Prefix() string             { return "wpl" }
func (p *WorkerPool) OrganizationID() string  { return p.state.OrganizationID }
func (p *WorkerPool) Slug() string            { return p.state.Slug }
func (p *WorkerPool) DisplayName() string     { return p.state.DisplayName }
func (p *WorkerPool) SandboxProvider() string { return p.state.SandboxProvider }
func (p *WorkerPool) Archived() bool          { return p.state.ArchivedAt != nil }
func (p *WorkerPool) Snapshot() WorkerPoolSnapshot {
	s := p.state
	s.ArchivedAt = clock.CopyTime(s.ArchivedAt)
	return s
}

func (p *WorkerPool) Rename(name string) error {
	if p.Archived() {
		return ErrArchived
	}
	if err := validateName(name); err != nil {
		return err
	}
	if p.state.DisplayName != name {
		p.state.DisplayName = name
		p.state.UpdatedAt = clock.Now()
		p.record(EventWorkerPoolUpdated)
	}
	return nil
}

func (p *WorkerPool) Archive() {
	if p.Archived() {
		return
	}
	now := clock.Now()
	p.state.ArchivedAt = &now
	p.state.UpdatedAt = now
	p.record(EventWorkerPoolArchived)
}

func (p *WorkerPool) Restore() {
	if !p.Archived() {
		return
	}
	p.state.ArchivedAt = nil
	p.state.UpdatedAt = clock.Now()
	p.record(EventWorkerPoolRestored)
}

type workerPoolEvent struct {
	name       string
	WorkerPool WorkerPoolSnapshot `json:"worker_pool"`
}

func (e workerPoolEvent) EventName() string { return "runner.v1." + e.name }
func (p *WorkerPool) record(name string) {
	p.RecordEvent(workerPoolEvent{name: name, WorkerPool: p.Snapshot()})
}
