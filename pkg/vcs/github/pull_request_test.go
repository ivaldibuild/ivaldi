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

func TestOpenPullRequestReturnsTheOneAlreadyOpen(t *testing.T) {
	const pull = `{"number":7,"html_url":"https://github.com/acme/api/pull/7","base":{"ref":"main"}}`
	in := vcs.PullRequestInput{Head: "ivaldi/ses_1/fix#1", Base: "main", Title: "Fix it", Body: "Done."}
	var created map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.EscapedPath() {
		case "POST " + tokenPath:
			writeToken(w)
		case "GET /repositories/99/git/ref/heads/ivaldi/ses_1/fix%231":
			_, _ = w.Write([]byte(`{"object":{"sha":"abc"}}`))
		case "GET /repositories/99/pulls":
			assert.Equal(t, "acme:"+in.Head, r.URL.Query().Get("head"))
			assert.Equal(t, "open", r.URL.Query().Get("state"))
			if created == nil {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte("[" + pull + "]"))
		case "POST /repositories/99/pulls":
			assert.Nil(t, created, "a second pull request")
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&created))
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(pull))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, at := testClient(t, server), endpoint(server)
	repo := vcs.Repository{ExternalID: "99", FullName: "acme/api"}

	sha, err := client.Branch(t.Context(), at, repo, in.Head)
	require.NoError(t, err)
	assert.Equal(t, "abc", sha)
	for _, missing := range []string{"other", "../../pulls", ""} {
		_, err = client.Branch(t.Context(), at, repo, missing)
		require.ErrorIs(t, err, vcs.ErrNotFound)
	}

	want := vcs.PullRequest{Number: 7, URL: "https://github.com/acme/api/pull/7", Base: "main"}
	for range 2 {
		got, err := client.OpenPullRequest(t.Context(), at, repo, in)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	assert.Equal(t, map[string]string{"head": in.Head, "base": in.Base, "title": in.Title, "body": in.Body}, created)
}
