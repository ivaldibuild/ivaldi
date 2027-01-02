package github

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// commentsPerPage is GitHub's largest page.
const commentsPerPage = 100

type commentResponse struct {
	ID                int64     `json:"id"`
	InReplyTo         int64     `json:"in_reply_to_id"`
	HTMLURL           string    `json:"html_url"`
	Body              string    `json:"body"`
	AuthorAssociation string    `json:"author_association"`
	CreatedAt         time.Time `json:"created_at"`
	Path              string    `json:"path"`
	Line              int       `json:"line"`
	StartLine         int       `json:"start_line"`
	OriginalLine      int       `json:"original_line"`
	DiffHunk          string    `json:"diff_hunk"`
	User              struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	} `json:"user"`
}

func (r commentResponse) comment(kind vcs.CommentKind) vcs.Comment {
	out := vcs.Comment{
		Kind:       kind,
		ExternalID: strconv.FormatInt(r.ID, 10),
		URL:        r.HTMLURL,
		Body:       r.Body,
		Author: vcs.CommentAuthor{
			ExternalID: strconv.FormatInt(r.User.ID, 10),
			Login:      r.User.Login,
			Belongs:    Belongs(r.AuthorAssociation),
		},
		Path:      r.Path,
		Line:      cmp.Or(r.Line, r.OriginalLine),
		StartLine: r.StartLine,
		DiffHunk:  r.DiffHunk,
		CreatedAt: r.CreatedAt,
	}
	if kind == vcs.CommentLine {
		out.Thread = strconv.FormatInt(cmp.Or(r.InReplyTo, r.ID), 10)
	}
	return out
}

// Belongs reads GitHub's author_association.
func Belongs(association string) bool {
	return association == "OWNER" || association == "MEMBER" || association == "COLLABORATOR"
}

// Discussion reads the newest page of the conversation and of the comments on
// lines.
func (c *Client) Discussion(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, number int) (vcs.Discussion, error) {
	token, path, err := c.repository(ctx, at, repo)
	if err != nil {
		return vcs.Discussion{}, err
	}
	var pull struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Comments int    `json:"comments"`
		User     struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	pullPath := fmt.Sprintf("%s/pulls/%d", path, number)
	if err := c.get(ctx, token, pullPath, &pull); err != nil {
		return vcs.Discussion{}, err
	}
	out := vcs.Discussion{Title: pull.Title, Body: pull.Body, Author: pull.User.Login}

	// The conversation is listed oldest first only, so its newest are last.
	lastPage := max(1, (pull.Comments+commentsPerPage-1)/commentsPerPage)
	var conversation, lines []commentResponse
	if err := c.get(ctx, token, fmt.Sprintf("%s/issues/%d/comments?per_page=%d&page=%d", path, number, commentsPerPage, lastPage), &conversation); err != nil {
		return vcs.Discussion{}, err
	}
	if err := c.get(ctx, token, fmt.Sprintf("%s/comments?per_page=%d&sort=created&direction=desc", pullPath, commentsPerPage), &lines); err != nil {
		return vcs.Discussion{}, err
	}
	for _, comment := range conversation {
		out.Comments = append(out.Comments, comment.comment(vcs.CommentConversation))
	}
	for _, comment := range lines {
		out.Comments = append(out.Comments, comment.comment(vcs.CommentLine))
	}
	slices.SortStableFunc(out.Comments, func(a, b vcs.Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out, nil
}

func (c *Client) ReviewComments(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, number int, reviewID string) ([]vcs.Comment, error) {
	token, path, err := c.repository(ctx, at, repo)
	if err != nil {
		return nil, err
	}
	var found []commentResponse
	if err := c.get(ctx, token, fmt.Sprintf("%s/pulls/%d/reviews/%s/comments?per_page=%d", path, number, url.PathEscape(reviewID), commentsPerPage), &found); err != nil {
		return nil, err
	}
	out := make([]vcs.Comment, len(found))
	for i, comment := range found {
		out[i] = comment.comment(vcs.CommentLine)
	}
	return out, nil
}

// Reply needs write access to pull requests.
func (c *Client) Reply(ctx context.Context, at vcs.Endpoint, repo vcs.Repository, number int, thread, body string) error {
	token, path, err := c.repository(ctx, at, repo)
	if err != nil {
		return err
	}
	target := fmt.Sprintf("%s/issues/%d/comments", path, number)
	if thread != "" {
		target = fmt.Sprintf("%s/pulls/%d/comments/%s/replies", path, number, url.PathEscape(thread))
	}
	encoded, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return fmt.Errorf("github: encode a comment: %w", err)
	}
	var created struct{}
	return c.do(ctx, http.MethodPost, token, encoded, target, &created)
}
