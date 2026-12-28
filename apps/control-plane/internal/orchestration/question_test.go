package orchestration

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/clock"
)

func TestTimeToAnswerIsSharedByASessionsQuestions(t *testing.T) {
	asked := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	clock.Fix(t, asked)
	s := &Session{Status: Running}
	require.NoError(t, s.Ask("Which colour?", nil))
	require.Equal(t, asked.Add(24*time.Hour), s.Question.AnswerBy)

	answered := asked.Add(20 * time.Hour)
	clock.Fix(t, answered)
	require.NoError(t, s.Answer())
	require.ErrorIs(t, s.Answer(), ErrConflict)
	require.NoError(t, s.Transition(Running, ""))
	require.NoError(t, s.Ask("How light?", nil))
	require.Equal(t, answered.Add(4*time.Hour), s.Question.AnswerBy)
}
