package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// Branch returns the commit a branch points at.
func (c *Client) Branch(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, name string) (string, error) {
	token, path, err := c.repository(ctx, at, repo)
	if err != nil {
		return "", err
	}
	// Git allows no ref with "..", and one here would leave the repository.
	if name == "" || strings.Contains(name, "..") {
		return "", vcs.ErrNotFound
	}
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := c.get(ctx, token, path+"/git/ref/heads/"+escapeRef(name), &ref); err != nil {
		return "", err
	}
	if ref.Object.SHA == "" {
		return "", fmt.Errorf("%w: branch %s", vcs.ErrNotFound, name)
	}
	return ref.Object.SHA, nil
}

type pullRequestResponse struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Base    struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (r pullRequestResponse) pullRequest() vcs.PullRequest {
	return vcs.PullRequest{Number: r.Number, URL: r.HTMLURL, Base: r.Base.Ref}
}

// OpenPullRequest opens a pull request, or returns the open one that the head
// branch already has. The App needs write access to pull requests.
func (c *Client) OpenPullRequest(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, in vcs.PullRequestInput) (vcs.PullRequest, error) {
	token, path, err := c.repository(ctx, at, repo)
	if err != nil {
		return vcs.PullRequest{}, err
	}
	owner, _, _ := strings.Cut(repo.FullName, "/")
	query := url.Values{"state": {"open"}, "head": {owner + ":" + in.Head}}
	var open []pullRequestResponse
	if err := c.get(ctx, token, path+"/pulls?"+query.Encode(), &open); err != nil {
		return vcs.PullRequest{}, err
	}
	if len(open) > 0 {
		return open[0].pullRequest(), nil
	}

	body, err := json.Marshal(map[string]string{
		"title": in.Title,
		"body":  in.Body,
		"head":  in.Head,
		"base":  in.Base,
	})
	if err != nil {
		return vcs.PullRequest{}, fmt.Errorf("github: encode the pull request: %w", err)
	}
	var created pullRequestResponse
	if err := c.do(ctx, http.MethodPost, token, body, path+"/pulls", &created); err != nil {
		return vcs.PullRequest{}, err
	}
	return created.pullRequest(), nil
}

// maxLandedCommits is GitHub's largest page of commits. A pull request with
// more reports only its merge commit.
const maxLandedCommits = 100

// PullRequest reads a pull request and, once it is merged, the commits that
// landed on its base branch.
func (c *Client) PullRequest(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, number int) (vcs.PullRequestState, error) {
	token, path, err := c.repository(ctx, at, repo)
	if err != nil {
		return vcs.PullRequestState{}, err
	}
	var pull struct {
		Title          string `json:"title"`
		State          string `json:"state"`
		Merged         bool   `json:"merged"`
		MergeCommitSHA string `json:"merge_commit_sha"`
		Commits        int    `json:"commits"`
	}
	pullPath := fmt.Sprintf("%s/pulls/%d", path, number)
	if err := c.get(ctx, token, pullPath, &pull); err != nil {
		return vcs.PullRequestState{}, err
	}
	state := vcs.PullRequestState{Status: vcs.PullRequestOpen, Title: pull.Title}
	switch {
	case pull.Merged:
		state.Status = vcs.PullRequestMerged
	case pull.State == "closed":
		state.Status = vcs.PullRequestClosed
	}
	// Until the merge, merge_commit_sha is only a test merge.
	if !pull.Merged || pull.MergeCommitSHA == "" {
		return state, nil
	}
	state.MergeCommit = pull.MergeCommitSHA
	state.Landed = []string{pull.MergeCommitSHA}
	if pull.Commits > maxLandedCommits {
		return state, nil
	}
	page := fmt.Sprintf("per_page=%d", maxLandedCommits)
	var proposed, onBase []commitResponse
	if err := c.get(ctx, token, pullPath+"/commits?"+page, &proposed); err != nil {
		return vcs.PullRequestState{}, err
	}
	if err := c.get(ctx, token, path+"/commits?"+page+"&sha="+url.QueryEscape(pull.MergeCommitSHA), &onBase); err != nil {
		return vcs.PullRequestState{}, err
	}
	state.Landed = landed(proposed, onBase, pull.MergeCommitSHA)
	return state, nil
}

// landed returns the commits a merge added to the base branch. proposed are
// the pull request's own, oldest first, and onBase the base branch's from the
// merge commit back.
//
// GitHub doesn't say how it merged. A merge commit has two parents and brings
// the pull request's own commits with it. A rebase copies each commit with its
// message. Anything else is a squash, which made only the merge commit.
func landed(proposed, onBase []commitResponse, mergeCommit string) []string {
	if len(onBase) > 0 && len(onBase[0].Parents) > 1 {
		return append(shas(proposed), mergeCommit)
	}
	if len(onBase) < len(proposed) || len(proposed) == 0 {
		return []string{mergeCommit}
	}
	copies := slices.Clone(onBase[:len(proposed)])
	slices.Reverse(copies)
	sameMessage := func(a, b commitResponse) bool { return a.Commit.Message == b.Commit.Message }
	if !slices.EqualFunc(proposed, copies, sameMessage) {
		return []string{mergeCommit}
	}
	return shas(copies)
}

func shas(commits []commitResponse) []string {
	out := make([]string, len(commits))
	for i, commit := range commits {
		out[i] = commit.SHA
	}
	return out
}

// repository returns a token for the installation and the repository's API
// address by its stable ID, so a rename or transfer does not break it.
func (c *Client) repository(ctx context.Context, at vcs.Endpoint, repo vcs.Repository) (token, path string, err error) {
	if err := c.checkEndpoint(at); err != nil {
		return "", "", err
	}
	if repo.ExternalID == "" {
		return "", "", fmt.Errorf("github: the repository has no ID")
	}
	token, err = c.installationToken(ctx, at.InstallationID)
	return token, c.apiURL + "/repositories/" + url.PathEscape(repo.ExternalID), err
}

// escapeRef escapes each part of a ref's name, keeping the slashes between
// them.
func escapeRef(name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}
