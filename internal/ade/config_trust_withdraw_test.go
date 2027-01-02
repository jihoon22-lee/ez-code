package ade

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWithdrawTrustDropsOnlyTheAffectedIdleLocations(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	add := func(name string) Project {
		return f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, name)), "trust": true}))
	}
	parent := add("work")
	child := add("work/feature")
	sibling := add("work-copy")
	if w := f.do("PATCH", "/api/projects/"+parent.ID, `{"configTrustClaude":true}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	own := filepath.Join(root, "native")
	f.native.own = own
	f.native.loaded = []string{own, child.Directory, parent.Directory, sibling.Directory}
	ws := parent.Workspaces[0]
	if _, err := f.s.registry.db.Exec("INSERT INTO project_boundary_grants(id,project,provider,storage,target,workspace,directory,files,shell,created) VALUES(?,?,?,?,?,?,?,?,?,?)", "g1", sibling.ID, "reads", "", parent.ID, ws.ID, ws.Directory, 1, 0, 12); err != nil {
		t.Fatal(err)
	}
	route := "/api/projects/" + parent.ID + "/config-trust/repository"
	key := "reads~s1"
	set := func(status string) {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		f.s.sessions[key] = Session{Key: key, Native: "s1", Provider: "reads", Project: child.ID, Workspace: child.Workspaces[0].ID, Status: status, Title: "child work", Attention: Attention{Known: true}}
	}
	set("running")
	if w := f.do("DELETE", route, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "child work") {
		t.Fatal(w.Code, w.Body)
	}
	if !f.s.trust.allows("reads", child.Directory) || len(f.native.loaded) != 4 {
		t.Fatal("changed a running session")
	}
	set("idle")
	f.native.keeps = true
	if w := f.do("DELETE", route, ""); w.Code != 409 || !f.s.trust.allows("reads", child.Directory) {
		t.Fatal(w.Code, w.Body)
	}
	f.native.keeps = false
	if w := f.do("DELETE", route, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if !slices.Equal(f.native.loaded, []string{own, sibling.Directory}) || f.s.trust.allows("reads", child.Directory) || !f.s.trust.allows("reads", sibling.Directory) {
		t.Fatal("wrong locations", f.native.loaded)
	}
	got, err := getProject(f.s.registry.db, parent.ID)
	if err != nil || got.ConfigTrusted || !got.ConfigTrustClaude || got.Workspaces[0].ID != ws.ID {
		t.Fatal(got, err)
	}
	if f.s.sessions[key].Title != "child work" {
		t.Fatal("lost session")
	}
	for query, want := range map[string]int{"project=" + sibling.ID: 1, "project=" + parent.ID: 1, "provider=reads": 1, "project=" + parent.ID + "&workspace=" + ws.ID: 1, "project=" + child.ID: 0, "provider=plain": 0} {
		w := f.do("GET", "/api/boundary/removal-impact?"+query, "")
		var data struct{ Grants int }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Grants != want {
			t.Fatalf("impact %s %d %s", query, w.Code, w.Body)
		}
	}
	if w := f.do("DELETE", "/api/projects/"+parent.ID+"/config-trust/claude", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	got, err = getProject(f.s.registry.db, parent.ID)
	if err != nil || got.ConfigTrustClaude || got.ConfigTrusted {
		t.Fatal("separate Claude trust", got, err)
	}
}

func TestWithdrawTrustRefusesBusyOrUnverifiedProviders(t *testing.T) {
	f := newTrustFixture(t)
	project := f.register(t, jsonText(obj{"directory": t.TempDir(), "trust": true}))
	route := "/api/projects/" + project.ID + "/config-trust/repository"
	control := f.s.controls["reads"]
	check := func(want int) {
		t.Helper()
		w := f.do("DELETE", route, "")
		if w.Code != want || f.s.trust.allows("reads", project.Directory) != (want != http.StatusOK) {
			t.Fatal(w.Code, w.Body)
		}
	}
	f.s.health["reads"] = Health{}
	check(409)
	f.s.health["reads"] = Health{API: true, Stream: true, Process: true}
	f.reads.Management = "external"
	check(409)
	control.lifecycle = "stopped"
	// The hooks of a commit are part of the repository too.
	hooks := &hookRun{kind: "commit", project: project.ID, workspace: project.Workspaces[0].ID, done: make(chan struct{})}
	f.s.hooks.runs = append(f.s.hooks.runs, hooks)
	if w := f.do("DELETE", route, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "명령 실행 상태를 확인하세요") {
		t.Fatal(w.Code, w.Body)
	}
	check(409)
	close(hooks.done)
	check(200)
	check(200)
}

func TestIndependentWorktreeAttemptDoesNotRegisterAnotherProject(t *testing.T) {
	f := newTrustFixture(t)
	initial := f.register(t, jsonText(obj{"directory": t.TempDir(), "trust": true}))
	other := t.TempDir()
	w := f.do("POST", "/api/projects/"+initial.ID+"/workspaces", jsonText(obj{"directory": other}))
	if w.Code != 400 || w.Header().Get("Ez-Error") != "workspace-separate-project" || len(f.s.projects) != 1 {
		t.Fatal(w.Code, w.Body, w.Header())
	}
	pr := f.register(t, jsonText(obj{"directory": other}))
	if pr.ID == initial.ID || pr.ConfigTrusted {
		t.Fatal("not an independent registration")
	}
}

func TestWithdrawTrustChecksTheRunningConfigurationAndUncertainRequests(t *testing.T) {
	f := newTrustFixture(t)
	pr := f.register(t, jsonText(obj{"directory": t.TempDir(), "trust": true}))
	route := "/api/projects/" + pr.ID + "/config-trust/repository"
	ctrl := f.s.controls["reads"]
	off := false
	// The configured choice has changed but the process in service still reads the repository.
	ctrl.config.EnableProjectConfig = &off
	f.native.own = t.TempDir()
	f.native.loaded = []string{pr.Directory}
	f.native.answers = map[string]string{"/api/debug/location": `{}`}
	if w := f.do("DELETE", route, ""); w.Code != 409 || !f.s.trust.allows("reads", pr.Directory) {
		t.Fatal(w.Code, w.Body)
	}
	f.native.answers = map[string]string{"/api/session/active": `{"data":{"ses_elsewhere":{"type":"running"}}}`}
	if w := f.do("DELETE", route, ""); w.Code != 409 || !f.s.trust.allows("reads", pr.Directory) {
		t.Fatal(w.Code, w.Body)
	}
	f.native.answers = nil
	f.native.own = pr.Directory
	if w := f.do("DELETE", route, ""); w.Code != 409 || !f.s.trust.allows("reads", pr.Directory) {
		t.Fatal(w.Code, w.Body)
	}
	f.native.own = t.TempDir()
	if w := f.do("DELETE", route, ""); w.Code != 200 || len(f.native.loaded) != 0 {
		t.Fatal(w.Code, w.Body)
	}
}
