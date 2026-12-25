package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

// A model or mode change is scoped to one idle session. The selected value
// comes from the second read of Native, never from the unconfirmed request.
func TestComposerChoiceRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, field, value, variant string
		body                        obj
		fault                       string
		status, calls               int
	}{
		{"model", "model", "demo/demo", "high", obj{"model": obj{"providerID": "demo", "id": "demo", "variant": "high"}}, "", 204, 3},
		{"agent", "agent", "plan", "", obj{"agent": "plan"}, "", 204, 3},
		{"unknown field", "other", "plan", "", nil, "", 400, 0},
		{"unlisted model", "model", "demo/missing", "", nil, "", 400, 0},
		{"unlisted variant", "model", "demo/demo", "not-supported", nil, "", 400, 0},
		{"child mode", "agent", "child", "", nil, "", 400, 0},
		{"old generation", "agent", "plan", "", nil, "generation", 409, 0},
		{"old epoch", "agent", "plan", "", nil, "epoch", 409, 0},
		{"other workspace", "agent", "plan", "", nil, "workspace", 409, 0},
		{"running", "agent", "plan", "", nil, "running", 409, 0},
		{"submitting", "agent", "plan", "", nil, "submitting", 409, 0},
		{"read-only review", "agent", "plan", "", nil, "review", 409, 0},
		{"moved before", "agent", "plan", "", nil, "before", 409, 1},
		{"write failed", "agent", "plan", "", obj{"agent": "plan"}, "write", 502, 2},
		{"confirmation failed", "agent", "plan", "", obj{"agent": "plan"}, "read", 502, 3},
		{"moved after", "agent", "plan", "", obj{"agent": "plan"}, "after", 502, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduleFixture(t)
			f.s.composerRoutes(f.mux, f.s.sessionLookup)
			f.p.catalog.Store(&nativeCatalog{agents: []string{"build", "plan"}, listedAgents: []string{"build", "plan", "child"}, models: []string{"demo/demo"}, variants: map[string][]string{"demo/demo": {"high"}}})
			row := f.queueFixture.row
			req := obj{"field": tc.field, "value": tc.value, "variant": tc.variant, "project": row.Project, "workspace": row.Workspace, "epoch": f.p.epoch, "generation": f.s.generation}
			switch tc.fault {
			case "generation", "epoch", "workspace":
				req[tc.fault] = "old"
			case "submitting":
				f.s.submitting[row.Key] = true
			case "running":
				row.Status = "running"
			case "review":
				row.ReadOnlyReview = true
			}
			f.s.sessions[row.Key] = row
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := calls.Add(1)
				path := "/api/session/" + row.Native
				if index == 2 {
					var in obj
					if r.Method != "POST" || r.URL.Path != path+"/"+tc.field || json.NewDecoder(r.Body).Decode(&in) != nil || !reflect.DeepEqual(in, tc.body) {
						t.Errorf("unexpected Native write %s %s %v", r.Method, r.URL.Path, in)
					}
					if tc.fault == "write" {
						w.WriteHeader(500)
					} else {
						w.WriteHeader(204)
					}
					return
				}
				if r.Method != "GET" || r.URL.Path != path {
					t.Errorf("unexpected Native read %s %s", r.Method, r.URL.Path)
				}
				if index == 3 && tc.fault == "read" {
					w.WriteHeader(500)
					return
				}
				dir := f.dir
				if (index == 1 && tc.fault == "before") || (index == 3 && tc.fault == "after") {
					dir += "/moved"
				}
				out := obj{"id": row.Native, "title": row.Title, "location": obj{"directory": dir}, "agent": row.Agent}
				if index == 3 {
					out[tc.field] = tc.body[tc.field]
				}
				writeJSON(w, obj{"data": out})
			}))
			t.Cleanup(srv.Close)
			f.p.address, f.p.client = srv.URL, srv.Client()
			result := f.call(t, http.MethodPatch, "/api/sessions/"+row.Key+"/composer", req)
			if result.Code != tc.status || int(calls.Load()) != tc.calls {
				t.Fatalf("response %d, Native calls %d: %.100s", result.Code, calls.Load(), result.Body.String())
			}
			f.s.mu.Lock()
			got := f.s.sessions[row.Key]
			f.s.mu.Unlock()
			if tc.status != 204 {
				if got.Agent != row.Agent || got.Variant != row.Variant {
					t.Fatal("unconfirmed selection applied")
				}
			} else if tc.field == "agent" && got.Agent != "plan" || tc.field == "model" && got.Variant != "high" {
				t.Fatalf("agent %q, variant %q", got.Agent, got.Variant)
			}
		})
	}
}
