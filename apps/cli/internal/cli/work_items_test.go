package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestWorkItemCommands(t *testing.T) {
	const item = `{"id":"wki_a","title":"Search","number":5,"status":"open","acceptance_criteria":[{"id":"wac_a","description":"Find results"}]}`
	for _, tc := range []struct{ args, method, path, body string }{
		{"create --project p --title Search --criterion Find --criterion Sort --kind feature --label ui", "POST", "/projects/p/work-items", `{"title":"Search","kind":"feature","labels":["ui"],"acceptance_criteria":["Find","Sort"]}`},
		{"get wki_a", "GET", "/work-items/wki_a", ""},
		{"get 5 --project p", "GET", "/projects/p/work-items/5", ""},
		{"list --project p --team t --assignee a --status open --all", "GET", "/projects/p/work-items", ""},
		{"update wki_a --description= --clear-labels --priority high", "PATCH", "/work-items/wki_a", `{"description":"","labels":[],"priority":"high"}`},
		{"status wki_a blocked --reason Design", "PUT", "/work-items/wki_a/status", `{"status":"blocked","blocked_reason":"Design"}`},
		{"assign wki_a a", "PUT", "/work-items/wki_a/assignee", `{"assignee_principal_id":"a"}`},
		{"assign wki_a --clear", "DELETE", "/work-items/wki_a/assignee", ""},
		{"archive wki_a", "POST", "/work-items/wki_a/archive", ""},
		{"restore wki_a", "POST", "/work-items/wki_a/restore", ""},
		{"criterion add wki_a --description Search", "POST", "/work-items/wki_a/criteria", `{"description":"Search"}`},
		{"criterion update wki_a wac_a --description Filter", "PUT", "/work-items/wki_a/criteria/wac_a", `{"description":"Filter"}`},
		{"criterion update wki_a wac_a --position 0", "PUT", "/work-items/wki_a/criteria/wac_a/position", `{"position":0}`},
		{"criterion meet wki_a wac_a --kind check --reference test1", "PUT", "/work-items/wki_a/criteria/wac_a/met", `{"kind":"check","reference":"test1"}`},
		{"criterion meet wki_a wac_a --clear", "DELETE", "/work-items/wki_a/criteria/wac_a/met", ""},
		{"criterion remove wki_a wac_a", "DELETE", "/work-items/wki_a/criteria/wac_a", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			cp := &controlPlane{}
			cp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.Path != "/v1"+tc.path {
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
				if tc.body != "" {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					var expected map[string]any
					if err := json.Unmarshal([]byte(tc.body), &expected); err != nil {
						t.Error(err)
					}
					if !reflect.DeepEqual(body, expected) {
						t.Errorf("got %v, want %v", body, expected)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				data := item
				if strings.HasPrefix(tc.args, "create") {
					w.WriteHeader(http.StatusCreated)
				}
				if strings.HasPrefix(tc.args, "list") {
					q := r.URL.Query()
					if q.Get("owner_team_id") != "t" || q.Get("assignee_principal_id") != "a" || q.Get("status") != "open" || q.Get("include_archived") != "true" {
						t.Errorf("filters %v", q)
					}
					data = `{"items":[` + item + `],"total_count":1}`
				}
				fmt.Fprintf(w, `{"status":"success","data":%s}`, data)
			}))
			defer cp.srv.Close()
			args := append([]string{"work-item"}, strings.Fields(tc.args)...)
			out, err := run(t, cp, githubTag(), memoryStore{}, args...)
			if err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, "wki_a") {
				t.Fatalf("output %s, err %v", out, err)
			}
		})
	}
}

func TestWorkItemRejectsIncompleteChanges(t *testing.T) {
	cp := newControlPlane(t)
	for _, args := range []string{"update wki_a", "status wki_a blocked", "assign wki_a", "criterion meet wki_a wac_a", "criterion update wki_a wac_a --position -1"} {
		_, err := run(t, cp, githubTag(), memoryStore{}, strings.Fields("work-item "+args)...)
		if err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	if len(cp.requests) != 0 {
		t.Error("invalid commands reached the server")
	}
}
