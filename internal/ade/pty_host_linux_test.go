package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDetachedPTYSurvivesDaemonRestartAndReAdopts(t *testing.T) {
	// Keep instance root short so the Unix socket path fits well inside sun_path (108B).
	root, err := os.MkdirTemp("/tmp", "ez-pty-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	wsDir := filepath.Join(root, "ws")
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		t.Fatal(err)
	}
	ws := Workspace{ID: "ws-1", Directory: wsDir}
	project := Project{ID: "proj-1", Name: "Demo", Workspaces: []Workspace{ws}}

	reg1 := newTerminalRegistry("epoch-1", startWorkspacePTY)
	reg1.enableDetached(root)
	view, err := reg1.start(project.ID, ws, "oc~s1", "", 80, 24)
	if err != nil {
		t.Fatalf("start detached pty: %v", err)
	}
	if !view.Detached || view.Status != "running" {
		t.Fatalf("expected detached running view, got %+v", view)
	}

	term1 := reg1.lookup(ws.ID, view.ID)
	if term1 == nil {
		t.Fatal("detached terminal not found in registry 1")
	}
	// Run a command whose output lands in the 4 MiB pty-host ring buffer.
	if err := term1.input([]byte("echo detached-before-$((10+5))\n")); err != nil {
		t.Fatalf("input before detach: %v", err)
	}
	waitForOutput := func(term *terminalSession, want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			term.mu.Lock()
			_, _, snap, _ := term.history.read(0, 256<<10)
			term.mu.Unlock()
			if strings.Contains(string(snap), want) {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		term.mu.Lock()
		_, _, snap, _ := term.history.read(0, 256<<10)
		term.mu.Unlock()
		t.Fatalf("did not see %q in terminal output: %q", want, string(snap))
	}
	waitForOutput(term1, "detached-before-15")

	// Simulate Daemon 1 shutting down for an upgrade: detached PTY stays alive!
	reg1.shutdownForExit()

	// Daemon 2 boots with a fresh epoch and adopts live detached PTYs.
	reg2 := newTerminalRegistry("epoch-2", startWorkspacePTY)
	reg2.enableDetached(root)
	adopted := reg2.adoptDetached(root, []Project{project})
	if adopted != 1 {
		t.Fatalf("adopted = %d, want 1", adopted)
	}
	term2 := reg2.lookup(ws.ID, view.ID)
	if term2 == nil {
		t.Fatal("adopted terminal missing from registry 2")
	}
	snap2 := term2.snapshot()
	if snap2.Epoch != "epoch-2" || !snap2.Detached || snap2.Status != "running" {
		t.Fatalf("unexpected adopted view: %+v", snap2)
	}

	// Ring buffer replay carries output written before Daemon 1 exited.
	waitForOutput(term2, "detached-before-15")

	// Adopted shell still accepts new input and resize!
	if err := term2.resize(100, 32); err != nil {
		t.Fatalf("resize after adopt: %v", err)
	}
	if err := term2.input([]byte("echo detached-after-$((20+7))\n")); err != nil {
		t.Fatalf("input after adopt: %v", err)
	}
	waitForOutput(term2, "detached-after-27")

	// Update readiness: strict by default (1 blocker), non-blocking with allowDetachedTerminals=1.
	s := newState()
	s.terminals = reg2
	checkReadiness := func(query string) (ready bool, blockers []string, detached int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.updateReadiness(w, httptest.NewRequest("GET", "/ipc/update-readiness"+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("readiness(%s) = %d", query, w.Code)
		}
		var out struct {
			Ready             bool     `json:"ready"`
			Blockers          []string `json:"blockers"`
			DetachedTerminals int      `json:"detachedTerminals"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Ready, out.Blockers, out.DetachedTerminals
	}

	readyStrict, blockersStrict, detStrict := checkReadiness("")
	if readyStrict || detStrict != 1 || !slices.Contains(blockersStrict, "열린 터미널 1개") {
		t.Fatalf("strict readiness: ready=%v blockers=%v detached=%d", readyStrict, blockersStrict, detStrict)
	}
	readyAllow, blockersAllow, detAllow := checkReadiness("?allowDetachedTerminals=1")
	if !readyAllow || len(blockersAllow) != 0 || detAllow != 1 {
		t.Fatalf("allow-detached readiness: ready=%v blockers=%v detached=%d", readyAllow, blockersAllow, detAllow)
	}

	// Explicit dismiss sends Kill and cleans up socket + metadata.
	if err := reg2.dismiss(term2); err != nil {
		t.Fatalf("dismiss detached terminal: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(reg2.list(ws.ID)) == 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(reg2.list(ws.ID)) != 0 {
		t.Fatalf("dismissed terminal stayed listed: %+v", reg2.list(ws.ID))
	}
	if entries, _ := os.ReadDir(filepath.Join(root, ptyHostDir)); len(entries) != 0 {
		// Give host a brief moment to remove its socket after delivering exit.
		time.Sleep(150 * time.Millisecond)
		if entries, _ = os.ReadDir(filepath.Join(root, ptyHostDir)); len(entries) != 0 {
			t.Fatalf("leftover pty-host files after dismiss: %d", len(entries))
		}
	}
}

func TestDetachedPTYFeatureTokenAdvertised(t *testing.T) {
	for _, token := range []string{"detached-pty-v1", "update-drain-v1"} {
		if !slices.Contains(daemonFeatures, token) {
			t.Fatalf("daemonFeatures missing %s", token)
		}
	}
}

func TestStoreAutoBackupCreatesVerifiedCopy(t *testing.T) {
	s, root := storeFixture(t)
	t.Setenv("EZ_CODE_AUTO_BACKUP_HOURS", "24")
	s.upkeepStore(context.Background())

	backups := storeBackups(root)
	if len(backups) != 1 {
		t.Fatalf("expected 1 automatic backup after first upkeep, got %d", len(backups))
	}
	if err := verifyStoreCopy(context.Background(), filepath.Join(root, storeBackupDir, backups[0].Name)); err != nil {
		t.Fatalf("automatic backup failed verification: %v", err)
	}
	status := s.storeStatus()
	if status["backupKeep"] != 7 || status["autoBackupHours"] != 24 || status["lastAutoBackupAt"] == nil {
		t.Fatalf("unexpected storeStatus: %+v", status)
	}

	// Second upkeep within 24 hours does not duplicate backup.
	s.upkeepStore(context.Background())
	if got := len(storeBackups(root)); got != 1 {
		t.Fatalf("expected still 1 backup within interval, got %d", got)
	}
}
