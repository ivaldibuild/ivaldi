package orchestration

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/slug"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	PermissionSessionCreate = "session.create"
	PermissionSessionRead   = "session.read"
	PermissionSessionManage = "session.manage"
	WorkAvailable           = runner.WorkAvailable
	InvalidSpec             = "invalid_spec"

	ModeDirect    = "direct"
	ModePlanFirst = workerapi.ModePlanFirst

	TriggerPerson  = "person"
	TriggerComment = "comment"

	// MaxBackgroundBytes is how much of a discussion a Session gets.
	MaxBackgroundBytes = 32 * 1024
)

var ErrNoWorker = errors.New("no available worker in this pool supports work_available v1")

func init() {
	id.MustRegister(Session{}.Prefix(), "orchestration.Session")
	id.MustRegister(SandboxProfile{}.Prefix(), "orchestration.SandboxProfile")
}

type SessionStatus string

const (
	Queued       SessionStatus = "queued"
	Provisioning SessionStatus = "provisioning"
	Running      SessionStatus = "running"
	Waiting      SessionStatus = "waiting"
	Succeeded    SessionStatus = "succeeded"
	Failed       SessionStatus = "failed"
	Cancelled    SessionStatus = "cancelled"
)

func (s SessionStatus) Terminal() bool { return s == Succeeded || s == Failed || s == Cancelled }

type StartSessionInput struct {
	ClaudeSubscription bool     `json:"claude_subscription,omitempty" doc:"Confirm use of the caller's personal Claude subscription. Must match the Agent."`
	AgentID            string   `json:"agent_id" minLength:"1"`
	Instructions       string   `json:"instructions,omitempty" maxLength:"16384"`
	Sources            []string `json:"sources,omitempty" maxItems:"100"`
	BaseRef            string   `json:"base_ref,omitempty" maxLength:"255"`
	Mode               string   `json:"mode,omitempty" enum:"direct,plan_first" doc:"With plan_first, the Session proposes a plan and changes nothing before a person approves it"`
	WorkerPoolID       string   `json:"worker_pool_id,omitempty" doc:"The pool to run on instead of the Project's; needs worker_pool.manage"`
}

