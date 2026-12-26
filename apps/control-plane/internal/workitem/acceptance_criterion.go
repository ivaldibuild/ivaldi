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
	proposal    *Proposal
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
	return validateEvidence(e.Kind, e.Reference, e.MetByPrincipalID, e.MetAt)
}

func validateEvidence(kind EvidenceKind, reference, principalID string, at time.Time) error {
	if !slices.Contains(evidenceKinds, kind) {
		return fmt.Errorf("%w: unknown evidence kind %q", ErrInvalid, kind)
	}
	if strings.TrimSpace(reference) == "" || at.IsZero() {
		return fmt.Errorf("%w: evidence needs a reference and a time", ErrInvalid)
	}
	return validatePrincipal(principalID)
}

// Proposal is an agent Session's claim that a criterion is met, and the
// evidence it names. The criterion stays unmet until a person marks it met.
type Proposal struct {
	_                     struct{}     `nullable:"true"` // Most criteria have none.
	Kind                  EvidenceKind `json:"kind" enum:"check,commit,pull_request,note"`
	Reference             string       `json:"reference"`
	SessionID             string       `json:"session_id"`
	ProposedByPrincipalID string       `json:"proposed_by_principal_id"`
	ProposedAt            time.Time    `json:"proposed_at"`
}

func (p Proposal) validate() error {
	if p.SessionID == "" {
		return fmt.Errorf("%w: a proposal needs its Session", ErrInvalid)
	}
	return validateEvidence(p.Kind, p.Reference, p.ProposedByPrincipalID, p.ProposedAt)
}

type AcceptanceCriterionSnapshot struct {
	ID          string    `json:"id"`
	Position    int       `json:"position"`
	Description string    `json:"description"`
	Met         bool      `json:"met"`
	Evidence    *Evidence `json:"evidence"`
	Proposal    *Proposal `json:"proposal"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NewAcceptanceCriterionProps supplies a description for a new criterion.
// The remaining fields restore an existing one.
type NewAcceptanceCriterionProps struct {
	ID          *string
	Description string
	Evidence    *Evidence
	Proposal    *Proposal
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
	if p.Proposal != nil {
		if err := p.Proposal.validate(); err != nil {
			return nil, err
		}
	}
	return &AcceptanceCriterion{
		Entity:      entity,
		description: description,
		evidence:    pointers.Copy(p.Evidence),
		proposal:    pointers.Copy(p.Proposal),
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
		Proposal:    pointers.Copy(c.proposal),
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

// UpdateCriterion clears the evidence and any proposal, because they supported
// the previous description.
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
	c.description, c.evidence, c.proposal = description, nil, nil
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

// ProposeCriterionMet records an agent Session's claim that a criterion is
// met, replacing any earlier proposal. It never marks the criterion met.
// Retrying the same proposal preserves the original time.
func (w *WorkItem) ProposeCriterionMet(id string, kind EvidenceKind, reference, sessionID, principalID string) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	p := Proposal{
		Kind:                  kind,
		Reference:             strings.TrimSpace(reference),
		SessionID:             sessionID,
		ProposedByPrincipalID: principalID,
		ProposedAt:            clock.Now(),
	}
	if err := p.validate(); err != nil {
		return err
	}
	c := w.criteria[i]
	if c.evidence != nil {
		return ErrCriterionMet
	}
	if prev := c.proposal; prev != nil {
		same := p
		same.ProposedAt = prev.ProposedAt
		if *prev == same {
			return nil
		}
	}
	c.proposal, c.updatedAt = &p, p.ProposedAt
	w.updatedAt = p.ProposedAt
	w.RecordEvent(WorkItemCriterionProposed{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}

// MarkCriterionMet replaces any previous evidence and settles any proposal.
// Retrying the same mark preserves the original time.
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
	c.evidence, c.proposal, c.updatedAt = &e, nil, e.MetAt
	w.updatedAt = e.MetAt
	w.RecordEvent(WorkItemCriterionMet{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}

// MarkCriterionUnmet clears the evidence, and turns down any proposal.
func (w *WorkItem) MarkCriterionUnmet(id string) error {
	i, err := w.criterionIndex(id)
	if err != nil {
		return err
	}
	c := w.criteria[i]
	if c.evidence == nil && c.proposal == nil {
		return nil
	}
	c.evidence, c.proposal, c.updatedAt = nil, nil, clock.Now()
	w.updatedAt = c.updatedAt
	w.RecordEvent(WorkItemCriterionUnmet{WorkItem: w.Snapshot(), CriterionID: id})
	return nil
}
