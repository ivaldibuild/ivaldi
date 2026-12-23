package redact

import (
	"errors"
	"testing"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	"github.com/stretchr/testify/assert"
)

func TestMaskingLogger(t *testing.T) {
	masker := NewMasker()
	masker.Add("hunter22", "abc")
	out := loggingtest.NewRecorder()
	log := logging.With(NewMaskingLogger(out, masker), logging.F("context", "dsn=postgres://u:hunter22@db"))

	log.Info("connecting with hunter22",
		logging.F("error", errors.New("auth failed for hunter22")),
		logging.F("detail", map[string]any{"password": "hunter22"}),
		logging.F("attempt", 2),
		logging.F("short", "abc"))
	line := out.String()
	assert.NotContains(t, line, "hunter22")
	assert.Contains(t, line, "****")
	assert.Contains(t, line, "short=abc", "values shorter than four characters are not masked")
	attempt, _ := out.Entries()[0].Field("attempt")
	assert.Equal(t, 2, attempt, "numbers pass unchanged")

	masker.Remove("hunter22")
	assert.Equal(t, "hunter22", masker.Mask("hunter22"))
}
