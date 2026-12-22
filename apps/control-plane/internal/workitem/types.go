package workitem

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

var (
	ErrInvalid  = errors.New("invalid input")
	ErrArchived = errors.New("archived")
	ErrNotFound = errors.New("not found")
)

type Kind string

const (
	KindTask     Kind = "task"
	KindBug      Kind = "bug"
	KindFeature  Kind = "feature"
	KindChore    Kind = "chore"
	KindIncident Kind = "incident"
)

type Priority string

const (
	PriorityNone   Priority = "none"
	PriorityLow    Priority = "low"
	PriorityMedium Priority = "medium"
	PriorityHigh   Priority = "high"
	PriorityUrgent Priority = "urgent"
)

type Status string

const (
	StatusOpen       Status = "open"
	StatusReady      Status = "ready"
	StatusInProgress Status = "in_progress"
	StatusInReview   Status = "in_review"
	StatusBlocked    Status = "blocked"
	StatusDone       Status = "done"
	StatusCancelled  Status = "cancelled"
)

type EvidenceKind string

const (
	EvidenceCheck       EvidenceKind = "check"
	EvidenceCommit      EvidenceKind = "commit"
	EvidencePullRequest EvidenceKind = "pull_request"
	EvidenceNote        EvidenceKind = "note"
)

var (
	kinds         = []Kind{KindTask, KindBug, KindFeature, KindChore, KindIncident}
	priorities    = []Priority{PriorityNone, PriorityLow, PriorityMedium, PriorityHigh, PriorityUrgent}
	statuses      = []Status{StatusOpen, StatusReady, StatusInProgress, StatusInReview, StatusBlocked, StatusDone, StatusCancelled}
	evidenceKinds = []EvidenceKind{EvidenceCheck, EvidenceCommit, EvidencePullRequest, EvidenceNote}
)

func (s Status) working() bool  { return s == StatusInProgress || s == StatusInReview }
func (s Status) terminal() bool { return s == StatusDone || s == StatusCancelled }

func (s Status) validate(reason string) error {
	if !slices.Contains(statuses, s) {
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, s)
	}
	if (s == StatusBlocked) != (reason != "") {
		return fmt.Errorf("%w: a reason is required only for blocked work", ErrInvalid)
	}
	return nil
}

func validatePrincipal(principalID string) error {
	if !id.Valid(iam.User{}.Prefix(), principalID) {
		return fmt.Errorf("%w: %q is not a principal ID", ErrInvalid, principalID)
	}
	return nil
}

func validateDetails(title string, kind Kind, priority Priority, ownerTeamID string) error {
	if title == "" || utf8.RuneCountInString(title) > 512 {
		return fmt.Errorf("%w: title must be 1-512 characters", ErrInvalid)
	}
	if !slices.Contains(kinds, kind) {
		return fmt.Errorf("%w: unknown kind %q", ErrInvalid, kind)
	}
	if !slices.Contains(priorities, priority) {
		return fmt.Errorf("%w: unknown priority %q", ErrInvalid, priority)
	}
	if strings.TrimSpace(ownerTeamID) == "" {
		return fmt.Errorf("%w: an owning team is required", ErrInvalid)
	}
	return nil
}

// Labels form a set. Keep a stable order in snapshots and events.
func normalizeLabels(labels []string) ([]string, error) {
	out := make([]string, len(labels))
	for i, label := range labels {
		out[i] = strings.TrimSpace(label)
		if out[i] == "" {
			return nil, fmt.Errorf("%w: empty label", ErrInvalid)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
