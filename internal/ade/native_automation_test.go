package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const automationRoot = mediaRoot + "/automations"

// No real scheduled work is created. Native's actual directory query
// includes sibling worktrees even when they have a different directory.
func TestAutomationUsesWorkspaceAndVerifiedSession(t *testing.T) {
	f := newMediaFixture(t)
	listing := []obj{
		{"id": "aut_keep", "directory": f.root, "sessionID": "ses_owner", "action": obj{"type": "shell", "command": "echo demo"}, "timeout": "10 minutes"},
		{"id": "aut_sibling", "directory": f.other, "sessionID": "ses_other"},
		{"id": "aut_wrong_owner", "directory": f.root, "sessionID": "ses_other"},
		{"id": "aut_target", "directory": f.root, "sessionID": "ses_owner", "action": obj{"type": "prompt", "to": obj{"session": "ses_other"}}},
		{"id": "aut_no_directory", "sessionID": "ses_owner"},
		{"id": "aut_review", "directory": f.root, "sessionID": "ses_readonly"},
		{"id": "aut_old", "directory": f.root, "sessionID": "ses_old"},
	}
	var writes []obj
	var paths []string
	live, reply := f.root, f.root
	f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			switch r.URL.Path {
			case nativeAutomationPath:
				if r.URL.Query().Get("directory") != f.root {
					t.Fatal("unscoped list")
				}
				writeJSON(w, obj{"data": listing})
			case "/api/session/ses_owner", "/api/session/ses_target":
				writeJSON(w, obj{"data": obj{"id": strings.TrimPrefix(r.URL.Path, "/api/session/"), "location": obj{"directory": live}}})
			default:
				t.Fatal("unexpected Native lookup", r.URL.Path)
			}
			return
		}
		var got obj
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
		}
		paths = append(paths, r.URL.Path)
		writes = append(writes, got)
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		writeJSON(w, obj{"data": obj{"id": "aut_keep", "directory": reply, "sessionID": "ses_owner", "name": "local", "action": got["action"]}})
	})
	list := f.request(t, 200, "GET", automationRoot+mediaScope, nil)
	var visible struct{ Automations []obj }
	if err := json.Unmarshal(list.Body.Bytes(), &visible); err != nil || len(visible.Automations) != 1 || visible.Automations[0]["id"] != "aut_keep" {
		t.Fatal("list escaped workspace", list.Body)
	}
	for _, change := range []struct {
		method, suffix string
		body           obj
	}{
		{"PATCH", "", obj{"name": "elsewhere"}}, {"DELETE", "", nil}, {"POST", "/pause", nil}, {"POST", "/run", nil}, {"POST", "/resume", nil},
	} {
		for _, id := range []string{"aut_sibling", "aut_wrong_owner", "aut_target", "aut_review", "aut_no_directory", "aut_old", "aut_unknown"} {
			f.request(t, 404, change.method, automationRoot+"/"+id+change.suffix+mediaScope, change.body)
		}
	}
	trigger := obj{"type": "cron", "cron": "30 8 * * 1-5", "tz": "Asia/Seoul"}
	shell := obj{"type": "shell", "command": "echo demo"}
	post := func(id string, action obj) obj {
		return obj{"sessionID": id, "trigger": trigger, "name": "demo", "action": action}
	}
	for _, id := range []string{"ses_other", "ses_old", "ses_invalid", "ses_archive", "ses_readonly"} {
		f.request(t, 409, "POST", automationRoot+mediaScope, post(id, shell))
		f.request(t, 409, "POST", automationRoot+mediaScope, post("ses_owner", obj{"type": "prompt", "prompt": "hello", "to": obj{"session": id}}))
	}
	conflict := post("ses_owner", shell)
	conflict["workspace"] = "worktree"
	f.request(t, 400, "POST", automationRoot+mediaScope, conflict)
	f.request(t, 400, "POST", automationRoot+"/wrong/run"+mediaScope, nil)
	f.request(t, 400, "POST", automationRoot+"/aut_keep/other"+mediaScope, nil)
	f.request(t, 400, "POST", automationRoot+mediaScope, nil)
	f.request(t, 400, "PATCH", automationRoot+"/aut_keep"+mediaScope, obj{"sessionID": "ses_owner"})
	live = f.other
	f.request(t, 409, "POST", automationRoot+mediaScope, post("ses_owner", shell))
	f.request(t, 409, "POST", automationRoot+"/aut_keep/run"+mediaScope, nil)
	live = f.root
	if len(writes) != 0 {
		t.Fatal("unexpected cross-scope writes", paths)
	}
	for _, action := range []obj{
		shell, {"type": "code", "code": "return {}", "args": obj{"flag": true}},
		{"type": "prompt", "prompt": "hello", "to": obj{"session": "ses_target"}},
	} {
		for _, verb := range []string{"POST", "PATCH"} {
			body := post("ses_owner", action)
			path := automationRoot
			if verb == "PATCH" {
				delete(body, "sessionID")
				path += "/aut_keep"
			}
			if action["type"] != "prompt" {
				body["timeout"] = "2 minutes"
			}
			f.request(t, 200, verb, path+mediaScope, body)
			if verb == "POST" {
				body["directory"] = f.root
			} else if action["type"] == "prompt" {
				body["timeout"] = false
			}
			if len(writes) == 0 || !reflect.DeepEqual(body, writes[len(writes)-1]) {
				t.Fatalf("%s %s body %v", verb, action["type"], writes)
			}
		}
	}
	if len(writes) != 6 {
		t.Fatalf("writes %d", len(writes))
	}
	for _, act := range []string{"run", "resume", "pause"} {
		f.request(t, 200, "POST", automationRoot+"/aut_keep/"+act+mediaScope, nil)
		if paths[len(paths)-1] != nativeAutomationPath+"/aut_keep/"+act {
			t.Fatal("wrong control operation")
		}
	}
	f.request(t, 204, "DELETE", automationRoot+"/aut_keep"+mediaScope, nil)
	reply = f.other
	f.request(t, 502, "POST", automationRoot+mediaScope, post("ses_owner", shell))
}