type Session struct {
	ID                   string   `json:"id"`
	OrganizationID       string   `json:"organization_id"`
	WorkspaceID          string   `json:"workspace_id"`
	ProjectID            string   `json:"project_id"`
	WorkItemID           string   `json:"work_item_id"`
	AgentID              string   `json:"agent_id"`
	PrincipalID          string   `json:"principal_id"`
	DelegatorPrincipalID string   `json:"delegator_principal_id"`
	Trigger              string   `json:"trigger" enum:"person,comment" doc:"Whether someone started it in Ivaldi or with a comment at a provider"`
	TriggerURL           string   `json:"trigger_url,omitempty" doc:"The comment that started it"`
	Sources              []string `json:"sources" gorm:"serializer:json"`
	BaseRef              string   `json:"base_ref"`
	Branch               string   `json:"branch"`
	// Continues are the open pull requests whose branches the Session works
	// on, at most one for each Source.
	Continues    []ContinuedPullRequest `json:"continues" gorm:"serializer:json"`
	Instructions string                 `json:"instructions"`
	// Background is what other people wrote, which instructs nobody.
	Background         string     `json:"-"`
	Mode               string     `json:"mode" enum:"direct,plan_first"`
	WorkerPoolID       string     `json:"worker_pool_id"`
	WorkerPrincipalID  string     `json:"worker_principal_id,omitempty"`
	LeaseExpiresAt     *time.Time `json:"lease_expires_at,omitempty"`
	LastWorkerSequence int64      `json:"-"`
	Summary            string     `json:"summary,omitempty"`
	SandboxProfileID   string     `json:"sandbox_profile_id"`
	// Frozen when queued. The worker gets these through its claim.
	AgentConfig        AgentConfigSnapshot `json:"-" gorm:"serializer:json"`
	SandboxProfile     SandboxProfile      `json:"-" gorm:"serializer:json"`
	ClaudeSubscription bool                `json:"claude_subscription,omitempty" gorm:"-"`
	Harness            string              `json:"harness" gorm:"-"`
	Model              string              `json:"model" gorm:"-"`
	Tools              []string            `json:"tools" gorm:"-" doc:"Ivaldi's own tools that the Session may call"`
	Status             SessionStatus       `json:"status" enum:"queued,provisioning,running,waiting,succeeded,failed,cancelled"`
	StatusReason       string              `json:"status_reason,omitempty"`
	// Question is the last one the Session asked, or its last plan.
	Question       *Question  `json:"question,omitempty" gorm:"serializer:json"`
	WaitedSeconds  int64      `json:"-"` // for answers, before Question
	PlanApprovedAt *time.Time `json:"plan_approved_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at" gorm:"autoCreateTime:false"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
}

func (Session) Prefix() string { return "ses" }

type SessionSpec struct {
	OrganizationID, WorkspaceID, ProjectID, WorkItemID, Title string
	DelegatorPrincipalID, WorkerPoolID                        string
	Config                                                    AgentConfigSnapshot
	Profile                                                   SandboxProfile
	FollowUp                                                  *FollowUp
}

func NewSession(spec SessionSpec, in StartSessionInput) (*Session, error) {
	if spec.Config.ClaudeSubscription != in.ClaudeSubscription {
		return nil, NewErrInvalidInput("confirm the Agent's Claude subscription setting before starting the Session")
	}
	mode := cmp.Or(in.Mode, ModeDirect)
	if mode != ModeDirect && mode != ModePlanFirst {
		return nil, NewErrInvalidInput("invalid Session mode")
	}
	if len(in.Instructions) > 16384 || len(in.BaseRef) > 255 || strings.HasPrefix(in.BaseRef, "-") || strings.ContainsAny(in.BaseRef, " \n\r\t") {
		return nil, NewErrInvalidInput("invalid instructions or base ref")
	}
	if len(in.Sources) > 100 {
		return nil, NewErrInvalidInput("too many Sources")
	}
	for i, source := range in.Sources {
		if source == "" || slices.Contains(in.Sources[:i], source) {
			return nil, NewErrInvalidInput("Sources must be distinct")
		}
	}
	if spec.OrganizationID == "" || spec.WorkspaceID == "" || spec.ProjectID == "" || spec.WorkItemID == "" ||
		spec.WorkerPoolID == "" || spec.DelegatorPrincipalID == "" || spec.Config.AgentID != in.AgentID ||
		spec.Config.OrganizationID != spec.OrganizationID || in.AgentID == "" || spec.Profile.ID == "" ||
		spec.Profile.ProjectID != spec.ProjectID || spec.Profile.OrganizationID != spec.OrganizationID || spec.Profile.ArchivedAt != nil {
		return nil, NewErrInvalidInput("a Session needs a Work Item, Agent, delegator, pool and active Project profile")
	}
	followUp := FollowUp{}
	trigger := TriggerPerson
	if spec.FollowUp != nil {
		followUp, trigger = *spec.FollowUp, TriggerComment
	}
	if len(followUp.Background) > MaxBackgroundBytes {
		return nil, NewErrInvalidInput("the background is too long")
	}
	sid := id.New("ses")
	return &Session{
		ID: sid, OrganizationID: spec.OrganizationID, WorkspaceID: spec.WorkspaceID, ProjectID: spec.ProjectID, WorkItemID: spec.WorkItemID,
		AgentID: in.AgentID, DelegatorPrincipalID: spec.DelegatorPrincipalID, Trigger: trigger, TriggerURL: followUp.CommentURL,
		Continues: append([]ContinuedPullRequest{}, followUp.Continues...), Background: followUp.Background,
		Sources: append([]string{}, in.Sources...), BaseRef: cmp.Or(in.BaseRef, "HEAD"), Branch: "ivaldi/" + sid + "/" + cmp.Or(slug.Create(spec.Title), "work"),
		Instructions: in.Instructions, Mode: mode, WorkerPoolID: spec.WorkerPoolID, SandboxProfileID: spec.Profile.ID,
		SandboxProfile: spec.Profile, AgentConfig: spec.Config, ClaudeSubscription: spec.Config.ClaudeSubscription, Harness: spec.Config.Harness, Model: spec.Config.Model, Tools: spec.Config.Tools,
		Status: Queued, CreatedAt: clock.Now(),
	}, nil
}

func (s *Session) Transition(next SessionStatus, reason string) error {
	allowed := next == Cancelled && !s.Status.Terminal() ||
		s.Status == Queued && (next == Provisioning || next == Failed && reason == InvalidSpec) ||
		s.Status == Provisioning && (next == Running || next == Failed) ||
		s.Status == Running && (next == Waiting || next == Failed || next == Succeeded) ||
		s.Status == Waiting && (next == Running || next == Failed)
	if !allowed {
		return ErrConflict
	}
	if next == Failed && strings.TrimSpace(reason) == "" {
		return NewErrInvalidInput("a failed Session requires a reason")
	}
	now := clock.Now()
	if next == Provisioning {
		s.StartedAt = &now
	}
	if next.Terminal() {
		s.EndedAt = &now
		s.LeaseExpiresAt = nil
	}
	s.Status = next
	s.StatusReason = reason
	return nil
}

type SessionEvent struct {
	OrganizationID string          `json:"-"`
	SessionID      string          `json:"session_id"`
	Sequence       int64           `json:"sequence"`
	Kind           string          `json:"kind"`
	OccurredAt     time.Time       `json:"occurred_at"`
	Body           json.RawMessage `json:"body" gorm:"type:jsonb"`
}

// SessionStatusChanged also goes to the outbox. Conversation bodies never do.
type SessionStatusChanged struct {
	SessionID  string        `json:"session_id"`
	WorkItemID string        `json:"work_item_id"`
	Status     SessionStatus `json:"status"`
	Reason     string        `json:"reason,omitempty"`
}

func (SessionStatusChanged) EventName() string { return "orchestration.v1.session.status_changed" }
