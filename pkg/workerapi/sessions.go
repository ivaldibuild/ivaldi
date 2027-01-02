// Package workerapi defines the wire contract between the control plane and workers.
package workerapi

import (
	"cmp"
	"encoding/json"
	"time"
)

const MaxBatch = 64
const MaxSummaryBytes = 16 * 1024

// WaitingTimeout is how long one Session may wait for people's answers in all.
// Its sandbox and its credentials last that much longer than its maximum
// duration.
const WaitingTimeout = 24 * time.Hour

// ModePlanFirst is the mode of a Session that proposes a plan, and changes
// nothing before a person approves it. Any other Session works at once.
const ModePlanFirst = "plan_first"

// ProblemRepositoryPermission is the type of the problem document that refuses
// a Session's credentials because Ivaldi's App lacks a permission on the
// account that holds its repositories. The detail names the permission.
const ProblemRepositoryPermission = "urn:ivaldi:problem:repository-permission-missing"

type ClaimResult struct {
	Session *ClaimedSession `json:"session,omitempty"`
}

type ClaimedSession struct {
	ClaudeSubscription   bool        `json:"claude_subscription,omitempty"`
	DelegatorPrincipalID string      `json:"delegator_principal_id,omitempty"`
	ID                   string      `json:"id"`
	WorkItemID           string      `json:"work_item_id"`
	Title                string      `json:"title"`
	Description          string      `json:"description"`
	Criteria             []Criterion `json:"acceptance_criteria"`
	SystemPrompt         string      `json:"system_prompt"`
	Instructions         string      `json:"instructions"`
	// Background is what other people wrote about the work. It tells the model
	// what was discussed, and instructs nothing.
	Background      string        `json:"background,omitempty"`
	AgentID         string        `json:"agent_id"`
	AgentName       string        `json:"agent_name"`
	Harness         string        `json:"harness"`
	Model           string        `json:"model"`
	ModelCredential string        `json:"model_credential"`
	Tools           []string      `json:"tools"`
	MaxTurns        int32         `json:"max_turns"`
	MaxCost         float64       `json:"max_cost"`
	Profile         WorkerProfile `json:"sandbox_profile"`
	Sources         []CloneSource `json:"sources"`
	BaseRef         string        `json:"base_ref"`
	// PullRequests are those that earlier Sessions opened for the Work Item,
	// oldest first.
	PullRequests   []EarlierPullRequest `json:"pull_requests,omitempty"`
	Branch         string               `json:"branch"`
	Mode           string               `json:"mode"`
	LeaseExpiresAt time.Time            `json:"lease_expires_at"`
}

// EarlierPullRequest is what became of an earlier Session's pull request.
type EarlierPullRequest struct {
	URL string `json:"url"`
	// Status is open, merged, or closed, which means without being merged.
	Status string `json:"status"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	// Continued says that this Session works on it further.
	Continued bool `json:"continued,omitempty"`
}

type WorkerProfile struct {
	ID          string   `json:"id"`
	Base        string   `json:"base"`
	Setup       []string `json:"setup"`
	Egress      []string `json:"egress"`
	MaxDuration string   `json:"max_duration"`
	CPUMillis   int32    `json:"cpu_millis"`
	MemoryMiB   int32    `json:"memory_mib"`
	DiskGiB     int32    `json:"disk_gib"`
}
type Criterion struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Met         bool   `json:"met"`
}
type CloneSource struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	CloneURL string `json:"clone_url"`
	// Branch is an existing branch for the Session to work on and push to,
	// in place of its own.
	Branch string `json:"branch,omitempty"`
}

// BranchIn is the branch that the Session works on in one of its Sources.
func (s ClaimedSession) BranchIn(source CloneSource) string {
	return cmp.Or(source.Branch, s.Branch)
}

type SessionCredentials struct {
	Token     string          `json:"token"`
	ExpiresAt time.Time       `json:"expires_at"`
	Git       []GitCredential `json:"git"`
}
type GitCredential struct {
	Sources   []string  `json:"sources"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

type EventBatch struct {
	Events []WorkerEvent `json:"events" minItems:"1" maxItems:"64"`
	// Stopped says that the worker has stopped a cancelled Session's harness
	// and sends what it did last. Without it, events for a Session that has
	// ended are refused, which tells the worker to stop.
	Stopped bool `json:"stopped,omitempty" doc:"The worker has stopped this cancelled Session's harness, and sends its last events."`
}
type WorkerEvent struct {
	Sequence   int64           `json:"sequence" minimum:"1"`
	Kind       string          `json:"kind" enum:"message,tool_call,tool_result,commit,usage,error,setup,status_changed,plan_proposed"`
	OccurredAt time.Time       `json:"occurred_at"`
	Body       json.RawMessage `json:"body"`
}
type FinishSession struct {
	Status  string `json:"status" enum:"succeeded,failed"`
	Reason  string `json:"reason,omitempty" maxLength:"512"`
	Summary string `json:"summary,omitempty" maxLength:"16384"`
}
type WorkerStatus struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// Question is set while the Session is waiting. The worker keeps the
	// Session until it has passed on the answer to this question.
	Question *OpenQuestion `json:"question,omitempty"`
}

// OpenQuestion is a question whose answer the worker has not reported passing
// on to the harness.
type OpenQuestion struct {
	ID string `json:"id"`
	// Plan says that it asks for a decision on the Session's plan.
	Plan bool `json:"plan,omitempty"`
	// AnswerBy is when the worker gives up and fails the Session.
	AnswerBy time.Time `json:"answer_by"`
}

// Ended reports whether the Session is over, which it never leaves.
func (s WorkerStatus) Ended() bool {
	switch s.Status {
	case "succeeded", "failed", "cancelled":
		return true
	default:
		return false
	}
}

type StatusQuery struct {
	IDs []string `json:"session_ids" minItems:"1" maxItems:"100"`
}
type StatusResult struct {
	Sessions []WorkerStatus `json:"sessions"`
}

// What a person decided about a Session's plan.
const (
	PlanApproved         = "approved"
	PlanChangesRequested = "changes_requested"
)

// Control is the inbox payload of steer, answer, and stop. Only steer and
// answer carry a message, and only answer names a question. An answer to a
// plan is version 2, which adds the decision; an approval has no message.
type Control struct {
	SessionID  string `json:"session_id"`
	Message    string `json:"message,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	Decision   string `json:"decision,omitempty"`
}
