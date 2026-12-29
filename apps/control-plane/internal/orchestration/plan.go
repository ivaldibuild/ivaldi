package orchestration

import (
	"errors"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
)

// ErrPlanChanged means that the plan a person decided on no longer waits.
var ErrPlanChanged = errors.New("this plan is no longer waiting for approval: read the Session again")

// AwaitsPlanApproval reports whether a person has yet to decide on a plan.
func (s *Session) AwaitsPlanApproval() bool {
	return s.AwaitsAnswer() && s.Question.Kind == KindPlan
}

// Planning reports whether the Session must not change anything yet.
func (s *Session) Planning() bool {
	return s.Mode == ModePlanFirst && s.PlanApprovedAt == nil
}

// ProposePlan makes a planning Session wait for a person's decision on its
// plan. A new plan replaces the last one: a message can make the harness revise
// a plan that still waits, or whose requested changes are still on their way.
func (s *Session) ProposePlan(plan string) error {
	plan = strings.TrimSpace(plan)
	if plan == "" {
		return NewErrInvalidInput("a plan is required")
	}
	if !s.Planning() {
		return ErrConflict
	}
	if s.AwaitsPlanApproval() {
		// The Session has waited since the first of them.
		revised := *s.Question
		revised.ID, revised.Text = id.New(Question{}.Prefix()), plan
		s.Question = &revised
		return nil
	}
	sentBack := s.Status == Waiting && s.Question != nil && s.Question.Kind == KindPlan
	if !sentBack {
		if err := s.Transition(Waiting, ""); err != nil {
			return err
		}
	}
	s.waitFor(KindPlan, plan, []string{})
	return nil
}

// ApprovePlan lets the Session carry out the plan with this ID, which is the
// one the person read.
func (s *Session) ApprovePlan(planID string) error {
	if !s.AwaitsPlanApproval() || s.Question.ID != planID {
		return ErrPlanChanged
	}
	if err := s.Answer(); err != nil {
		return err
	}
	s.PlanApprovedAt = new(clock.Now())
	return nil
}
