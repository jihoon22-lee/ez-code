package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fakeTerminalSpawn(processes chan *fakeTerminalProcess) terminalFactory {
	return func(_ Workspace, _ string, cols, rows uint16) (terminalProcess, error) {
		process := fakeTerminal(cols, rows)
		processes <- process
		return process, nil
	}
}

// endTerminalIn starts a terminal in a workspace, has it print and lets it
// exit on its own, so that it stays listed with its output for replay.
func endTerminalIn(t *testing.T, s *State, project string, workspace Workspace, processes chan *fakeTerminalProcess) string {
	t.Helper()
	view, err := s.terminals.start(project, workspace, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	process := <-processes
	if _, err := process.output.Write([]byte("printed in " + workspace.ID + "\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = process.Close()
	process.wait <- 3
	waitForTerminal(t, s.terminals.lookup(workspace.ID, view.ID))
	return view.ID
}

func listedTerminalIDs(s *State) []string {
	var ids []string
	for _, view := range s.terminals.list("") {
		ids = append(ids, view.ID)
	}
	slices.Sort(ids)
	return ids
}

func sortedIDs(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

// A terminal that ended on its own stays listed so its output can be read
// again, but only while its workspace is registered. Unregistering the
// Project or detaching the workspace takes its ended terminals and their
// output with it; nothing could reach them after that.
func TestEndedTerminalsLeaveWithTheirWorkspace(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	plain := lifecycleDirectory(t, filepath.Join(root, "beta"))
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	for _, item := range [][2]string{{"alpha", main}, {"alpha-linked", linked}, {"beta", plain}} {
		if _, err := reg.register(item[0], item[1], ""); err != nil {
			t.Fatal(item[0], err)
		}
	}
	s := newState()
	s.registry = reg
	projects, err := listProjects(reg.db, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range projects {
		s.projects[p.ID] = p
	}
	alpha, beta := s.projects["alpha"], s.projects["beta"]
	if len(alpha.Workspaces) != 2 || len(beta.Workspaces) != 1 {
		t.Fatalf("fixture projects %+v", projects)
	}
	var mainWorkspace, linkedWorkspace Workspace
	for _, ws := range alpha.Workspaces {
		if ws.Directory == linked {
			linkedWorkspace = ws
		} else {
			mainWorkspace = ws
		}
	}
	processes := make(chan *fakeTerminalProcess, terminalActiveLimit)
	s.terminals = newTerminalRegistry("daemon-epoch", fakeTerminalSpawn(processes))
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/projects/{project}", s.unregister)
	mux.HandleFunc("DELETE /api/projects/{project}/workspaces/{workspace}", s.unregister)
	remove := func(path string) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, path, nil))
		if w.Code != http.StatusNoContent {
			t.Fatalf("DELETE %s = %d %s", path, w.Code, w.Body)
		}
	}

	inMain := endTerminalIn(t, s, alpha.ID, mainWorkspace, processes)
	inLinked := endTerminalIn(t, s, alpha.ID, linkedWorkspace, processes)
	inBeta := endTerminalIn(t, s, beta.ID, beta.Workspaces[0], processes)
	if got := listedTerminalIDs(s); !slices.Equal(got, sortedIDs(inMain, inLinked, inBeta)) {
		t.Fatalf("ended terminals before any removal: %v", got)
	}

	remove("/api/projects/alpha/workspaces/" + linkedWorkspace.ID)
	if got := listedTerminalIDs(s); !slices.Equal(got, sortedIDs(inMain, inBeta)) {
		t.Errorf("after detaching the linked workspace the Daemon still keeps %v, want only %v", got, sortedIDs(inMain, inBeta))
	}
	remove("/api/projects/alpha")
	if got := listedTerminalIDs(s); !slices.Equal(got, []string{inBeta}) {
		t.Errorf("after unregistering alpha the Daemon still keeps %v, want only %v", got, []string{inBeta})
	}
	remove("/api/projects/beta")
	if got := listedTerminalIDs(s); len(got) != 0 {
		t.Errorf("after unregistering every Project the Daemon still keeps %v", got)
	}
}

// Archiving a managed worktree detaches its workspace, and its ended
// terminals go with it as they do when the user detaches a workspace.
func TestEndedTerminalsLeaveWithAnArchivedManagedWorktree(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	repo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	lifecycleGit(t, "-C", repo, "init", "-b", "main")
	lifecycleGit(t, "-C", repo, "config", "user.name", "test")
	lifecycleGit(t, "-C", repo, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(repo, "code.txt"), []byte("baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lifecycleGit(t, "-C", repo, "add", "code.txt")
	lifecycleGit(t, "-C", repo, "commit", "-qm", "base")
	reg, projects, err := openProjects(root, repo)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	s := newState()
	s.registry = reg
	project := projects[0]
	s.projects[project.ID] = project
	processes := make(chan *fakeTerminalProcess, terminalActiveLimit)
	s.terminals = newTerminalRegistry("daemon-epoch", fakeTerminalSpawn(processes))
	source := project.Workspaces[0]
	base := "/api/workspaces/" + source.ID + "/managed-worktrees"
	mux := http.NewServeMux()
	s.managedTrees.routes(mux)
	call := func(method, path string, body any, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var item managedWorkspace
	call("POST", base, obj{"requestId": strings.Repeat("c", 32), "branch": "feature/terminal"}, &item)
	child, found := s.projects[project.ID].workspace(item.Workspace)
	if !found {
		t.Fatalf("managed worktree %+v is not registered", item)
	}
	inSource := endTerminalIn(t, s, project.ID, source, processes)
	inChild := endTerminalIn(t, s, project.ID, child, processes)
	var review managedReview
	call("GET", base+"/"+item.ID+"/review", nil, &review)
	call("POST", base+"/"+item.ID+"/reclaim", obj{"revision": review.Revision}, &item)
	if item.Status != "archived" {
		t.Fatalf("reclaim left %+v", item)
	}
	if got := listedTerminalIDs(s); !slices.Equal(got, []string{inSource}) {
		t.Fatalf("after archiving the managed worktree the Daemon still keeps %v, want only %v (the child's was %s)", got, []string{inSource}, inChild)
	}
}
