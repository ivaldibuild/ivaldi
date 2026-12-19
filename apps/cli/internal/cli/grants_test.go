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

const grantsPage = `{"items":[
	{"id":"grt_sa","role":"admin","role_id":"rol_admin","resource_id":"wsp_1",
	 "principal":{"id":"prn_ci","kind":"service_account","display_name":"GitHub Actions","status":"active"},
	 "group":null,"granted_by_principal_id":"prn_ada","expires_at":"2026-12-06T12:00:00Z","created_at":"2026-11-06T12:00:00Z"},
	{"id":"grt_team","role":"viewer","role_id":"rol_viewer","resource_id":"org_1","principal":null,
	 "group":{"id":"grp_1","name":"Payments","source":"team","team_id":"team_1"},
	 "granted_by_principal_id":"prn_ada","expires_at":null,"created_at":"2026-11-06T12:00:00Z"}],
	"total_count":2,"has_next":false,"has_previous":false,"next_cursor":null,"previous_cursor":null}`

// newGrantsPlane fakes the grant operations. Removing grt_owner is refused
// as the last owner's.
func newGrantsPlane(t *testing.T) *controlPlane {
	cp := &controlPlane{}
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cp.requests = append(cp.requests, r)
		cp.bodies = append(cp.bodies, body)
	}
	ok := func(w http.ResponseWriter, status int, data string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"status":"success","data":`+data+`}`)
	}
	mux.HandleFunc("POST /v1/grants", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		ok(w, http.StatusCreated, `{"id":"grt_sa","role":"admin","role_id":"rol_admin","resource_id":"wsp_1",
			"principal":{"id":"prn_ci","kind":"service_account","display_name":"GitHub Actions","status":"active"},
			"group":null,"granted_by_principal_id":"prn_ada","expires_at":"2026-12-06T12:00:00Z","created_at":"2026-11-06T12:00:00Z"}`)
	})
	mux.HandleFunc("GET /v1/grants", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		ok(w, http.StatusOK, grantsPage)
	})
	mux.HandleFunc("DELETE /v1/grants/{id}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if r.PathValue("id") == "grt_owner" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"title":"Conflict","status":409,"detail":"this is the Organization's last owner; grant owner to someone else first"}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	cp.srv = httptest.NewServer(mux)
	t.Cleanup(cp.srv.Close)
	return cp
}

func TestGrants(t *testing.T) {
	cp := newGrantsPlane(t)
	store := memoryStore{cp.srv.URL: {AccessToken: "at-1", RefreshToken: "rt-1", ExpiresAt: now.Add(time.Hour)}}

	t.Run("create grants a role to a principal until it expires", func(t *testing.T) {
		out, err := run(t, cp, nil, store, "grant", "create", "--role", "admin", "--resource", "wsp_1",
			"--principal", "prn_ci", "--expires-in", "30d", "-o", "text")
		if err != nil {
			t.Fatal(err)
		}
		body := cp.bodies[len(cp.bodies)-1]
		want := map[string]any{"role": "admin", "resource_id": "wsp_1", "principal_id": "prn_ci", "expires_at": "2026-12-06T12:00:00Z"}
		if !reflect.DeepEqual(body, want) {
			t.Errorf("body %v", body)
		}
		if !strings.Contains(out, "Granted admin on wsp_1 to service_account GitHub Actions (prn_ci) (grt_sa), expires 2026-12-06T12:00:00Z.") {
			t.Errorf("text output %q", out)
		}
	})

	t.Run("create checks its flags before sending", func(t *testing.T) {
		sent := len(cp.requests)
		base := []string{"grant", "create", "--resource", "wsp_1"}
		for _, c := range []struct {
			flags []string
			want  string
		}{
			{[]string{"--role", "editor", "--team", "team_1"}, `--role "editor" must be owner, admin, member, or viewer`},
			{[]string{"--role", "viewer"}, "at least one of the flags in the group [principal group team] is required"},
			{[]string{"--role", "viewer", "--team", "team_1", "--group", "grp_1"}, "were all set"},
			{[]string{"--role", "viewer", "--team", "team_1", "--expires-in", "soon"}, "must be days, such as 90d"},
			{[]string{"--role", "viewer", "--team", "team_1", "--expires-at", "2026-01-01T00:00:00Z"}, "must be in the future"},
		} {
			if _, err := run(t, cp, nil, store, append(base, c.flags...)...); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v: error %v, want %q", c.flags, err, c.want)
			}
		}
		if len(cp.requests) != sent {
			t.Error("nothing was sent")
		}
	})

	t.Run("list marks the grants it inherits", func(t *testing.T) {
		out, err := run(t, cp, nil, store, "grant", "list", "--resource", "wsp_1", "--inherited", "--order", "desc", "-o", "text")
		if err != nil {
			t.Fatal(err)
		}
		q := cp.requests[len(cp.requests)-1].URL.Query()
		if q.Get("resource_id") != "wsp_1" || q.Get("include_ancestors") != "true" || q.Get("sort_order") != "desc" ||
			q.Get("limit") != "50" || q.Has("include_expired") {
			t.Errorf("query %s", q.Encode())
		}
		for _, line := range []string{
			"grt_sa                           admin    service_account GitHub Actions (prn_ci), expires 2026-12-06T12:00:00Z",
			"grt_team                         viewer   Team team_1 (from org_1), never expires",
			"2 of 2",
		} {
			if !strings.Contains(out, line) {
				t.Errorf("text output %q lacks %q", out, line)
			}
		}
	})

	t.Run("remove", func(t *testing.T) {
		out, err := run(t, cp, nil, store, "grant", "remove", "grt_sa", "-o", "text")
		if err != nil {
			t.Fatal(err)
		}
		r := cp.requests[len(cp.requests)-1]
		if r.Method != http.MethodDelete || r.URL.Path != "/v1/grants/grt_sa" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if !strings.Contains(out, "Grant grt_sa is removed.") {
			t.Errorf("text output %q", out)
		}

		_, err = run(t, cp, nil, store, "grant", "remove", "grt_owner")
		if err == nil || err.Error() != "this is the Organization's last owner; grant owner to someone else first" {
			t.Errorf("error %v", err)
		}
	})
}
