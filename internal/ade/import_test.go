package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

func TestV1NativeImportIncludesTiedCursorBoundary(t *testing.T) {
	var requests int
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/experimental/session" || r.URL.Query().Get("search") != "fixture" {
			t.Errorf("unexpected Native request %s", r.URL)
		}
		var page []obj
		switch requests {
		case 1:
			w.Header().Set("x-next-cursor", "1000")
			for i := 0; i <= 49; i++ {
				clock := 1050 - i
				if i >= 48 {
					clock = 1000
				}
				page = append(page, obj{"id": fmt.Sprintf("ses-%d", i), "directory": "/preview", "time": obj{"updated": clock},
					"title": "fixture", "share": obj{"url": "private-value"}})
			}
		case 2:
			query := r.URL.Query()
			if query.Get("start") != "1000" || query.Get("cursor") != "1001" {
				t.Errorf("tie filter = %s", query.Encode())
			}
			for i := 48; i <= 51; i++ {
				page = append(page, obj{"id": fmt.Sprintf("ses-%d", i), "directory": "/preview", "time": obj{"updated": 1000}})
			}
		}
		if err := json.NewEncoder(w).Encode(page); err != nil {
			t.Error(err)
		}
	}))
	defer fake.Close()

	p := &Provider{Config: Config{Protocol: "v1"}, address: fake.URL, client: fake.Client()}
	candidates, next, err := p.importPage(context.Background(), "fixture", "")
	if err != nil || len(candidates) != 52 || next != "1000" {
		t.Fatalf("got %d candidates next=%s err=%v", len(candidates), next, err)
	}
	for i, candidate := range candidates {
		if candidate.Native != "ses-"+strconv.Itoa(i) || candidate.Directory != "/preview" {
			t.Errorf("unexpected row %+v at %d", candidate, i)
		}
	}
	rendered, _ := json.Marshal(candidates)
	if strings.Contains(string(rendered), "private-value") {
		t.Fatal("native sharing metadata leaked")
	}
}

func TestImportedWorkspaceSelectionsPersistAndUnlink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "selected")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	registry, projects, err := openProjects(root, root)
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
	result, err := s.applyImport(p, selection)
	if err != nil {
		t.Fatal(err)
	}
	project := result["projects"].([]Project)[0]
	ws := project.Workspaces[0]
	if !s.importAllows(ws.ID, "v2", "ses_selected") || s.importAllows(ws.ID, "v2", "ses_hidden") ||
		s.importAllows(ws.ID, "v1", "ses_selected") {
		t.Fatal("import applied beyond the exact provider and session")
	}
	result, err = s.applyImport(p, selection)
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
	registry, projects, err := openProjects(root, root)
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
	if _, err := s.applyImport(p, selected); err != errImportPath {
		t.Fatalf("replaced directory accepted: %v", err)
	}
	if len(s.sessions) != 0 {
		t.Fatal("failed batch indexed a session")
	}
	selected.dirs = []string{original}
	if _, err := s.applyImport(p, selected); err != nil {
		t.Fatal(err)
	}
	workspace := existing.Workspaces[0].ID
	if !s.importAllows(workspace, "v2", "ses_other") || !s.importAllows(workspace, "v1", "ses_other") {
		t.Fatal("import narrowed an existing unrestricted workspace's policy")
	}
}
