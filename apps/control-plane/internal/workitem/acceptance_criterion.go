package workitem

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/aggregate"
	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/pointers"
)

// AcceptanceCriterion is owned by one Work Item. Its position is its index
// in the item, and it is met exactly when it has evidence.
type AcceptanceCriterion struct {
	aggregate.Entity
	description string
	evidence    *Evidence
	createdAt   time.Time
	updatedAt   time.Time
}

func (AcceptanceCriterion) Prefix() string { return "wac" }

// Evidence records what supports a criterion and who marked it met.
type Evidence struct {
	_                struct{}     `nullable:"true"` // An unmet criterion has no evidence.
	Kind             EvidenceKind `json:"kind" enum:"check,commit,pull_request,note"`
	Reference        string       `json:"reference"`
	MetByPrincipalID string       `json:"met_by_principal_id"`
	MetAt            time.Time    `json:"met_at"`
}

func (e Evidence) validate() error {
	if !slices.Contains(evidenceKinds, e.Kind) {
		return fmt.Errorf("%w: unknown evidence kind %q", ErrInvalid, e.Kind)
	}
	if strings.TrimSpace(e.Reference) == "" || e.MetAt.IsZero() {
		return fmt.Errorf("%w: evidence needs a reference and a time", ErrInvalid)
	}
	return validatePrincipal(e.MetByPrincipalID)
}

type AcceptanceCriterionSnapshot struct {
	ID          string    `json:"id"`
	Position    int       `json:"position"`
	Description string    `json:"description"`
	Met         bool      `json:"met"`
	Evidence    *Evidence `json:"evidence"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NewAcceptanceCriterionProps supplies a description for a new criterion.
// The remaining fields restore an existing one.
type NewAcceptanceCriterionProps struct {
	ID          *string
	Description string
	Evidence    *Evidence
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
}

func newCriterion(p NewAcceptanceCriterionProps, now time.Time) (*AcceptanceCriterion, error) {
	entity, err := aggregate.NewEntity(AcceptanceCriterion{}.Prefix(), p.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	description := strings.TrimSpace(p.Description)
	if description == "" {
		return nil, fmt.Errorf("%w: criterion description is required", ErrInvalid)
	}
	if p.Evidence != nil {
		if err := p.Evidence.validate(); err != nil {
			return nil, err
		}
	}
	return &AcceptanceCriterion{
		Entity:      entity,
		description: description,
		evidence:    pointers.Copy(p.Evidence),
		createdAt:   optional.Or(p.CreatedAt, now),
		updatedAt:   optional.Or(p.UpdatedAt, now),
	}, nil
}

func (c *AcceptanceCriterion) snapshot(position int) AcceptanceCriterionSnapshot {
	return AcceptanceCriterionSnapshot{
		ID:          c.ID(),
		Position:    position,
		Description: c.description,
		Met:         c.evidence != nil,
		Evidence:    pointers.Copy(c.evidence),
		CreatedAt:   c.createdAt,
		UpdatedAt:   c.updatedAt,
	}
}

// AcceptanceCriteria returns a copy in position order.
func (w *WorkItem) AcceptanceCriteria() []AcceptanceCriterionSnapshot {
	out := make([]AcceptanceCriterionSnapshot, len(w.criteria))
	for i, c := range w.criteria {
		out[i] = c.snapshot(i)
	}
	return out
}

func (w *WorkItem) criterionIndex(id string) (int, error) {
	if err := w.checkActive(); err != nil {
		return 0, err
	}
	i := slices.IndexFunc(w.criteria, func(c *AcceptanceCriterion) bool { return c.ID() == id })
	if i < 0 {
		return 0, fmt.Errorf("%w: criterion %s in work item %s", ErrNotFound, id, w.ID())
	}
	return i, nil
}

func (w *WorkItem) AddCriterion(description string) (AcceptanceCriterionSnapshot, error) {
	if err := w.checkActive(); err != nil {
		return AcceptanceCriterionSnapshot{}, err
	}
	now := clock.Now()
	c, err := newCriterion(NewAcceptanceCriterionProps{Description: description}, now)
	if err != nil {
		return AcceptanceCriterionSnapshot{}, err
	}
	w.criteria = append(w.criteria, c)
	w.updatedAt = now
	w.RecordEvent(WorkItemCriterionAdded{WorkItem: w.Snapshot(), CriterionID: c.ID()})
	return c.snapshot(len(w.criteria) - 1), nil
}

// UpdateCriterion clears evidence because it supported the previous description.
func (w *WorkItem) UpdateCriterion(id, description string) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	description = strings.TrimSpace(description)
	if description == "" {
		return fmt.Errorf("%w: criterion description is required", ErrInvalid)
	}
	c := w.criteria[i]
	if c.description == description {
		return nil
	}
	c.description, c.evidence = description, nil
	c.updatedAt = clock.Now()
	w.updatedAt = c.updatedAt
	w.RecordEvent(WorkItemCriterionUpdated{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}

func (w *WorkItem) MoveCriterion(id string, position int) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	if position < 0 || position >= len(w.criteria) {
		return fmt.Errorf("%w: position must be between 0 and %d", ErrInvalid, len(w.criteria)-1)
	}
	if i == position {
		return nil
	}
	c := w.criteria[i]
	w.criteria = slices.Delete(w.criteria, i, i+1)
	w.criteria = slices.Insert(w.criteria, position, c)
	w.updatedAt = clock.Now()
	w.RecordEvent(WorkItemCriterionMoved{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}

func (w *WorkItem) RemoveCriterion(id string) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	w.criteria = slices.Delete(w.criteria, i, i+1)
	w.updatedAt = clock.Now()
	w.RecordEvent(WorkItemCriterionRemoved{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}

// MarkCriterionMet replaces any previous evidence. Retrying the same mark
// preserves the original time.
func (w *WorkItem) MarkCriterionMet(id string, kind EvidenceKind, reference, principalID string) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	e := Evidence{Kind: kind, Reference: strings.TrimSpace(reference), MetByPrincipalID: principalID, MetAt: clock.Now()}
	if err := e.validate(); err != nil {
		return err
	}
	c := w.criteria[i]
	if prev := c.evidence; prev != nil && prev.Kind == e.Kind && prev.Reference == e.Reference && prev.MetByPrincipalID == principalID {
		return nil
	}
	c.evidence, c.updatedAt = &e, e.MetAt
	w.updatedAt = e.MetAt
	w.RecordEvent(WorkItemCriterionMet{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}

func (w *WorkItem) MarkCriterionUnmet(id string) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	c := w.criteria[i]
	if c.evidence == nil {
		return nil
	}
	c.evidence, c.updatedAt = nil, clock.Now()
	w.updatedAt = c.updatedAt
	w.RecordEvent(WorkItemCriterionUnmet{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}
