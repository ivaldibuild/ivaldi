package delivery

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPreviousRelease(t *testing.T) {
	for _, tc := range []struct {
		name     string
		history  []string
		previous string
	}{
		{name: "nothing has run", history: nil},
		{name: "only one release has run", history: []string{"1", "1"}},
		{name: "the release the current one replaced", history: []string{"1", "2"}, previous: "1"},
		{name: "a redeploy changes nothing", history: []string{"1", "2", "2"}, previous: "1"},
		{name: "after backing out, the release backed out of is a move forward", history: []string{"1", "2", "1"}},
		{name: "a redeploy after backing out", history: []string{"1", "2", "1", "1"}},
		{name: "after backing out one step, not the release before it", history: []string{"1", "2", "3", "2"}},
		{name: "after backing out several steps", history: []string{"1", "2", "3", "1"}},
		{name: "rolled forward again", history: []string{"1", "2", "1", "2"}, previous: "1"},
		{name: "a new release after backing out", history: []string{"1", "2", "1", "3"}, previous: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous, ok := PreviousRelease(tc.history)
			assert.Equal(t, tc.previous, previous)
			assert.Equal(t, tc.previous != "", ok)
		})
	}
}
