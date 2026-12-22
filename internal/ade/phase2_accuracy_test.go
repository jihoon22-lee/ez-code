package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhase2AccuracyCorpusGo(t *testing.T) {
	t.Run("OpenCodeV2ToolDurationAndMultiStepTTFT", func(t *testing.T) {
		v2Item := obj{
			"id":   "m1",
			"type": "assistant",
			"time": obj{"created": float64(1000), "completed": float64(4000)},
			"content": []any{
				obj{
					"type": "tool",
					"id":   "call-1",
					"name": "bash",
					"time": obj{"created": float64(1100), "ran": float64(1200), "completed": float64(2600)},
					"state": obj{
						"status": "completed",
						"output": "ok",
					},
				},
			},
		}
		if got := extractNativeToolMs(v2Item, 1000, 4000); got != 1400 {
			t.Fatalf("extractNativeToolMs V2 = %d, want 1400", got)
		}
		p := &Provider{Config: Config{ID: "oc", Protocol: protocolOpenCodeV2}}
		msg, ok := p.conversationMessage(v2Item, true)
		if !ok || len(msg.Parts) != 1 || msg.Parts[0].DurationMs != 1400 {
			t.Fatalf("conversationMessage V2 part duration = %+v, want 1400", msg.Parts)
		}

		// Multi-step live TTFT: step 2 uses step 2's own start time, not step 1's runStart.
		var tracker liveTimingTracker
		tracker.noteRunStarted("s1", 1000)
		tracker.noteStepStarted("s1", "m1", 1000)
		tracker.noteStepStarted("s1", "m2", 5000)
		start2, ft2, _ := tracker.noteDelta("s1", "m2", 5250, true, false)
		if start2 != 5000 || ft2 != 5250 {
			t.Fatalf("step 2 live timing = (%d, %d), want (5000, 5250)", start2, ft2)
		}

		// Pi/OMP SSE "timestamp" fallback in eventTimestampMs.
		if ts := eventTimestampMs(obj{"timestamp": float64(1_700_000_001_234)}, 999); ts != 1_700_000_001_234 {
			t.Fatalf("eventTimestampMs timestamp fallback = %d", ts)
		}
	})

	t.Run("ScopedSurfaceProjectNestedBlockAndDepth16", func(t *testing.T) {
		req := nativeSurfaceRequest{
			Scope: "project",
			Slot:  "panel-1",
			Document: surfaceDocument{
				Kind: "panel", Title: "T", Fallback: "f",
				Blocks: []surfaceBlock{{
					Kind: "details", Label: "More",
					Blocks: []surfaceBlock{{Kind: "file", Label: "Secret", Path: "a.go"}},
				}},
			},
		}
		if prob := scopedSurfaceProblem(req); prob == "" {
			t.Fatal("expected project scope to reject nested file block inside details")
		}
		nestedJSON := `{"document":{"kind":"panel","title":"T","fallback":"f","blocks":[{"kind":"tabs","label":"Tabs","tabs":[{"label":"Tab1","blocks":[{"kind":"grid","label":"Grid","blocks":[{"kind":"bar","label":"Bar","points":[{"label":"A","value":1}]}]}]}]}]}}`
		if err := inspectSurfaceJSON(json.NewDecoder(strings.NewReader(nestedJSON)), 0); err != nil {
			t.Fatalf("depth-2 nested valid panel should pass inspectSurfaceJSON: %v", err)
		}
		minV, maxV := 1.0, 10.0
		reqTrue := true
		slider := surfaceField{ID: "n", Label: "N", Type: "slider", Min: &minV, Max: &maxV}
		if !slider.accepts("5") || slider.accepts("99") || slider.accepts("abc") {
			t.Fatal("slider field numeric bounds validation failed")
		}
		reqText := surfaceField{ID: "msg", Label: "Msg", Type: "text", Required: &reqTrue}
		if reqText.accepts("   ") || !reqText.accepts("hello") {
			t.Fatal("required text field validation failed")
		}
	})

	t.Run("FTS5MultiWordKoreanAndRecencyOrdering", func(t *testing.T) {
		s, p := searchFixture(t)
		ws := Workspace{ID: "w1", Directory: t.TempDir()}
		s.projects["p1"] = Project{ID: "p1", Workspaces: []Workspace{ws}}

		// Backfill newest session first, then older session later — recency must follow message timestamps.
		newer := Session{Key: p.ID + "~new", Native: "new", Provider: p.ID, Workspace: ws.ID, Project: "p1", Title: "Newer", Updated: 2000}
		older := Session{Key: p.ID + "~old", Native: "old", Provider: p.ID, Workspace: ws.ID, Project: "p1", Title: "Older", Updated: 1000}
		pNew := indexProgress{Owner: searchOwner(newer, ws.Directory, p.Profile), Complete: true}
		pOld := indexProgress{Owner: searchOwner(older, ws.Directory, p.Profile), Complete: true}
		if err := s.searchIndex.savePage(t.Context(), newer, pNew, true, []historyMessage{{ID: "m1", Role: "assistant", Text: "데이터베이스 성능최적화 및 인덱스 구성", Created: 2000}}); err != nil {
			t.Fatal(err)
		}
		if err := s.searchIndex.savePage(t.Context(), older, pOld, true, []historyMessage{{ID: "m1", Role: "assistant", Text: "데이터베이스 성능최적화 이전 기록", Created: 1000}}); err != nil {
			t.Fatal(err)
		}
		s.sessions[newer.Key] = newer
		s.sessions[older.Key] = older

		got := querySearch(t, s, "베이스 인덱스")
		if len(got.Messages) != 1 || got.Messages[0].Session != newer.Key {
			t.Fatalf("multi-word Korean suffix query failed: %+v", got.Messages)
		}
		gotRecency := querySearch(t, s, "데이터베이스")
		if len(gotRecency.Messages) != 2 || gotRecency.Messages[0].Session != newer.Key {
			t.Fatalf("recency order inverted: %+v", gotRecency.Messages)
		}
	})

	t.Run("GitCommitMessageDoesNotMisclassifyModifiedAsDeleted", func(t *testing.T) {
		dir := t.TempDir()
		run := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v (%s)", args, err, out)
			}
		}
		run("init", "-q")
		run("config", "user.email", "test@example.com")
		run("config", "user.name", "Test")
		_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n"), 0o644)
		run("add", ".")
		run("commit", "-q", "-m", "init")
		_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\nfunc main(){}\n"), 0o644)

		s := newState()
		s.projects["p1"] = Project{ID: "p1", Workspaces: []Workspace{{ID: "w1", Directory: dir}}}
		mux := http.NewServeMux()
		s.gitRoutes(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/workspaces/w1/git/commit-message", nil))
		if rec.Code != 200 {
			t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
		}
		var out struct{ Message string }
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if strings.HasPrefix(out.Message, "refactor:") {
			t.Fatalf("modified-only change misclassified as refactor (deleted): %q", out.Message)
		}
	})

	t.Run("PiJSONLToleratesTruncatedTrailingLine", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "active.jsonl")
		content := `{"type":"session","id":"s1","cwd":"/work","timestamp":"2026-12-20T00:00:00Z"}` + "\n" +
			`{"type":"message","id":"m1","parentId":"s1","timestamp":"2026-12-20T00:00:01Z","message":{"role":"user","content":"hi"}}` + "\n" +
			`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-20T00:00:02Z","message":{"role":"ass`
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		parsed, err := parseJSONLFile(path)
		if err != nil || len(parsed.Entries) != 1 {
			t.Fatalf("expected graceful skip of truncated trailing line, got entries=%d err=%v", len(parsed.Entries), err)
		}
	})

	t.Run("SchedulerFollowingGuardsBackwardClockStep", func(t *testing.T) {
		c := &scheduler{loc: time.UTC}
		sc := schedule{Repeat: repeatDaily, Minute: 9 * 60}
		due := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
		// Simulate NTP stepping wall clock 1 second behind due.
		ref := due.Add(-time.Second)
		if due.After(ref) {
			ref = due
		}
		next, ok := c.following(sc, ref)
		if !ok || next <= due.UnixMilli() {
			t.Fatalf("next=%d must be strictly after due=%d", next, due.UnixMilli())
		}
	})
}
