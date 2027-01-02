package vcs

import (
	"context"
	"time"
)

// CommentKind is where on a pull request a comment is. A provider numbers the
// comments of each kind apart.
type CommentKind string

const (
	// CommentConversation is in the pull request's conversation.
	CommentConversation CommentKind = "conversation"
	// CommentReview is the text of a review as a whole.
	CommentReview CommentKind = "review"
	// CommentLine is on lines of the change.
	CommentLine CommentKind = "line"
)

// Comment is what a person wrote on a pull request.
type Comment struct {
	Kind       CommentKind   `json:"kind"`
	ExternalID string        `json:"external_id"`
	URL        string        `json:"url"`
	Body       string        `json:"body"`
	Author     CommentAuthor `json:"author"`
	// Thread is the external ID of the comment that starts the thread of a
	// comment on lines, which may be this one. Replies go to it.
	Thread string `json:"thread,omitempty"`
	// Path, Line, StartLine and DiffHunk say what a comment on lines is about.
	// Line is zero when the lines are gone from the change.
	Path      string    `json:"path,omitempty"`
	Line      int       `json:"line,omitempty"`
	StartLine int       `json:"start_line,omitempty"`
	DiffHunk  string    `json:"diff_hunk,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// CommentAuthor is an account at the provider.
type CommentAuthor struct {
	// ExternalID stays the same when the account is renamed.
	ExternalID string `json:"external_id"`
	Login      string `json:"login"`
	// Belongs says that the account is a member of the organization that owns
	// the repository, its owner, or a collaborator.
	Belongs bool `json:"belongs"`
}

// Discussion is a pull request's description and its latest comments.
type Discussion struct {
	Title    string
	Body     string
	Author   string
	Comments []Comment // oldest first
}

// PullRequestComments reads and writes what people say on pull requests.
type PullRequestComments interface {
	// Discussion returns the description and the latest comments.
	Discussion(ctx context.Context, at Endpoint, repo Repository, number int) (Discussion, error)
	// ReviewComments returns the comments on lines that belong to a review.
	ReviewComments(ctx context.Context, at Endpoint, repo Repository, number int, reviewID string) ([]Comment, error)
	// Reply adds a comment to the pull request. With thread, a
	// comment on lines' Thread, it goes there.
	Reply(ctx context.Context, at Endpoint, repo Repository, number int, thread, body string) error
}
