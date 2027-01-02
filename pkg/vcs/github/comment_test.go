package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

func TestPullRequestComments(t *testing.T) {
	posted := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST " + tokenPath:
			writeToken(w)
		case "GET /repositories/99/pulls/7":
			_, _ = w.Write([]byte(`{"title":"Fix","body":"It broke","comments":101,"user":{"login":"bot"}}`))
		case "GET /repositories/99/issues/7/comments":
			assert.Equal(t, "2", r.URL.Query().Get("page"), "the newest comments")
			_, _ = w.Write([]byte(`[{"id":3,"body":"later","created_at":"2026-01-02T00:00:00Z","author_association":"NONE","user":{"id":5,"login":"ada"}}]`))
		case "GET /repositories/99/pulls/7/comments":
			_, _ = w.Write([]byte(`[{"id":2,"in_reply_to_id":1,"body":"here","path":"a.go","original_line":4,"created_at":"2026-01-01T00:00:00Z","author_association":"OWNER","user":{"id":6,"login":"kim"}}]`))
		case "POST /repositories/99/issues/7/comments", "POST /repositories/99/pulls/7/comments/1/replies":
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			posted[r.URL.Path] = body["body"]
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, at, repo := testClient(t, server), endpoint(server), vcs.Repository{ExternalID: "99", FullName: "acme/api"}

	got, err := client.Discussion(t.Context(), at, repo, 7)
	require.NoError(t, err)
	assert.Equal(t, "Fix", got.Title)
	require.Len(t, got.Comments, 2)
	line, conversation := got.Comments[0], got.Comments[1]
	assert.Equal(t, "1", line.Thread)
	assert.Equal(t, 4, line.Line)
	assert.True(t, line.Author.Belongs)
	assert.Equal(t, "later", conversation.Body)
	assert.Equal(t, vcs.CommentAuthor{ExternalID: "5", Login: "ada"}, conversation.Author)

	require.NoError(t, client.Reply(t.Context(), at, repo, 7, "", "hello"))
	require.NoError(t, client.Reply(t.Context(), at, repo, 7, "1", "there"))
	assert.Equal(t, map[string]string{"/repositories/99/issues/7/comments": "hello", "/repositories/99/pulls/7/comments/1/replies": "there"}, posted)
}
