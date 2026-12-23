package logging

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestWrappedLoggersReportTheirCaller(t *testing.T) {
	var out bytes.Buffer
	core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&out), zapcore.DebugLevel)
	var log Logger = &zapLogger{logger: zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1))}

	With(With(log, F("a", 1)), F("b", 2)).Info("hello")

	assert.Contains(t, out.String(), "logging/caller_test.go")
	assert.Contains(t, out.String(), `"a":1,"b":2`)
}
