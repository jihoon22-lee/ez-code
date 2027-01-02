package ade

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestImportCursorBindsProviderQueryAndEpoch(t *testing.T) {
	root := t.TempDir()
	registry, _, err := openProjects(root, root)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	s := newState()
	s.registry = registry
	if err := s.initImports(); err != nil {
		t.Fatal(err)
	}
	want := importCursor{Provider: "v1", Query: "hello", Epoch: "001", Native: "900"}
	ciphertext := s.imports.sealCursor(want)
	if ciphertext == "" || strings.Contains(ciphertext, "hello") {
		t.Fatalf("cursor is missing or exposes search: %q", ciphertext)
	}
	if actual, ok := s.imports.readCursor(ciphertext, want); !ok || actual != want.Native {
		t.Fatalf("cursor = %q %t", actual, ok)
	}
	for _, altered := range []importCursor{
		{Provider: "v2", Query: "hello", Epoch: "001"},
		{Provider: "v1", Query: "changed", Epoch: "001"},
		{Provider: "v1", Query: "hello", Epoch: "002"},
	} {
		if _, ok := s.imports.readCursor(ciphertext, altered); ok {
			t.Errorf("cursor accepted different source %+v", altered)
		}
	}
	if _, ok := s.imports.readCursor("A"+ciphertext[2:], want); ok {
		t.Error("cursor accepts tampering")
	}
}

func TestImportedWorkspaceSelectionsPersistAndUnlink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "selected")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	registry, projects, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	s := newState()
	s.registry = registry
	for _, project := range projects {
		s.projects[project.ID] = project
	}
	if err := s.initImports(); err != nil {
		t.Fatal(err)
	}

	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}}
	selection := importSelections{dirs: []string{path},
		paths:    map[string]importLocalPath{path: {info: importPathInfo(path)}},
		sessions: map[string][]obj{path: {{"id": "ses_selected", "title": "selected"}}},
	}
	result, err := s.applyImport(p, selection, trusts{})
	if err != nil {
		t.Fatal(err)
	}
	project := result["projects"].([]Project)[0]
	ws := project.Workspaces[0]
	if !s.importAllows(ws.ID, "v2", "ses_selected") || s.importAllows(ws.ID, "v2", "ses_hidden") ||
		s.importAllows(ws.ID, "v1", "ses_selected") {
		t.Fatal("import applied beyond the exact provider and session")
	}
	result, err = s.applyImport(p, selection, trusts{})
	if err != nil || !slices.Equal(result["sessions"].([]string), []string{"v2~ses_selected"}) {
		t.Fatalf("repeat import failed: %+v %v", result, err)
	}
	if err = s.allowCreatedSession(ws.ID, "v2", "ses_created"); err != nil {
		t.Fatal(err)
	}

	restored := newState()
	restored.registry = registry
	if err = restored.initImports(); err != nil {
		t.Fatal(err)
	}
	if !restored.importAllows(ws.ID, "v2", "ses_selected") || !restored.importAllows(ws.ID, "v2", "ses_created") ||
		restored.importAllows(ws.ID, "v2", "ses_hidden") {
		t.Fatal("allowlist failed to survive restore")
	}
	if err = registry.unlink(project.ID, ws); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = registry.db.QueryRow("SELECT count(*) FROM import_sessions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unlink left %d selected sessions: %v", count, err)
	}
}

func TestImportRejectsReplacedDirectoryAndPreservesExistingWorkspacePolicy(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "pre-existing")
	replaced := filepath.Join(root, "replaced")
	for _, dir := range []string{original, replaced} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	registry, projects, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()

	existing, err := registry.register("pre-existing", original, "")
	if err != nil {
		t.Fatal(err)
	}
	s := newState()
	s.registry = registry
	s.projects[existing.ID] = existing
	for _, project := range projects {
		s.projects[project.ID] = project
	}
	if err := s.initImports(); err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}}
	selected := importSelections{
		dirs:  []string{original, replaced},
		paths: map[string]importLocalPath{original: {info: importPathInfo(original)}, replaced: {info: importPathInfo(replaced)}},
		sessions: map[string][]obj{
			original: {{"id": "ses_selected", "title": "selected"}},
		},
	}
	if err := os.Rename(replaced, replaced+" moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(replaced, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.applyImport(p, selected, trusts{}); err != errImportPath {
		t.Fatalf("replaced directory accepted: %v", err)
	}
	if len(s.sessions) != 0 {
		t.Fatal("failed batch indexed a session")
	}
	selected.dirs = []string{original}
	if _, err := s.applyImport(p, selected, trusts{}); err != nil {
		t.Fatal(err)
	}
	workspace := existing.Workspaces[0].ID
	if !s.importAllows(workspace, "v2", "ses_other") || !s.importAllows(workspace, "v1", "ses_other") {
		t.Fatal("import narrowed an existing unrestricted workspace's policy")
	}
}

// Only OpenCode tells of its sessions across folders, so the web offers it
// alone for an import (AddProjectModal.tsx). The others are asked about one
// folder at a time: their conversations are listed once it is registered.
func TestOtherAgentsTellNothingAcrossFolders(t *testing.T) {
	plain := newAntigravity(t)
	plain.launch()
	claude := newScriptedClaude(t)
	claude.start()
	for _, p := range []*Provider{plain.p, claude.state.providers["claude"]} {
		if items, _, err := p.importPage(t.Context(), "", ""); err == nil {
			t.Errorf("%s tells of %d sessions without a folder: the web can offer it for an import", p.Protocol, len(items))
		}
	}
	codex := newCodexPeer(t, func(string, obj) (any, *codexError) { return obj{}, nil })
	codex.call("GET", "session?limit=50", nil, http.StatusBadRequest)
}
