package comments

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMentions(t *testing.T) {
	for body, want := range map[string]bool{
		"@ivaldi fix it":                      true,
		"Hey @Ivaldi, fix it":                 true,
		"please look\n(@ivaldi)":              true,
		"> @ivaldi fix it\n\n@ivaldi do it":   true,
		"not @ivaldi-two but @ivaldi":         true,
		"ivaldi fix it":                       false,
		"@ivaldi-two fix it":                  false,
		"@ivaldi/core look":                   false,
		"mail me@ivaldi":                      false,
		"> @ivaldi fix it\n\nDone, thanks":    false,
		"write `@ivaldi fix it` to start":     false,
		"```\n@ivaldi fix it\n```\nlike that": false,
	} {
		assert.Equal(t, want, mentions(body, "ivaldi"), body)
	}
}
