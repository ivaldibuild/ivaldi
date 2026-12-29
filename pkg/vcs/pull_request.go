package vcs

import "context"

// PullRequestInput describes a pull request to open. Head and Base are
// branches of the same repository.
type PullRequestInput struct {
	Head  string
	Base  string
	Title string
	Body  string
}

// PullRequest is a pull request at the provider.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Base   string `json:"base"`
}

// PullRequestStatus is where a pull request stands.
type PullRequestStatus string

const (
	PullRequestOpen   PullRequestStatus = "open"
	PullRequestMerged PullRequestStatus = "merged"
	// PullRequestClosed is closed without being merged. It can be reopened.
	PullRequestClosed PullRequestStatus = "closed"
)

// PullRequestState is what the provider says of a pull request now.
type PullRequestState struct {
	Status PullRequestStatus
	Title  string
	// MergeCommit is the commit the base branch pointed at after the merge.
	MergeCommit string
	// Landed are the commits a merge added to the base branch, oldest first.
	// A squash or a rebase makes new ones, so they need not be the commits
	// that the pull request was opened with.
	Landed []string
}

// PullRequests opens and reads pull requests in a provider's repositories.
type PullRequests interface {
	// Branch returns the commit a branch points at, or ErrNotFound when the
	// repository has no such branch.
	Branch(ctx context.Context, at Endpoint, repo Repository, name string) (string, error)
	// OpenPullRequest opens a pull request. When the head branch already has
	// an open one, it returns that one unchanged, so a call can be retried.
	OpenPullRequest(ctx context.Context, at Endpoint, repo Repository, in PullRequestInput) (PullRequest, error)
	// PullRequest reads a pull request, or fails with ErrNotFound.
	PullRequest(ctx context.Context, at Endpoint, repo Repository, number int) (PullRequestState, error)
}
