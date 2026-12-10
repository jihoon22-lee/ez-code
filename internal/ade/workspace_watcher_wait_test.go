package ade

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func watchedFixture(t *testing.T) (*State, *workspaceWatcher, Workspace) {
	t.Helper()
	dir := t.TempDir()
	s := newState()
	ws := Workspace{ID: "ws-wait", Directory: dir}
	ww, err := newWorkspaceWatcher(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ww.close)
	ww.sync([]Project{{ID: "p-wait", Workspaces: []Workspace{ws}}})
	return s, ww, ws
}

func workspaceChanges(s *State) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Event
	for _, e := range s.history {
		if e.Kind == "workspace-changed" {
			out = append(out, e)
		}
	}
	return out
}

func waitForChanges(t *testing.T, s *State, n int, within time.Duration) []Event {
	t.Helper()
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if got := workspaceChanges(s); len(got) >= n {
			return got
		}
	}
	t.Fatalf("saw %d workspace-changed events, want %d", len(workspaceChanges(s)), n)
	return nil
}

// Edits that never pause for the debounce still reach the UI: the trailing
// debounce alone would postpone the event until the stream stops.
func TestContinuousChangesFlushWithinTheMaximumWait(t *testing.T) {
	s, ww, ws := watchedFixture(t)
	name := filepath.Join(ws.Directory, "busy.log")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		ww.handleEvent(fsnotify.Event{Name: name, Op: fsnotify.Write})
	}
	during := len(workspaceChanges(s))
	if during < 2 {
		t.Fatalf("%d workspace-changed events during 5 s of continuous changes, want at least 2", during)
	}
	waitForChanges(t, s, during+1, 2*time.Second)
}

func TestSingleChangeFlushesOnceAfterTheDebounce(t *testing.T) {
	s, ww, ws := watchedFixture(t)
	started := time.Now()
	ww.handleEvent(fsnotify.Event{Name: filepath.Join(ws.Directory, "one.txt"), Op: fsnotify.Create})
	got := waitForChanges(t, s, 1, 2*time.Second)
	if elapsed := time.Since(started); elapsed < workspaceWatchDebounce {
		t.Fatalf("flushed after %v, before the %v debounce", elapsed, workspaceWatchDebounce)
	}
	if !jsonHas(got[0].Data, `"paths":["one.txt"]`) {
		t.Fatalf("payload %s", got[0].Data)
	}
	time.Sleep(2 * workspaceWatchDebounce)
	if n := len(workspaceChanges(s)); n != 1 {
		t.Fatalf("one change flushed %d times", n)
	}
}

// Lost events (an inotify queue overflow) refresh every watched workspace
// in full, since nobody knows which files changed.
func TestWatcherErrorRefreshesEveryWorkspace(t *testing.T) {
	s, ww, _ := watchedFixture(t)
	other := Workspace{ID: "ws-other", Directory: t.TempDir()}
	if err := os.WriteFile(filepath.Join(other.Directory, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ww.sync([]Project{{ID: "p-wait", Workspaces: []Workspace{{ID: "ws-wait", Directory: ww.registered["ws-wait"].dir}, other}}})
	ww.watcher.Errors <- fsnotify.ErrEventOverflow
	got := waitForChanges(t, s, 2, 3*time.Second)
	seen := map[string]bool{}
	for _, e := range got {
		if !jsonHas(e.Data, `"kinds":["files","git"]`) || jsonHas(e.Data, `"paths"`) {
			t.Fatalf("an overflow refresh must cover files and Git without a path list: %s", e.Data)
		}
		for _, id := range []string{"ws-wait", "ws-other"} {
			if jsonHas(e.Data, `"workspace":"`+id+`"`) {
				seen[id] = true
			}
		}
	}
	if !seen["ws-wait"] || !seen["ws-other"] {
		t.Fatalf("refreshed %v", seen)
	}
}

func jsonHas(data []byte, fragment string) bool {
	return strings.Contains(string(data), fragment)
}
