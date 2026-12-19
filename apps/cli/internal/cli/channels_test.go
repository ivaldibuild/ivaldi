package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const channelJSON = `{"id":"chn_hotfix","organization_id":"org_1","application_id":"app_1",
	"lifecycle_id":"lfc_fast","slug":"hotfix","display_name":"Hotfix","description":null,
	"is_default":false,"rules":[
		{"id":"chr_refs","kind":"git_ref","artifact_id":null,"config":{"patterns":["refs/heads/hotfix/**"]},
		 "created_at":"2026-11-06T12:00:00Z","updated_at":"2026-11-06T12:00:00Z"},
		{"id":"chr_api","kind":"version","artifact_id":"art_api","config":{"range":"[2.0,3.0)","pre_release":"^$"},
		 "created_at":"2026-11-06T12:00:00Z","updated_at":"2026-11-06T12:00:00Z"}],
	"created_at":"2026-11-06T12:00:00Z","updated_at":"2026-11-06T12:00:00Z","archived_at":null}`

const artifactsJSON = `[{"id":"art_api","organization_id":"org_1","application_id":"app_1","name":"api",
	"artifact_kind":"container_image","artifact_name":"ghcr.io/acme/api","registry_id":null,"required":true,
	"source":"declared","created_at":"2026-11-06T12:00:00Z","updated_at":"2026-11-06T12:00:00Z","archived_at":null}]`