func TestAutomationInputRefusesUnknownTargetsAndMissingTriggers(t *testing.T) {
	const directory = "/fixture/project"
	def := func() obj {
		return obj{"name": "a", "action": obj{"type": "shell", "command": "echo test"}, "trigger": obj{"type": "every", "every": "1 hour"}, "sessionID": "ses_owner"}
	}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"name", " "}, {"trigger", nil}, {"trigger", obj{"type": "cron", "cron": ""}}, {"trigger", obj{"type": "manual"}},
		{"action", obj{"type": "command", "command": "echo"}}, {"action", obj{"type": "code", "code": " "}},
		{"action", obj{"type": "shell", "command": "x", "to": obj{"session": "ses_target"}}},
		{"action", obj{"type": "prompt", "prompt": "hello", "to": obj{"subagent": "hidden"}}},
		{"timeout", 120000}, {"timeout", false}, {"timeout", " "}, {"directory", "/other"}, {"sessionID", ""}, {"extra", false},
	} {
		body := def()
		body[tc.field] = tc.value
		if prepareAutomation(body, nil, directory) == nil {
			t.Errorf("accepted %s = %v", tc.field, tc.value)
		}
	}
	body := def()
	body["action"] = obj{"type": "prompt", "prompt": "ok"}
	body["timeout"] = "1 hour"
	if prepareAutomation(body, nil, directory) == nil {
		t.Fatal("timeout sent for prompt")
	}
	for _, body := range []obj{{"trigger": obj{"type": "at", "at": "in 20 minutes"}}, {"timeout": false}, {"name": "changed"}} {
		if err := prepareAutomation(body, def(), directory); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []int{403, 404, 500} {
		f := newMediaFixture(t)
		f.provider.client.Transport = mediaTransport(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		want := 200
		if status == 500 {
			want = 502
		}
		rr := f.request(t, want, "GET", automationRoot+mediaScope, nil)
		if want == 200 && (!strings.Contains(rr.Body.String(), `"supported":false`) || !strings.Contains(rr.Body.String(), `"reason"`)) {
			t.Fatal(rr.Body)
		}
		rr = httptest.NewRecorder()
		req := httptest.NewRequest("POST", automationRoot+mediaScope, strings.NewReader("{"))
		f.mux.ServeHTTP(rr, req)
		if rr.Code != 400 {
			t.Fatal(rr.Code)
		}
	}
}
