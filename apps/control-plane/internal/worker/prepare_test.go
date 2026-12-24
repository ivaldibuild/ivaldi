package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestTailHidesASecretCutInHalf(t *testing.T) {
	secret := strings.Repeat("s", 5000)
	mask := redact.NewMasker()
	mask.Add(secret)
	// The cut falls inside one copy. Masking the others shortens the output
	// so much that its length limit alone would not drop the partial one.
	var end tail
	for range 20 {
		_, _ = end.Write([]byte(secret + "\n"))
	}
	_, _ = end.Write([]byte(strings.Repeat("x", 6000) + " token=" + secret + "\x00 last line"))
	output, truncated := end.masked(mask)
	require.True(t, truncated)
	require.NotContains(t, output, "ss")
	require.True(t, strings.HasSuffix(output, " token=**** last line"))

	uncut := tail{kept: []byte(strings.Repeat("x", maxStepOutput+1))}
	output, truncated = uncut.masked(mask)
	require.True(t, truncated)
	require.Len(t, output, maxStepOutput)

	short := tail{kept: []byte("ok\n")}
	output, truncated = short.masked(mask)
	require.False(t, truncated)
	require.Equal(t, "ok\n", output)
}

func TestSetupEventKeepsTheEndOfItsOutput(t *testing.T) {
	// Each control character takes six bytes in JSON.
	body, err := eventBody(redact.NewMasker(), Event{Kind: "setup", Body: map[string]any{
		"command": "make", "output": strings.Repeat("\x1b", maxStepOutput) + "the error"}})
	require.NoError(t, err)
	require.LessOrEqual(t, len(body), maxEventBytes)
	require.Contains(t, string(body), `the error"`)
	require.Contains(t, string(body), `"truncated":true`)
}

func TestSessionEndsAtItsMaximumDuration(t *testing.T) {
	finished := make(chan w.FinishSession, 1)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var data any = w.WorkerStatus{}
		if strings.HasSuffix(req.URL.Path, "/credentials") {
			expiry := time.Now().Add(time.Hour)
			data = w.SessionCredentials{Token: "secret", ExpiresAt: expiry, Git: []w.GitCredential{{ExpiresAt: expiry}}}
		} else if strings.HasSuffix(req.URL.Path, "/finish") {
			var finish w.FinishSession
			assert.NoError(t, json.NewDecoder(req.Body).Decode(&finish))
			finished <- finish
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": data})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	run := &Run{owner: NewSessions(SessionOptions{Client: Client{BaseURL: server.URL, HTTP: server.Client()}, Logger: logging.Nop()}),
		spec: w.ClaimedSession{ID: "ses_1", Profile: w.WorkerProfile{MaxDuration: "1s"}}}
	require.ErrorContains(t, run.Execute(ctx, scriptedHarness{started: make(chan struct{})}), "maximum duration")
	require.Equal(t, w.FinishSession{Status: "failed", Reason: "timed_out"}, <-finished)
}
