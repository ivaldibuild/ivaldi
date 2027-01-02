package webhook

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
	"github.com/ivaldibuild/ivaldi/pkg/vcs/github"
)

// GitHub event names.
const (
	eventRepository   = "repository"
	eventInstallation = "installation"
	eventPullRequest  = "pull_request"

	eventIssueComment  = "issue_comment"
	eventReview        = "pull_request_review"
	eventReviewComment = "pull_request_review_comment"
)

// Normalizer maps GitHub webhooks to the shared normalized contract.
type Normalizer struct {
	provider vcs.ProviderKind
	hostURL  string
}

// NewNormalizer returns a normalizer for one provider host.
func NewNormalizer(provider vcs.ProviderKind, hostURL string) (*Normalizer, error) {
	switch {
	case !provider.Valid():
		return nil, fmt.Errorf("webhook: provider %q is not supported", provider)
	case hostURL == "":
		return nil, fmt.Errorf("webhook: a provider host is required")
	}
	return &Normalizer{provider: provider, hostURL: hostURL}, nil
}

// Provider returns the normalized provider kind.
func (n *Normalizer) Provider() vcs.ProviderKind { return n.provider }

// HostURL returns the provider host the normalizer uses.
func (n *Normalizer) HostURL() string { return n.hostURL }

// RouteKey returns the platform-wide route key for an installation.
func (n *Normalizer) RouteKey(installationID string) string {
	return vcs.ProviderKey(n.provider, n.hostURL, installationID)
}

// Normalize maps one decoded GitHub webhook. handled is false for an event or
// action the gateway does not publish. An error means the payload is
// malformed.
func (n *Normalizer) Normalize(eventName string, payload githubWebhook, routeKey, deliveryID string) (vcs.WebhookEvent, bool, error) {
	event := vcs.WebhookEvent{
		DeliveryID:     deliveryID,
		RouteKey:       routeKey,
		Provider:       n.provider,
		HostURL:        n.hostURL,
		InstallationID: payload.installationID(),
	}
	switch eventName {
	case eventRepository:
		if payload.Repository == nil || payload.Repository.ID == 0 {
			return vcs.WebhookEvent{}, false, fmt.Errorf("webhook: a repository event needs a repository")
		}
		action, ok := repositoryAction(payload.Action)
		if !ok {
			return vcs.WebhookEvent{}, false, nil
		}
		event.Action = action
		event.OccurredAt = providerTime(payload.Repository.UpdatedAt)
		event.Repository = payload.Repository.normalized()
		return event, true, nil
	case eventPullRequest:
		if payload.Repository == nil || payload.Repository.ID == 0 {
			return vcs.WebhookEvent{}, false, fmt.Errorf("webhook: a pull request event needs a repository")
		}
		if payload.PullRequest == nil || payload.PullRequest.Number <= 0 {
			return vcs.WebhookEvent{}, false, fmt.Errorf("webhook: a pull request event needs a pull request")
		}
		// GitHub reports a merge as closed.
		if payload.Action != "closed" && payload.Action != "reopened" {
			return vcs.WebhookEvent{}, false, nil
		}
		event.Action = vcs.WebhookPullRequestChanged
		event.OccurredAt = providerTime(payload.PullRequest.UpdatedAt)
		event.Repository = payload.Repository.normalized()
		event.PullRequest = &vcs.WebhookPullRequest{Number: payload.PullRequest.Number}
		return event, true, nil
	case eventIssueComment, eventReview, eventReviewComment:
		return commentAdded(event, eventName, payload)
	case eventInstallation:
		if payload.Installation == nil || payload.Installation.ID == 0 {
			return vcs.WebhookEvent{}, false, fmt.Errorf("webhook: an installation event needs an installation")
		}
		action, ok := installationAction(payload.Action)
		if !ok {
			return vcs.WebhookEvent{}, false, nil
		}
		event.Action = action
		event.OccurredAt = providerTime(payload.Installation.UpdatedAt)
		return event, true, nil
	default:
		return vcs.WebhookEvent{}, false, nil
	}
}

