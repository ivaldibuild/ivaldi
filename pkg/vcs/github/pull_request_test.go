package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestPullRequestReportsTheCommitsThatLanded(t *testing.T) {
	commit := func(sha, message string, parents ...string) string {
		parent := make([]string, len(parents))
		for i, p := range parents {
			parent[i] = `{"sha":"` + p + `"}`
		}
		return `{"sha":"` + sha + `","commit":{"message":"` + message + `"},"parents":[` + strings.Join(parent, ",") + `]}`
	}
	list := func(commits ...string) string { return "[" + strings.Join(commits, ",") + "]" }
	const merged = `{"state":"closed","merged":true,"merge_commit_sha":"fff","commits":2,"title":"Fix it"}`
	proposed := list(commit("a1", "One", "0"), commit("a2", "Two", "a1"))

	for name, tt := range map[string]struct {
		pull, onBase string
		status       vcs.PullRequestStatus
		landed       []string
	}{
		"open":           {pull: `{"state":"open","merge_commit_sha":"test"}`, status: vcs.PullRequestOpen},
		"closed":         {pull: `{"state":"closed","merge_commit_sha":"test"}`, status: vcs.PullRequestClosed},
		"a merge commit": {merged, list(commit("fff", "Merge", "0", "a2"), commit("a2", "Two", "a1")), vcs.PullRequestMerged, []string{"a1", "a2", "fff"}},
		"a squash":       {merged, list(commit("fff", "Fix it", "0"), commit("0", "Before", "x")), vcs.PullRequestMerged, []string{"fff"}},
		"a rebase":       {merged, list(commit("fff", "Two", "b1"), commit("b1", "One", "0"), commit("0", "Before", "x")), vcs.PullRequestMerged, []string{"b1", "fff"}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST " + tokenPath:
					writeToken(w)
				case "GET /repositories/99/pulls/7":
					_, _ = w.Write([]byte(tt.pull))
				case "GET /repositories/99/pulls/7/commits":
					_, _ = w.Write([]byte(proposed))
				case "GET /repositories/99/commits":
					assert.Equal(t, "fff", r.URL.Query().Get("sha"))
					_, _ = w.Write([]byte(tt.onBase))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client, at := testClient(t, server), endpoint(server)
			got, err := client.PullRequest(t.Context(), at, vcs.Repository{ExternalID: "99", FullName: "acme/api"}, 7)
			require.NoError(t, err)
			assert.Equal(t, tt.status, got.Status)
			assert.Equal(t, tt.landed, got.Landed)
		})
	}
}
