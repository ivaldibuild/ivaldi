package comments

import (
	"cmp"
	"fmt"
	"strings"
	"unicode/utf8"

	o "github.com/ivaldibuild/ivaldi-control-plane/internal/orchestration"
	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// Limits on the parts of a change that are quoted to a model.
const (
	maxHunkBytes       = 2000
	maxInstructions    = 16 * 1024 // what a Session takes
	maxBackgroundEntry = 4000
)

// instructions is what the model is told: who asked, about what, and the
// comment as it is.
func instructions(pr *o.PullRequest, c vcs.Comment, review []vcs.Comment) string {
	text := ask(pr, c, review, maxHunkBytes)
	if len(text) > maxInstructions {
		text = ask(pr, c, review, 0) // the checkout has the code anyway
	}
	return text
}

func ask(pr *o.PullRequest, c vcs.Comment, review []vcs.Comment, hunk int) string {
	var b strings.Builder
	about := ""
	if c.Kind == vcs.CommentLine {
		about = ", " + place(c)
	}
	fmt.Fprintf(&b, "%s asked for this in a comment on the pull request %s%s:\n\n", c.Author.Login, pr.URL, about)
	quoteHunk(&b, c, hunk)
	b.WriteString(strings.TrimSpace(c.Body) + "\n")
	if len(review) > 0 {
		b.WriteString("\nThe same review has these comments on the code:\n")
	}
	for _, line := range review {
		fmt.Fprintf(&b, "\n%s:\n\n", place(line))
		quoteHunk(&b, line, hunk)
		b.WriteString(strings.TrimSpace(line.Body) + "\n")
	}
	return strings.TrimSpace(b.String())
}

func place(c vcs.Comment) string {
	switch {
	case c.Line == 0:
		return "on " + c.Path
	case c.StartLine != 0 && c.StartLine != c.Line:
		return fmt.Sprintf("on %s, lines %d to %d", c.Path, c.StartLine, c.Line)
	default:
		return fmt.Sprintf("on %s, line %d", c.Path, c.Line)
	}
}

// quoteHunk quotes the end of a hunk, which is where the comment is.
func quoteHunk(b *strings.Builder, c vcs.Comment, limit int) {
	hunk := c.DiffHunk
	if len(hunk) > limit {
		_, hunk, _ = strings.Cut(hunk[len(hunk)-limit:], "\n")
	}
	if hunk != "" {
		fmt.Fprintf(b, "````diff\n%s\n````\n\n", strings.TrimRight(hunk, "\n"))
	}
}

// background is the pull request's description and its latest comments, without
// the ones that are the request itself.
func background(d vcs.Discussion, c vcs.Comment, review []vcs.Comment) string {
	asked := map[string]bool{c.URL: true}
	for _, line := range review {
		asked[line.URL] = true
	}
	head := fmt.Sprintf("Pull request: %s\nOpened by %s\n\n%s\n", d.Title, d.Author, shorten(strings.TrimSpace(d.Body), 2*maxBackgroundEntry))
	left := o.MaxBackgroundBytes - len(head)
	var entries []string
	for i := len(d.Comments) - 1; i >= 0; i-- {
		comment := d.Comments[i]
		if asked[comment.URL] {
			continue
		}
		about := ""
		if comment.Kind == vcs.CommentLine {
			about = " " + place(comment)
		}
		entry := fmt.Sprintf("\n%s wrote%s:\n\n%s\n", comment.Author.Login, about, shorten(strings.TrimSpace(comment.Body), maxBackgroundEntry))
		if left -= len(entry); left < 0 {
			break
		}
		entries = append(entries, entry)
	}
	var b strings.Builder
	b.WriteString(head)
	for i := len(entries) - 1; i >= 0; i-- {
		b.WriteString(entries[i])
	}
	return strings.ReplaceAll(strings.ToValidUTF8(b.String(), ""), "\x00", "")
}

func shorten(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + " […]"
}

// changedText is what to say on the pull request when a Session gets to a new
// status, or nothing.
func changedText(run *o.Session, login, link, tag string) string {
	at := "@" + login + " "
	switch run.Status {
	case o.Waiting:
		if run.Question == nil {
			return ""
		}
		if run.Question.Kind == o.KindPlan {
			return fmt.Sprintf("%sthe Agent proposes this plan. [Approve it in Ivaldi](%s), or reply with `%s` and what to change.\n\n%s", at, link, tag, run.Question.Text)
		}
		var choices strings.Builder
		for _, choice := range run.Question.Choices {
			choices.WriteString("\n- " + choice)
		}
		if choices.Len() > 0 {
			choices.WriteString("\n")
		}
		return fmt.Sprintf("%sthe Agent has a question:\n\n%s\n%s\nReply with `%s` and your answer, or [answer in Ivaldi](%s).", at, run.Question.Text, choices.String(), tag, link)
	case o.Succeeded:
		return fmt.Sprintf("%sthe Agent has finished.\n\n%s\n\n[See the Session](%s)", at, cmp.Or(strings.TrimSpace(run.Summary), "It left no summary."), link)
	case o.Failed:
		return fmt.Sprintf("%sthe Session failed. %s [See what happened](%s), or reply with `%s` to try again.", at, o.FailureText(run.StatusReason), link, tag)
	case o.Cancelled:
		return fmt.Sprintf("%sthe [Session](%s) was stopped in Ivaldi before it finished.", at, link)
	default:
		return ""
	}
}
