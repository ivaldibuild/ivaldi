package controlplane

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

func TestClient(t *testing.T) {
	var status int
	var contentType, answer string
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		got = r
		rw.Header().Set("Content-Type", contentType)
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(answer))
	}))
	defer server.Close()
	c := New(server.URL+"/", server.Client())

	status, contentType = http.StatusOK, "application/json"
	answer = `{"status":"success","data":[{"id":"m1","sequence":7,"type":"test","contract_version":1,"body":{"a":1}}]}`
	messages, err := c.Poll(t.Context(), 6, 25*time.Second)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, int64(7), messages[0].Sequence)
	assert.Equal(t, "/v1/runner/inbox?after=6&wait=25s", got.URL.String())

	answer = `{"data":{}}`
	_, err = c.Renew(t.Context())
	require.ErrorContains(t, err, "no credential")

	for _, tt := range []struct {
		status      int
		contentType string
		refused     bool
	}{
		{http.StatusConflict, "application/problem+json", true},
		{http.StatusTooManyRequests, "application/problem+json", false},
		{http.StatusInternalServerError, "application/problem+json", false},
		{http.StatusForbidden, "text/html", false}, // a proxy's page
		{http.StatusFound, "text/html", false},
	} {
		status, contentType, answer = tt.status, tt.contentType, `{"detail":"why"}`
		_, err := c.Heartbeat(t.Context(), w.Heartbeat{})
		require.Error(t, err)
		assert.Equal(t, tt.refused, Refused(err), "%d %s", tt.status, tt.contentType)
		assert.Equal(t, tt.contentType != "text/html", HasStatus(err, tt.status))
	}
}
