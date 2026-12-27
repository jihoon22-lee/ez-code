package ade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func TestDetachedPTYExitCodesOutputDrainAndLargePaste(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "ez-pty-exit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	wsDir := filepath.Join(root, "ws")
	if err := os.MkdirAll(wsDir, 0755); err != nil {
		t.Fatal(err)
	}
	ws := Workspace{ID: "ws-1", Directory: wsDir}
	reg := newTerminalRegistry("epoch-1", startWorkspacePTY)
	reg.enableDetached(root)
	t.Cleanup(func() { reg.closeAll() })

	// 1. Clean exit 0 reports exact exitCode 0.
	v0, err := reg.start("proj-1", ws, "", "", 80, 24)
	if err != nil {
		t.Fatalf("start exit-0 terminal: %v", err)
	}
	t0 := reg.lookup(ws.ID, v0.ID)
	if err := t0.input([]byte("exit 0\n")); err != nil {
		t.Fatalf("input exit 0: %v", err)
	}
	select {
	case <-t0.done:
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for exit 0")
	}
	snap0 := t0.snapshot()
	if snap0.Status != "exited" || snap0.ExitCode == nil || *snap0.ExitCode != 0 {
		t.Fatalf("exit 0 snapshot = %+v", snap0)
	}

	// 2. Non-zero exit preserves final output line AND exact exit code 21.
	v21, err := reg.start("proj-1", ws, "", "", 80, 24)
	if err != nil {
		t.Fatalf("start exit-21 terminal: %v", err)
	}
	t21 := reg.lookup(ws.ID, v21.ID)
	if err := t21.input([]byte("echo completed-21; exit 21\n")); err != nil {
		t.Fatalf("input exit 21: %v", err)
	}
	select {
	case <-t21.done:
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for exit 21")
	}
	snap21 := t21.snapshot()
	t21.mu.Lock()
	_, _, out21, _ := t21.history.read(0, 256<<10)
	t21.mu.Unlock()
	if snap21.Status != "exited" || snap21.ExitCode == nil || *snap21.ExitCode != 21 || !strings.Contains(string(out21), "completed-21") {
		t.Fatalf("exit 21 mismatch: snap=%+v out=%q", snap21, string(out21))
	}

	// 3. 1 MiB paste arrives byte-for-byte in exact order without drops.
	vp, err := reg.start("proj-1", ws, "", "", 80, 24)
	if err != nil {
		t.Fatalf("start paste terminal: %v", err)
	}
	tp := reg.lookup(ws.ID, vp.ID)
	unit := "paste 붙여넣기 한글 확인 0123456789 "
	reps := ((1 << 20) + len(unit) - 1) / len(unit)
	payload := []byte(strings.Repeat(unit, reps))
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])
	cmd := fmt.Sprintf("stty raw -echo; printf 'pas%%s\\n' te-ready; head -c %d > paste.bin; sha256sum paste.bin > paste.sum; stty sane\n", len(payload))
	if err := tp.input([]byte(cmd)); err != nil {
		t.Fatalf("input paste setup: %v", err)
	}
	readyDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(readyDeadline) {
		tp.mu.Lock()
		_, _, snap, _ := tp.history.read(0, 256<<10)
		tp.mu.Unlock()
		if strings.Contains(string(snap), "paste-ready") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	for off := 0; off < len(payload); off += terminalInputLimit {
		end := min(off+terminalInputLimit, len(payload))
		if err := tp.input(payload[off:end]); err != nil {
			t.Fatalf("paste chunk at %d: %v", off, err)
		}
	}
	sumPath := filepath.Join(wsDir, "paste.sum")
	sumDeadline := time.Now().Add(20 * time.Second)
	var gotHex string
	for time.Now().Before(sumDeadline) {
		if raw, err := os.ReadFile(sumPath); err == nil {
			fields := strings.Fields(string(raw))
			if len(fields) > 0 {
				gotHex = fields[0]
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if gotHex != wantHex {
		t.Fatalf("1 MiB paste sha256 mismatch: got %q want %q", gotHex, wantHex)
	}
	if err := tp.input([]byte("exit 0\n")); err != nil {
		t.Fatalf("paste exit 0: %v", err)
	}
	select {
	case <-tp.done:
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for paste terminal exit 0")
	}
	if s := tp.snapshot(); s.Status != "exited" || s.ExitCode == nil || *s.ExitCode != 0 {
		t.Fatalf("paste terminal exit = %+v", s)
	}
}

func TestStoreAutoBackupCreatesVerifiedCopy(t *testing.T) {
	s, root := storeFixture(t)
	t.Setenv("EZ_CODE_AUTO_BACKUP_HOURS", "24")

	// Initial upkeep on a brand-new root does not create a surprise t=0 backup.
	s.upkeepStore(context.Background())
	if got := len(storeBackups(root)); got != 0 {
		t.Fatalf("expected 0 backups after fresh boot upkeep, got %d", got)
	}

	// Scheduled auto-backup pass creates 1 verified backup.
	now := time.Now()
	s.maybeAutoBackup(context.Background(), now)
	backups := storeBackups(root)
	if len(backups) != 1 {
		t.Fatalf("expected 1 automatic backup after scheduled pass, got %d", len(backups))
	}
	if err := verifyStoreCopy(context.Background(), filepath.Join(root, storeBackupDir, backups[0].Name)); err != nil {
		t.Fatalf("automatic backup failed verification: %v", err)
	}
	status := s.storeStatus()
	if status["backupKeep"] != 7 || status["autoBackupHours"] != 24 || status["lastAutoBackupAt"] == nil {
		t.Fatalf("unexpected storeStatus: %+v", status)
	}

	// Second call within 24 hours does not duplicate backup.
	s.maybeAutoBackup(context.Background(), now.Add(time.Hour))
	if got := len(storeBackups(root)); got != 1 {
		t.Fatalf("expected still 1 backup within interval, got %d", got)
	}
}
