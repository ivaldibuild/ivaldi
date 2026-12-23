package redact

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMaskingHandler(t *testing.T) {
	masker := NewMasker()
	masker.Add("hunter22", "abc")
	var out bytes.Buffer
	log := slog.New(NewMaskingHandler(slog.NewTextHandler(&out, nil), masker)).With("context", "dsn=postgres://u:hunter22@db")

	log.Info("connecting with hunter22",
		"error", errors.New("auth failed for hunter22"),
		slog.Group("detail", "password", "hunter22"),
		"short", "abc")
	line := out.String()
	assert.NotContains(t, line, "hunter22")
	assert.Contains(t, line, "****")
	assert.Contains(t, line, "short=abc", "values shorter than four characters are not masked")

	masker.Remove("hunter22")
	assert.Equal(t, "hunter22", masker.Mask("hunter22"))
}
