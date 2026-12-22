package workitem

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// API clients use these tags to decide which values they accept.
func TestSnapshotEnumTagsMatchTheDomain(t *testing.T) {
	checkEnum(t, WorkItemSnapshot{}, "Kind", kinds)
	checkEnum(t, WorkItemSnapshot{}, "Priority", priorities)
	checkEnum(t, WorkItemSnapshot{}, "Status", statuses)
	checkEnum(t, Evidence{}, "Kind", evidenceKinds)
}

func checkEnum[T ~string](t *testing.T, snapshot any, field string, values []T) {
	t.Helper()
	f, ok := reflect.TypeOf(snapshot).FieldByName(field)
	require.True(t, ok, "%T.%s", snapshot, field)
	want := make([]string, len(values))
	for i, value := range values {
		want[i] = string(value)
	}
	assert.ElementsMatch(t, want, strings.Split(f.Tag.Get("enum"), ","), "%T.%s", snapshot, field)
}
