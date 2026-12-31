package ade

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestPermissionScopeUsesAdapterDuration(t *testing.T) {
	normalize := func(protocol string, data obj) AttentionRequest {
		t.Helper()
		data["resources"] = []any{"notes"}
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		var decoded obj
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		var card AttentionRequest
		(&Provider{Protocol: protocol}).normalizeAttentionPermission(&card, decoded)
		return card
	}
	payload := obj{"action": "command"}
	accept := codexDecision(nil, payload, "git status")
	if item := normalize(protocolCodex, payload); item.SaveScope != "session" || item.OnceScope != "" ||
		accept(pendingAttentionAnswer{Action: "always"})["decision"] != "acceptForSession" {
		t.Fatalf("codex decision %+v", item)
	}
	payload = obj{}
	grant := codexPermissionApproval(&codexCard{}, obj{"permissions": obj{"network": obj{"enabled": true}}}, payload, t.TempDir())
	if item := normalize(protocolCodex, payload); item.SaveScope != "session" || item.OnceScope != "turn" ||
		grant(pendingAttentionAnswer{Action: "once"})["scope"] != "turn" || grant(pendingAttentionAnswer{Action: "always"})["scope"] != "session" {
		t.Fatalf("codex profile %+v", item)
	}
	g := claudeLasting(obj{"permission_suggestions": []any{obj{
		"type": "addRules", "behavior": "allow", "destination": "projectSettings", "rules": []any{obj{"toolName": "Bash", "ruleContent": "git status"}},
	}}}, t.TempDir(), t.TempDir())
	payload = obj{"action": "Bash", "save": g.words}
	if item := normalize(protocolClaude, payload); item.SaveScope != "session" || len(g.updates) != 1 || object(g.updates[0])["destination"] != "session" {
		t.Fatalf("claude %+v", item)
	}
	if item := normalize(protocolACP, payload); item.SaveScope != "provider" {
		t.Fatalf("acp %+v", item)
	}
	if item := normalize(protocolOpenCodeV2, payload); item.SaveScope != "" || !slices.Contains(item.Decisions, "always") {
		t.Fatalf("opencode %+v", item)
	}
}

func TestPermissionScopeExplainsSeparateFileGrant(t *testing.T) {
	f := newHookFixture(t)
	shell := f.askHook("sh", "shell", "cat "+f.b1+"/note")
	if w := f.answerProject(shell, false, true); w.Code != 204 {
		t.Fatalf("shell %d %s", w.Code, w.Body)
	}
	files := f.askHook("dir", "external_directory", f.b1+"/*")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/attention", nil))
	var list struct{ Items []inboxEntry }
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].BoundaryExisting != "shell" ||
		list.Items[0].BoundaryTarget == nil || list.Items[0].BoundaryTarget.Action != "files" {
		t.Fatalf("missing previous scope %s", w.Body)
	}
	if w := f.answer(files, "reject"); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if grants := f.projectGrants(); len(grants) != 1 || grants[0].Files || !grants[0].Shell {
		t.Fatalf("refusal changed access %+v", grants)
	}
	req := f.askHook("ambiguous", "shell", `cat "$target/file"`)
	if !strings.Contains(req.BoundaryReason, "$target") || req.BoundaryTarget != nil || !req.BoundaryUnknown || !slices.Equal(req.Decisions, []string{"unknown", "once", "reject"}) {
		t.Fatalf("uncertain %+v", req)
	}
}

func TestPermissionScopeShowsOnlyCheckedWorkspaces(t *testing.T) {
	f := newHookFixture(t)
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/projects/a/boundary/grants", nil))
	var data struct {
		Checks []struct{ Locations map[string]string }
	}
	if json.Unmarshal(w.Body.Bytes(), &data) != nil || len(data.Checks) != 1 || data.Checks[0].Locations[f.row.Workspace] != "active" {
		t.Fatalf("%s", w.Body)
	}
	for id, state := range data.Checks[0].Locations {
		if id != f.row.Workspace && state != "pending" {
			t.Fatalf("unexpectedly loaded workspace %q", id)
		}
	}
}
