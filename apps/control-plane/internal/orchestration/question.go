package orchestration

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
	"github.com/ivaldibuild/ivaldi/pkg/id"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	maxQuestionLength = 4096
	maxChoices        = 6
	maxChoiceLength   = 200
)

// ErrQuestionOpen is for the model to read.
var ErrQuestionOpen = errors.New("your last question has no answer yet: end your turn, and the answer arrives as your next message")

func init() { id.MustRegister(Question{}.Prefix(), "orchestration.Question") }

// Question is what a Session asks a person. The Session waits from when it
// asks until its worker reports that the harness has the answer, so that an
// answer on its way is never lost to a Session that finishes first.
type Question struct {
	ID         string     `json:"id"`
	Text       string     `json:"text"`
	Choices    []string   `json:"choices" doc:"Answers to choose from; any other text answers it too"`
	AskedAt    time.Time  `json:"asked_at"`
	AnswerBy   time.Time  `json:"answer_by" doc:"The Session fails as unanswered at this time"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
}

func (Question) Prefix() string { return "qst" }

// AwaitsAnswer reports whether a person has yet to answer.
func (s *Session) AwaitsAnswer() bool {
	return s.Status == Waiting && s.Question != nil && s.Question.AnsweredAt == nil
}

// Ask makes a running Session wait for the answer to a question.
func (s *Session) Ask(text string, choices []string) error {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > maxQuestionLength {
		return NewErrInvalidInput("a question needs between 1 and 4096 characters")
	}
	if len(choices) > maxChoices {
		return NewErrInvalidInput("a question may offer at most 6 choices")
	}
	offered := make([]string, 0, len(choices))
	for _, choice := range choices {
		choice = strings.TrimSpace(choice)
		if choice == "" || utf8.RuneCountInString(choice) > maxChoiceLength || slices.Contains(offered, choice) {
			return NewErrInvalidInput("choices must be distinct, with between 1 and 200 characters each")
		}
		offered = append(offered, choice)
	}
	if s.AwaitsAnswer() {
		return ErrQuestionOpen
	}
	if err := s.Transition(Waiting, ""); err != nil {
		return err
	}
	now := clock.Now()
	left := workerapi.WaitingTimeout - time.Duration(s.WaitedSeconds)*time.Second
	s.Question = &Question{ID: id.New(Question{}.Prefix()), Text: text, Choices: offered, AskedAt: now, AnswerBy: now.Add(left)}
	return nil
}

// Answer records that a person has answered. The Session waits on until its
// worker has passed the answer to the harness.
func (s *Session) Answer() error {
	if !s.AwaitsAnswer() {
		return ErrConflict
	}
	now := clock.Now()
	answered := *s.Question
	answered.AnsweredAt = &now
	s.Question = &answered
	s.WaitedSeconds += int64(now.Sub(answered.AskedAt).Seconds())
	return nil
}

// ResumedBy reports whether a worker's report that the harness is working
// moves the Session to running: it has just started, or has the answer to the
// question it waits on.
func (s *Session) ResumedBy(questionID string) bool {
	switch s.Status {
	case Running:
		return false
	case Waiting:
		return s.Question != nil && s.Question.AnsweredAt != nil && s.Question.ID == questionID
	default:
		return true // Transition refuses what cannot run
	}
}
