package orchestration

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionTransitions(t *testing.T) {
	s := Session{Status: Queued}
	require.ErrorIs(t, s.Transition(Running, ""), ErrConflict)
	for _, next := range []SessionStatus{Provisioning, Running, Waiting, Running, Succeeded} {
		require.NoError(t, s.Transition(next, ""))
	}
	require.NotNil(t, s.StartedAt)
	require.NotNil(t, s.EndedAt)
	require.ErrorIs(t, s.Transition(Cancelled, ""), ErrConflict)
	for _, status := range []SessionStatus{Queued, Provisioning, Running, Waiting} {
		s := Session{Status: status}
		require.NoError(t, s.Transition(Cancelled, ""))
		require.ErrorIs(t, s.Transition(Running, ""), ErrConflict)
	}
	s = Session{Status: Waiting}
	require.ErrorIs(t, s.Transition(Failed, ""), ErrInvalid)
	require.NoError(t, s.Transition(Failed, "unanswered"))
	require.Equal(t, "unanswered", s.StatusReason)
}

func TestSessionInputLimits(t *testing.T) {
	for _, in := range []StartSessionInput{{Instructions: strings.Repeat("é", 8193)}, {Mode: "other"}, {Sources: []string{"one", "one"}}, {BaseRef: "-b"}} {
		_, err := NewSession(SessionSpec{}, in)
		require.ErrorIs(t, err, ErrInvalid)
	}
}

func TestSandboxProfileLimits(t *testing.T) {
	p, err := NewSandboxProfile("org", "project", ProfileInput{Name: "Small", Base: "snapshot"})
	require.NoError(t, err)
	require.Equal(t, (4 * time.Hour).String(), p.MaxDuration)
	for _, duration := range []string{"0s", "-1m", "24h1s", "forever"} {
		require.ErrorIs(t, p.Patch(ProfilePatch{MaxDuration: &duration}), ErrInvalid)
	}
	maxDuration := "24h"
	require.NoError(t, p.Patch(ProfilePatch{MaxDuration: &maxDuration}))
	p.SetArchived(true)
	require.ErrorIs(t, p.Patch(ProfilePatch{}), ErrConflict)
}
