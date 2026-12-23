package helm

import (
	"log/slog"
	"testing"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/logging/loggingtest"
	"github.com/stretchr/testify/assert"
)

func TestSlogHandlerPassesHelmLinesOn(t *testing.T) {
	out := loggingtest.NewRecorder()
	log := slog.New(newSlogHandler(out)).WithGroup("helm").With("release", "web")

	log.Debug("pulling chart", "digest", "sha256:abc", slog.Group("chart", "version", "1.2.0"))
	log.Warn("upgrade failed", "attempt", 2)

	entries := out.Entries()
	if assert.Len(t, entries, 2) {
		assert.Equal(t, loggingtest.Entry{Level: "debug", Message: "pulling chart", Fields: []logging.Field{
			logging.F("helm.release", "web"), logging.F("helm.digest", "sha256:abc"), logging.F("helm.chart.version", "1.2.0"),
		}}, entries[0])
		assert.Equal(t, "warn", entries[1].Level)
		attempt, _ := entries[1].Field("helm.attempt")
		assert.Equal(t, int64(2), attempt)
	}
}
