package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestReleasePromote(t *testing.T) {
	const target = `{"id":%q,"display_name":%q,"current":%t,"deployment_id":null,"deployment_status":null,"problem":%s}`
	environment := func(id, slug, targets, promotable string) string {
		return fmt.Sprintf(`{"id":%q,"slug":%q,"display_name":%q,"succeeded":false,"execution_enabled":true,"targets":[%s],"promotable_target_ids":[%s]}`,
			id, slug, slug, targets, promotable)
	}
	phase := func(name, status, reason, environment string) string {
		return fmt.Sprintf(`{"id":%q,"name":%q,"optional":false,"status":%q,"reason":%q,"environments":[%s]}`, name, name, status, reason, environment)
	}
	staging := func(current bool, problem, promotable string) string {
		return environment("env_s", "staging", fmt.Sprintf(target, "tgt_s", "eu", current, problem), promotable)
	}
	production := func(promotable string) string {
		return environment("env_p", "production", fmt.Sprintf(target, "tgt_p", "eu", false, "null"), promotable)
	}
	ready := func(problem string) string {
		return `{"release_id":"rel_1","lifecycle_id":"lfc_1","next_environment_ids":["env_p"],"reason":"","phases":[` +
			phase("Testing", "complete", "", staging(true, problem, "")) + "," + phase("Production", "open", "", production(`"tgt_p"`)) + `]}`
	}
	waiting := `{"release_id":"rel_1","lifecycle_id":"lfc_1","next_environment_ids":["env_s"],"reason":"","phases":[` +
		phase("Testing", "open", "", staging(false, "null", `"tgt_s"`)) + "," +
		phase("Production", "waiting", "the release needs a successful deployment in staging first", production("")) + `]}`
	finished := `{"release_id":"rel_1","lifecycle_id":"lfc_1","next_environment_ids":[],"reason":"the release has been through every phase of its lifecycle","phases":[]}`

	for _, c := range []struct {
		name     string
		progress string
		args     []string
		target   string
		fails    string
	}{
		{name: "to the next Environment", progress: ready("null"), target: "tgt_p"},
		{name: "after a problem in the one before", progress: ready(`"rolled_back"`), args: []string{"--to", "production"}, target: "tgt_p"},
		{name: "to the first Environment", progress: waiting, target: "tgt_s"},
		{name: "not past one it needs first", progress: waiting, args: []string{"--to", "production"}, fails: "needs a successful deployment in staging first"},
		{name: "not where it already runs", progress: ready("null"), args: []string{"--to", "staging"}, fails: "already runs there"},
		{name: "not to an unknown Environment", progress: ready("null"), args: []string{"--to", "prod"}, fails: `no environment "prod"`},
		{name: "not past the end", progress: finished, fails: "every phase"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var sent []any
			mux := http.NewServeMux()
			mux.HandleFunc("GET /v1/releases/rel_1/progress", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"status":"success","data":`+c.progress+`}`)
			})
			mux.HandleFunc("POST /v1/releases/rel_1/deployments", func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				sent = body["target_ids"].([]any)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprintf(w, `{"status":"success","data":[{"id":"dep_1","target_id":%q,"status":"awaiting_approval"}]}`, sent[0])
			})
			cp := &controlPlane{srv: httptest.NewServer(mux)}
			t.Cleanup(cp.srv.Close)

			out, err := run(t, cp, map[string]string{"IVALDI_API_TOKEN": "ivt_1"}, memoryStore{},
				append([]string{"release", "promote", "rel_1", "-o", "text"}, c.args...)...)
			if c.fails != "" {
				if err == nil || !strings.Contains(err.Error(), c.fails) {
					t.Errorf("error %v, want %q", err, c.fails)
				}
				if sent != nil {
					t.Errorf("nothing should be deployed, got %v", sent)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(sent, []any{c.target}) {
				t.Errorf("deployed to %v, want %s", sent, c.target)
			}
			if !strings.Contains(out, "is waiting for approval") {
				t.Errorf("output %q", out)
			}
		})
	}
}
