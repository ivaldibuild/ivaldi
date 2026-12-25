package orchestration

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// A worker deletes the sandbox of a Session whose status it reads as ended.
func TestWorkersAgreeOnWhichStatusesEndASession(t *testing.T) {
	for _, status := range []SessionStatus{Queued, Provisioning, Running, Waiting, Succeeded, Failed, Cancelled} {
		require.Equal(t, status.Terminal(), workerapi.WorkerStatus{Status: string(status)}.Ended(), status)
	}
}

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
		changed, err := p.Patch(ProfilePatch{MaxDuration: &duration})
		require.ErrorIs(t, err, ErrInvalid)
		require.False(t, changed)
	}
	maxDuration := "24h"
	changed, err := p.Patch(ProfilePatch{MaxDuration: &maxDuration})
	require.NoError(t, err)
	require.True(t, changed)
	p.SetArchived(true)
	changed, err = p.Patch(ProfilePatch{})
	require.ErrorIs(t, err, ErrConflict)
	require.False(t, changed)
}
