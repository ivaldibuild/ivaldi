//go:build local

package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/local"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestRefreshBeforeHarnessStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var issued sync.Once
	api := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var data any
		switch req.URL.Path {
		case "/v1/worker/sessions/test/credentials":
			creds := w.SessionCredentials{Token: "fresh", ExpiresAt: time.Now().Add(time.Hour)}
			issued.Do(func() {
				creds.Token = "initial"
				creds.ExpiresAt = time.Now().Add(time.Second)
			})
			data = creds
		case "/v1/worker/sessions/test/finish":
			data = w.WorkerStatus{ID: "test", Status: "succeeded"}
		case "/v1/worker/sessions/test/events":
			data = w.WorkerStatus{ID: "test", Status: "running"}
		default:
			t.Errorf("unexpected endpoint %s", req.URL.Path)
			rw.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": data})
	}))
	defer api.Close()
	run := &Run{owner: NewSessions(SessionOptions{Client: Client{BaseURL: api.URL, HTTP: api.Client()}, Logger: logging.Nop()}), spec: w.ClaimedSession{ID: "test"}}
	first := make(chan string, 1)
	probe := harnessFunc(func(_ context.Context, in Input) (string, error) {
		first <- in.Credentials().Token
		return "", nil
	})
	config := sandbox.Config{Provider: local.Provider{}, ReconnectTimeout: 10 * time.Second}
	err := run.ExecuteInSandbox(ctx, probe, config, func(in Input) (http.Handler, error) {
		initial := in.Credentials()
		assert.Equal(t, "initial", initial.Token)
		// Hold provisioning until the initial credential is stale.
		time.Sleep(time.Until(initial.ExpiresAt))
		return http.NotFoundHandler(), nil
	})
	require.NoError(t, err)
	require.Equal(t, "fresh", <-first)
}
