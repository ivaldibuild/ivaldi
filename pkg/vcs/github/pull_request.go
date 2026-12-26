package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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
