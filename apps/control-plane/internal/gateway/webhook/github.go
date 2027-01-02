package webhook

import (
	"encoding/json"
	"strconv"
	"time"
)

// githubWebhook is the part of a GitHub webhook payload the gateway reads.
type githubWebhook struct {
	Action       string              `json:"action"`
	Installation *githubInstallation `json:"installation"`
	Repository   *githubRepository   `json:"repository"`
	PullRequest  *githubPullRequest  `json:"pull_request"`
	Issue        *githubIssue        `json:"issue"`
	Comment      *githubComment      `json:"comment"`
	Review       *githubComment      `json:"review"`
}

// githubIssue is what a conversation comment is on. GitHub sends the same event
// for issues and pull requests, and only a pull request has PullRequest.
type githubIssue struct {
	Number      int              `json:"number"`
	PullRequest *json.RawMessage `json:"pull_request"`
}

// githubComment is a comment, or a review with its text.
type githubComment struct {
	ID                int64       `json:"id"`
	InReplyTo         int64       `json:"in_reply_to_id"`
	HTMLURL           string      `json:"html_url"`
	Body              string      `json:"body"`
	AuthorAssociation string      `json:"author_association"`
	CreatedAt         time.Time   `json:"created_at"`
	SubmittedAt       time.Time   `json:"submitted_at"` // a review's
	Path              string      `json:"path"`
	Line              int         `json:"line"`
	StartLine         int         `json:"start_line"`
	DiffHunk          string      `json:"diff_hunk"`
	User              *githubUser `json:"user"`
}

type githubUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

type githubPullRequest struct {
	Number    int       `json:"number"`
	UpdatedAt time.Time `json:"updated_at"`
}

type githubInstallation struct {
	ID        int64     `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

type githubRepository struct {
	ID            int64     `json:"id"`
	FullName      string    `json:"full_name"`
	DefaultBranch string    `json:"default_branch"`
	Visibility    string    `json:"visibility"`
	Private       bool      `json:"private"`
	CloneURL      string    `json:"clone_url"`
	HTMLURL       string    `json:"html_url"`
	Archived      bool      `json:"archived"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// installationID returns the installation the payload belongs to, as a
// string, or "" when it names none.
func (p githubWebhook) installationID() string {
	if p.Installation == nil || p.Installation.ID == 0 {
		return ""
	}
	return strconv.FormatInt(p.Installation.ID, 10)
}
