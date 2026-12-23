package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// The to-do tool is turned on in the environment of the one process, next to
// the Surface tool or alone, and never unless asked for.
func TestTheTodoToolIsTurnedOnForTheProcessAlone(t *testing.T) {
	for _, tc := range []struct {
		name          string
		config        Config
		bridge        bool
		plugins, todo bool
	}{
		{"off", Config{}, true, true, false},
		{"on", Config{TodoTool: true}, true, true, true},
		{"on without the tools of ez-code", Config{TodoTool: true, PluginPolicy: "disabled"}, true, false, true},
		{"off without the tools of ez-code", Config{PluginPolicy: "disabled"}, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := providerEnvironment(t, tc.config, tc.bridge)
			var overlay obj
			i := slices.IndexFunc(env, func(s string) bool { return strings.HasPrefix(s, "OPENCODE_CONFIG_CONTENT=") })
			if i >= 0 {
				if err := json.Unmarshal([]byte(strings.TrimPrefix(env[i], "OPENCODE_CONFIG_CONTENT=")), &overlay); err != nil {
					t.Fatal(err)
				}
			}
			_, plugins := overlay["plugins"]
			if todo := object(overlay["experimental"])["todo"] == true; plugins != tc.plugins || todo != tc.todo || (i >= 0) != (tc.plugins || tc.todo) {
				t.Fatalf("overlay = %v", overlay)
			}
		})
	}
}

// OpenCode lists the documents its config is made of, the one that counts
// most last, and names the model's parts providerID and model there (2.2.5,
// 2.4.3, 2.5.1, 2.6.3 and 2.6.7).
func TestTheRunningConfigSaysTheModelAndTheTodoTool(t *testing.T) {
	document := func(path string, info obj) obj { return obj{"type": "document", "path": path, "info": info} }
	folder := obj{"type": "directory", "path": "/profile/config/opencode"}
	for _, tc := range []struct {
		name  string
		docs  []obj
		model string
		todo  bool
	}{
		{"nothing said", []obj{folder, document("/profile/config/opencode.json", obj{"share": "disabled"})}, "", false},
		{"its own file", []obj{folder, document("/profile/config/opencode.json", obj{"model": obj{"providerID": "team", "model": "large"}, "experimental": obj{"todo": true}})}, "team/large", true},
		{"the overlay over the file", []obj{
			document("/profile/config/opencode.json", obj{"model": obj{"providerID": "team", "model": "large"}, "experimental": obj{"todo": false}}),
			document("", obj{"experimental": obj{"todo": true}}),
		}, "team/large", true},
		{"a later file over an earlier one", []obj{
			document("/a", obj{"model": obj{"providerID": "team", "model": "large"}, "experimental": obj{"todo": true}}),
			document("/b", obj{"model": "team/small", "experimental": obj{"todo": false}}),
		}, "team/small", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/model":
					writeJSON(w, obj{"data": []obj{
						{"id": "small", "providerID": "team", "enabled": true}, {"id": "large", "providerID": "team", "enabled": true}, {"id": "other", "providerID": "another", "enabled": true},
					}})
				case "/api/agent":
					writeJSON(w, obj{"data": []obj{{"id": "build", "mode": "primary"}}})
				case "/api/config":
					writeJSON(w, tc.docs)
				}
			}))
			defer server.Close()
			p := &Provider{Config: Config{Protocol: "v2", NativeConfig: "/nowhere/opencode.json"}, address: server.URL, client: server.Client()}
			got, err := p.discoverChoices(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got.defaultModel != tc.model || got.todo != tc.todo {
				t.Fatalf("model %q, to-do tool %v", got.defaultModel, got.todo)
			}
			if tc.model != "" && got.models[0] != tc.model {
				t.Fatalf("models = %v", got.models)
			}
		})
	}
}

func TestTheTodoToolIsExplainedWhereTheChoiceDoesNot(t *testing.T) {
	for _, tc := range []struct {
		protocol             string
		on, started, choosen bool
		want                 string
	}{
		{"v2", true, true, true, ""},
		{"v2", true, true, false, "다시 시작하면 꺼집니다."},
		{"v2", true, false, false, "OpenCode 설정 파일에서 켜 두었습니다."},
		{"v2", true, false, true, "OpenCode 설정 파일에서 켜 두었습니다."},
		{"v2", false, false, true, "다시 시작하면 켜집니다."},
		{"v2", false, true, true, "켰지만 OpenCode가 이 도구를 내놓지 않습니다. 설정 파일을 확인하세요."},
		{"v2", false, false, false, "꺼져 있어 세션의 진행 단계가 보이지 않습니다."},
		{protocolOMPACP, true, false, false, ""},
		{protocolPiRPC, false, false, false, "ez-code 도구를 쓰지 않게 등록되어 있어 할 일 목록을 만들 수 없습니다."},
	} {
		p := &Provider{Config: Config{Protocol: tc.protocol, TodoTool: tc.started}, catalog: &atomic.Pointer[nativeCatalog]{}}
		if got := p.todoToolReason(tc.choosen); got != "" {
			t.Errorf("before the catalog is read: %q", got)
		}
		p.catalog.Store(&nativeCatalog{todo: tc.on})
		if got := p.todoToolReason(tc.choosen); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
		// Only what the user's own files decide is out of the switch's reach.
		if got := p.nativeCapabilities().TodoToolFixed; got != strings.HasPrefix(tc.want, "OpenCode 설정 파일") {
			t.Errorf("%+v: fixed %v", tc, got)
		}
	}
}

// A profile of ez-code's own starts with the tool, one the user shares keeps
// what its files say, and both can be changed.
func TestTheTodoToolIsAChoiceOfTheRegistration(t *testing.T) {
	f := newNativeConfigFixture(t, Config{Management: "external"})
	executable := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\necho 2.6.7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stored := func() map[string]bool {
		configs, err := readProvidersJSON()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, c := range configs {
			out[c.ID] = c.TodoTool
		}
		return out
	}
	for _, body := range []obj{
		{"id": "own", "management": "managed"},
		{"id": "own-off", "management": "managed", "todoTool": false},
		{"id": "shared", "management": "external"},
		{"id": "shared-on", "management": "external", "todoTool": true},
	} {
		body["executable"], body["startupPolicy"] = executable, "manual"
		if w := f.call("POST", "/api/providers", body); w.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", body, w.Code, w.Body)
		}
	}
	if got := stored(); !got["own"] || got["own-off"] || got["shared"] || !got["shared-on"] || got["p1"] {
		t.Fatalf("registered %v", got)
	}
	for _, on := range []bool{true, false} {
		if w := f.call("PATCH", "/api/providers/p1", obj{"todoTool": on}); w.Code != http.StatusOK || stored()["p1"] != on {
			t.Fatalf("PATCH %v: %d %s, stored %v", on, w.Code, w.Body, stored())
		}
		if w := f.call("PATCH", "/api/providers/p1", obj{"name": "Renamed"}); w.Code != http.StatusOK || stored()["p1"] != on {
			t.Fatalf("another edit changed the choice: %d %s", w.Code, w.Body)
		}
		f.s.mu.Lock()
		views := f.s.providerViews()
		f.s.mu.Unlock()
		i := slices.IndexFunc(views, func(v providerView) bool { return v.ID == "p1" })
		if views[i].TodoTool != on || views[i].Capabilities.TodoTool || views[i].Capabilities.Reasons["todoTool"] != "" {
			t.Fatalf("a stopped Provider shows %+v", views[i])
		}
	}
}