// newChannelsPlane fakes the Channel operations and the artifact list,
// recording each request and its body.
func newChannelsPlane(t *testing.T) *controlPlane {
	cp := &controlPlane{}
	mux := http.NewServeMux()
	reply := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var decoded map[string]any
			_ = json.NewDecoder(r.Body).Decode(&decoded)
			cp.requests = append(cp.requests, r)
			cp.bodies = append(cp.bodies, decoded)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"status":"success","data":`+body+`}`)
		}
	}
	mux.HandleFunc("POST /v1/applications/{id}/channels", reply(http.StatusCreated, channelJSON))
	mux.HandleFunc("GET /v1/applications/{id}/channels", reply(http.StatusOK, `[`+channelJSON+`]`))
	mux.HandleFunc("GET /v1/applications/{id}/artifacts", reply(http.StatusOK, artifactsJSON))
	mux.HandleFunc("GET /v1/channels/{id}", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("PATCH /v1/channels/{id}", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("PUT /v1/channels/{id}/lifecycle", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("POST /v1/channels/{id}/default", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("POST /v1/channels/{id}/archive", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("POST /v1/channels/{id}/restore", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("POST /v1/channels/{id}/rules", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("PUT /v1/channels/{id}/rules/{rule}", reply(http.StatusOK, channelJSON))
	mux.HandleFunc("DELETE /v1/channels/{id}/rules/{rule}", reply(http.StatusOK, channelJSON))
	cp.srv = httptest.NewServer(mux)
	t.Cleanup(cp.srv.Close)
	return cp
}

func TestChannels(t *testing.T) {
	cp := newChannelsPlane(t)
	store := memoryStore{cp.srv.URL: {AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: now.Add(time.Hour)}}

	// calls lists the requests since sent, as "METHOD path".
	calls := func(sent int) []string {
		var out []string
		for _, r := range cp.requests[sent:] {
			out = append(out, r.Method+" "+r.URL.Path)
		}
		return out
	}

	t.Run("create with a git_ref rule and a version rule on an artifact", func(t *testing.T) {
		sent := len(cp.requests)
		out, err := run(t, cp, nil, store, "channel", "create", "--application", "payments", "--name", "Hotfix",
			"--lifecycle", "lfc_fast", "--git-ref", "refs/heads/hotfix/**", "--version", " [2.0,3.0) ", "--stable",
			"--artifact", "api", "-o", "text")
		if err != nil {
			t.Fatal(err)
		}
		// The text output names the artifacts the rules check, so it reads them again.
		if got := calls(sent); !reflect.DeepEqual(got, []string{
			"GET /v1/applications/payments/artifacts", "POST /v1/applications/payments/channels",
			"GET /v1/applications/app_1/artifacts",
		}) {
			t.Errorf("calls %v", got)
		}
		body := cp.bodies[sent+1]
		want := []any{
			map[string]any{"kind": "version", "artifact_id": "art_api", "config": map[string]any{"range": "[2.0,3.0)", "pre_release": "^$"}},
			map[string]any{"kind": "git_ref", "artifact_id": "art_api", "config": map[string]any{"patterns": []any{"refs/heads/hotfix/**"}}},
		}
		if body["display_name"] != "Hotfix" || body["lifecycle_id"] != "lfc_fast" || !reflect.DeepEqual(body["rules"], want) {
			t.Errorf("body %v", body)
		}
		if _, ok := body["slug"]; ok {
			t.Errorf("no slug was given, so none is sent: %v", body)
		}
		for _, line := range []string{
			"Channel Hotfix (chn_hotfix) is active in Application app_1, following Lifecycle lfc_fast.",
			"chr_refs                         every Build is built from refs/heads/hotfix/**",
			"chr_api                          the api Build's version is in [2.0,3.0), stable versions only",
		} {
			if !strings.Contains(out, line) {
				t.Errorf("text output %q lacks %q", out, line)
			}
		}
	})

	t.Run("rule flags are checked before anything is sent", func(t *testing.T) {
		sent := len(cp.requests)
		create := []string{"channel", "create", "--application", "app_1", "--name", "Betas", "--lifecycle", "lfc_1"}
		for _, c := range []struct {
			flags []string
			want  string
		}{
			{[]string{"--pre-release", "^rc"}, "apply to a --version range"},
			{[]string{"--version", "2.0", "--version-pattern", "^b"}, "not both"},
			{[]string{"--version", "2.0", "--stable", "--pre-release", "^rc"}, "--pre-release or --stable"},
			{[]string{"--version", "[3.0,2.0)"}, "contains no versions"},
			{[]string{"--git-ref", "main"}, "must be a full ref"},
			{[]string{"--artifact", "api"}, "--artifact scopes a rule"},
		} {
			if _, err := run(t, cp, nil, store, append(create, c.flags...)...); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v: error %v, want %q", c.flags, err, c.want)
			}
		}
		if _, err := run(t, cp, nil, store, "channel", "rule", "add", "chn_hotfix",
			"--version", "2.0", "--git-ref", "refs/heads/main"); err == nil || !strings.Contains(err.Error(), "give one rule") {
			t.Errorf("rule add takes one rule: %v", err)
		}
		if _, err := run(t, cp, nil, store, "channel", "update", "chn_hotfix"); err == nil ||
			!strings.Contains(err.Error(), "give --name, --slug, --description, or --lifecycle") {
			t.Errorf("update with nothing to change: %v", err)
		}
		if got := calls(sent); len(got) != 0 {
			t.Errorf("sent %v", got)
		}
	})

	t.Run("an unknown artifact is refused", func(t *testing.T) {
		_, err := run(t, cp, nil, store, "channel", "create", "--application", "app_1", "--name", "Betas",
			"--lifecycle", "lfc_1", "--version", "2.0", "--artifact", "worker")
		if err == nil || !strings.Contains(err.Error(), `application app_1 has no active artifact "worker"`) {
			t.Errorf("error %v", err)
		}
	})

	t.Run("list", func(t *testing.T) {
		out, err := run(t, cp, nil, store, "channel", "list", "--application", "app_1", "--all", "-o", "text")
		if err != nil {
			t.Fatal(err)
		}
		r := cp.requests[len(cp.requests)-1]
		if r.URL.Path != "/v1/applications/app_1/channels" || r.URL.Query().Get("include_archived") != "true" {
			t.Errorf("path %s, query %s", r.URL.Path, r.URL.RawQuery)
		}
		if !strings.Contains(out, "chn_hotfix") || !strings.Contains(out, "Hotfix, 2 rules") {
			t.Errorf("text output %q", out)
		}
	})

	t.Run("update sends what changed, then the Lifecycle", func(t *testing.T) {
		sent := len(cp.requests)
		if _, err := run(t, cp, nil, store, "channel", "update", "chn_hotfix", "--name", "Hotfixes",
			"--description", "", "--lifecycle", "lfc_std"); err != nil {
			t.Fatal(err)
		}
		if got := calls(sent); !reflect.DeepEqual(got, []string{
			"PATCH /v1/channels/chn_hotfix", "PUT /v1/channels/chn_hotfix/lifecycle",
		}) {
			t.Errorf("calls %v", got)
		}
		if body := cp.bodies[sent]; !reflect.DeepEqual(body, map[string]any{"display_name": "Hotfixes", "description": ""}) {
			t.Errorf("update body %v", body)
		}
		if body := cp.bodies[sent+1]; body["lifecycle_id"] != "lfc_std" {
			t.Errorf("lifecycle body %v", body)
		}
	})

	t.Run("rules are added, replaced, and removed one at a time", func(t *testing.T) {
		sent := len(cp.requests)
		if _, err := run(t, cp, nil, store, "channel", "rule", "add", "chn_hotfix",
			"--version-pattern", `^build-\d+$`, "--artifact", "art_api"); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t, cp, nil, store, "channel", "rule", "update", "chn_hotfix", "chr_refs",
			"--git-ref", "refs/heads/hotfix/**", "--git-ref", "refs/heads/patch/**"); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t, cp, nil, store, "channel", "rule", "remove", "chn_hotfix", "chr_api"); err != nil {
			t.Fatal(err)
		}
		if got := calls(sent); !reflect.DeepEqual(got, []string{
			"GET /v1/channels/chn_hotfix", "GET /v1/applications/app_1/artifacts", "POST /v1/channels/chn_hotfix/rules",
			"PUT /v1/channels/chn_hotfix/rules/chr_refs",
			"DELETE /v1/channels/chn_hotfix/rules/chr_api",
		}) {
			t.Errorf("calls %v", got)
		}
		added := cp.bodies[sent+2]
		if !reflect.DeepEqual(added, map[string]any{
			"kind": "version", "artifact_id": "art_api", "config": map[string]any{"pattern": `^build-\d+$`},
		}) {
			t.Errorf("added %v", added)
		}
		replaced := cp.bodies[sent+3]
		if !reflect.DeepEqual(replaced["config"], map[string]any{"patterns": []any{"refs/heads/hotfix/**", "refs/heads/patch/**"}}) {
			t.Errorf("replaced %v", replaced)
		}
	})

	t.Run("set-default, archive, and restore", func(t *testing.T) {
		sent := len(cp.requests)
		for _, verb := range []string{"set-default", "archive", "restore", "get"} {
			if _, err := run(t, cp, nil, store, "channel", verb, "chn_hotfix"); err != nil {
				t.Fatalf("%s: %v", verb, err)
			}
		}
		if got := calls(sent); !reflect.DeepEqual(got, []string{
			"POST /v1/channels/chn_hotfix/default", "POST /v1/channels/chn_hotfix/archive",
			"POST /v1/channels/chn_hotfix/restore", "GET /v1/channels/chn_hotfix",
		}) {
			t.Errorf("calls %v", got)
		}
	})
}
