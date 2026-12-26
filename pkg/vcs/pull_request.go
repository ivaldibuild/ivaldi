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

// PullRequests opens pull requests in a provider's repositories.
type PullRequests interface {
	// Branch returns the commit a branch points at, or ErrNotFound when the
	// repository has no such branch.
	Branch(ctx context.Context, at Endpoint, repo Repository, name string) (string, error)
	// OpenPullRequest opens a pull request. When the head branch already has
	// an open one, it returns that one unchanged, so a call can be retried.
	OpenPullRequest(ctx context.Context, at Endpoint, repo Repository, in PullRequestInput) (PullRequest, error)
}