// commentAdded normalizes a new comment on a pull request. Most comments are
// not for Ivaldi, so only a person's that could name it is published: those
// without an @ stay out of the event stream.
func commentAdded(event vcs.WebhookEvent, eventName string, payload githubWebhook) (vcs.WebhookEvent, bool, error) {
	if payload.Repository == nil || payload.Repository.ID == 0 {
		return vcs.WebhookEvent{}, false, fmt.Errorf("webhook: a comment event needs a repository")
	}
	var (
		kind    vcs.CommentKind
		added   *githubComment
		action  = "created"
		number  int
		created time.Time
	)
	switch eventName {
	case eventIssueComment:
		kind, added = vcs.CommentConversation, payload.Comment
		if payload.Issue != nil {
			if payload.Issue.PullRequest == nil {
				return vcs.WebhookEvent{}, false, nil
			}
			number = payload.Issue.Number
		}
	case eventReview:
		kind, added, action = vcs.CommentReview, payload.Review, "submitted"
	default:
		kind, added = vcs.CommentLine, payload.Comment
	}
	if payload.PullRequest != nil {
		number = payload.PullRequest.Number
	}
	if added == nil || added.ID == 0 || number <= 0 {
		return vcs.WebhookEvent{}, false, fmt.Errorf("webhook: a comment event needs a comment and a pull request")
	}
	if payload.Action != action || added.User == nil || added.User.Type != "User" || !strings.Contains(added.Body, "@") {
		return vcs.WebhookEvent{}, false, nil
	}
	created = providerTime(added.CreatedAt)
	if kind == vcs.CommentReview {
		created = providerTime(added.SubmittedAt)
	}
	event.Action = vcs.WebhookCommentAdded
	event.OccurredAt = created
	event.Repository = payload.Repository.normalized()
	event.PullRequest = &vcs.WebhookPullRequest{Number: number}
	event.Comment = &vcs.Comment{
		Kind:       kind,
		ExternalID: strconv.FormatInt(added.ID, 10),
		URL:        added.HTMLURL,
		Body:       added.Body,
		Author: vcs.CommentAuthor{
			ExternalID: strconv.FormatInt(added.User.ID, 10),
			Login:      added.User.Login,
			Belongs:    github.Belongs(added.AuthorAssociation),
		},
		Path:      added.Path,
		Line:      added.Line,
		StartLine: added.StartLine,
		DiffHunk:  added.DiffHunk,
		CreatedAt: created,
	}
	if kind == vcs.CommentLine {
		event.Comment.Thread = strconv.FormatInt(cmp.Or(added.InReplyTo, added.ID), 10)
	}
	return event, true, nil
}

func (r *githubRepository) normalized() *vcs.WebhookRepository {
	return &vcs.WebhookRepository{
		ExternalID:    strconv.FormatInt(r.ID, 10),
		FullName:      r.FullName,
		DefaultBranch: r.DefaultBranch,
		Visibility:    visibility(r),
		CloneURL:      r.CloneURL,
		WebURL:        r.HTMLURL,
		Archived:      r.Archived,
	}
}

func repositoryAction(action string) (vcs.WebhookAction, bool) {
	switch action {
	case "archived":
		return vcs.WebhookRepositoryArchived, true
	case "unarchived":
		return vcs.WebhookRepositoryUnarchived, true
	case "renamed", "transferred", "edited", "publicized", "privatized":
		return vcs.WebhookRepositoryChanged, true
	default:
		return "", false
	}
}

func installationAction(action string) (vcs.WebhookAction, bool) {
	switch action {
	case "suspend":
		return vcs.WebhookInstallationSuspended, true
	case "unsuspend":
		return vcs.WebhookInstallationUnsuspended, true
	case "deleted":
		return vcs.WebhookInstallationDeleted, true
	default:
		return "", false
	}
}

// visibility returns GitHub's visibility, falling back to the older boolean
// field when the payload omits it.
func visibility(repository *githubRepository) string {
	switch repository.Visibility {
	case "public", "private", "internal":
		return repository.Visibility
	}
	if repository.Private {
		return "private"
	}
	return "public"
}

// providerTime returns the provider's timestamp, or zero when the payload has
// none. The control plane orders a repository's or installation's events by
// this time, so the gateway never substitutes its own clock: a zero time
// tells the control plane the event cannot be ordered.
func providerTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}
