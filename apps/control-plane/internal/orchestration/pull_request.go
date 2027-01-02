package orchestration

import (
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// PullRequestCheckInterval is how often an open pull request is read from its
// provider when no webhook says that it changed.
const PullRequestCheckInterval = 15 * time.Minute

// PullRequest is one that a Session opened, usually settled long after the
// Session has ended.
type PullRequest struct {
	OrganizationID string
	SourceID       string
	Number         int
	SessionID      string
	// CurrentSessionID is the last Session that worked on it, which is another
	// one once a comment has started a follow-up.
	CurrentSessionID string
	WorkItemID       string
	URL              string
	Branch           string
	Base             string
	Status           vcs.PullRequestStatus
	MergeCommit      string
	OpenedAt         time.Time
	SettledAt        *time.Time
	NextCheckAt      time.Time
}

// NewPullRequest returns the record of one the Session has just opened.
func NewPullRequest(run *Session, sourceID string, opened vcs.PullRequest) *PullRequest {
	now := clock.Now()
	return &PullRequest{
		OrganizationID:   run.OrganizationID,
		SourceID:         sourceID,
		Number:           opened.Number,
		SessionID:        run.ID,
		CurrentSessionID: run.ID,
		WorkItemID:       run.WorkItemID,
		URL:              opened.URL,
		Branch:           run.BranchIn(sourceID),
		Base:             opened.Base,
		Status:           vcs.PullRequestOpen,
		OpenedAt:         now,
		NextCheckAt:      now.Add(PullRequestCheckInterval),
	}
}

// Observe applies what the provider says, and returns whether the status
// changed. A merge is final.
func (p *PullRequest) Observe(state vcs.PullRequestState) bool {
	if p.Status == state.Status || p.Status == vcs.PullRequestMerged {
		return false
	}
	now := clock.Now()
	p.Status = state.Status
	p.MergeCommit = state.MergeCommit
	p.SettledAt = &now
	if state.Status == vcs.PullRequestOpen {
		p.SettledAt = nil
		p.NextCheckAt = now.Add(PullRequestCheckInterval)
	}
	return true
}

// SessionPullRequestChanged says that a Session's pull request was merged,
// closed, or reopened, and what that did to its Work Item.
type SessionPullRequestChanged struct {
	SessionID      string                `json:"session_id"`
	WorkItemID     string                `json:"work_item_id"`
	SourceID       string                `json:"source_id"`
	Number         int                   `json:"number"`
	URL            string                `json:"url"`
	Status         vcs.PullRequestStatus `json:"status"`
	WorkItemStatus string                `json:"work_item_status"`
	// UnmetCriteria is how many acceptance criteria nobody has confirmed.
	UnmetCriteria int `json:"unmet_criteria"`
}

func (SessionPullRequestChanged) EventName() string {
	return "orchestration.v1.session.pull_request_changed"
}
