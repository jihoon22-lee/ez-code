package ade

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestMergedIntervalMsDeduplicatesOverlapsAndClamps(t *testing.T) {
	got := mergedIntervalMs([]timeInterval{
		{Start: 1000, End: 1600},
		{Start: 1400, End: 2000}, // overlaps first -> merged [1000, 2000] = 1000ms
		{Start: 2500, End: 3100}, // clipped at clampEnd 2800 -> [2500, 2800] = 300ms
		{Start: 500, End: 900},   // before clampStart 1000 -> ignored
	}, 1000, 2800)
	if got != 1300 {
		t.Fatalf("mergedIntervalMs = %d, want 1300", got)
	}
}

func TestComputeStepTimingLiveAndEstimated(t *testing.T) {
	// Live reasoning + answer + tool execution:
	// created=10_000, firstToken(reasoning)=10_800 (TTFT=800ms), firstText=11_600 (TTFA=1600ms),
	// completed=16_000 (total=6000ms), toolMs=2200ms -> pureGen=(16000-10800)-2200=3000ms,
	// genTokens=210+90=300 -> 100.0 tok/s.
	live := computeStepTiming(10_000, 16_000, 10_800, 11_600, 2_200, timingSourceLive, 210, 90)
	if live == nil {
		t.Fatal("live timing is nil")
	}
	if live.Source != timingSourceLive || live.DurationMs != 6000 || live.ToolMs != 2200 || live.ModelMs != 3800 || live.GenMs != 3000 {
		t.Fatalf("unexpected live durations: %+v", live)
	}
	if live.TtftMs == nil || *live.TtftMs != 800 {
		t.Fatalf("ttft = %v, want 800", live.TtftMs)
	}
	if live.TtfaMs == nil || *live.TtfaMs != 1600 {
		t.Fatalf("ttfa = %v, want 1600", live.TtfaMs)
	}
	if live.TokPerSec == nil || *live.TokPerSec != 100.0 {
		t.Fatalf("tok/s = %v, want 100.0", live.TokPerSec)
	}

	// Historical/estimated row (no live firstTokenAt): TTFT/TTFA stay nil, tok/s uses modelMs (6000 - 2000 = 4000ms).
	est := computeStepTiming(10_000, 16_000, 0, 0, 2_000, "", 160, 40)
	if est == nil {
		t.Fatal("estimated timing is nil")
	}
	if est.Source != timingSourceEstimated || est.TtftMs != nil || est.TtfaMs != nil {
		t.Fatalf("unexpected estimated timing: %+v", est)
	}
	if est.TokPerSec == nil || *est.TokPerSec != 50.0 {
		t.Fatalf("estimated tok/s = %v, want 50.0", est.TokPerSec)
	}

	// Sub-50ms duration does not report absurd tok/s.
	short := computeStepTiming(10_000, 10_020, 10_005, 10_005, 0, timingSourceLive, 100, 0)
	if short == nil || short.TokPerSec != nil {
		t.Fatalf("short step reported tok/s: %+v", short)
	}
}

func TestLiveTimingPreservedAcrossResavesAndHistoryAPI(t *testing.T) {
	root := t.TempDir()
	db, ledger := openUsageTestDB(t, filepath.Join(root, "projects.sqlite"))
	defer db.Close()

	base := int64(1_765_000_000_000)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/ses_perf":
			_ = json.NewEncoder(w).Encode(obj{"data": obj{"id": "ses_perf", "time": obj{"created": float64(base)}}})
		case "/api/session/ses_perf/message":
			_ = json.NewEncoder(w).Encode(obj{
				"data": []obj{
					{
						"id": "msg_live", "sessionID": "ses_perf", "type": "assistant", "agent": "build",
						"time":   obj{"created": float64(base), "completed": float64(base + 5000)},
						"model":  obj{"id": "PICS LLM", "providerID": "pics"},
						"tokens": obj{"input": 500.0, "output": 200.0, "reasoning": 100.0, "cache": obj{"read": 0.0, "write": 0.0}},
						"text":   "hello",
						"content": []obj{
							{"id": "call_1", "type": "tool", "name": "read", "state": obj{
								"status": "completed",
								"time":   obj{"start": float64(base + 1500), "end": float64(base + 2500)},
							}},
						},
					},
					{
						"id": "msg_hist", "sessionID": "ses_perf", "type": "assistant", "agent": "build",
						"time":   obj{"created": float64(base - 10_000), "completed": float64(base - 6_000)},
						"model":  obj{"id": "PICS LLM", "providerID": "pics"},
						"tokens": obj{"input": 300.0, "output": 200.0, "reasoning": 0.0, "cache": obj{"read": 0.0, "write": 0.0}},
						"text":   "older",
					},
				},
				"cursor": obj{},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer native.Close()

	s := newState()
	s.usage = ledger
	p := &Provider{Config: Config{ID: "pv", Name: "OpenCode", Protocol: "v2", Profile: root}, epoch: "ep1", address: native.URL, client: native.Client()}
	ws := Workspace{ID: "ws1", Directory: root}
	s.projects["proj1"] = Project{ID: "proj1", Name: "Demo", Directory: root, Workspaces: []Workspace{ws}}
	s.providers["pv"] = p
	s.health["pv"] = Health{Process: true, API: true, Stream: true}
	key := "pv~ses_perf"
	s.sessions[key] = Session{Key: key, Project: "proj1", Workspace: "ws1", Provider: "pv", Native: "ses_perf", Title: "Perf Test", Status: "idle", Updated: base + 5000}

	// Simulate live stream arrival for msg_live: reasoning at +500ms, text at +1000ms.
	s.nativeEvent(context.Background(), p, obj{"type": "session.execution.started", "created": float64(base), "data": obj{"sessionID": "ses_perf"}})
	s.nativeEvent(context.Background(), p, obj{"type": "session.reasoning.delta", "created": float64(base + 500), "data": obj{"sessionID": "ses_perf", "assistantMessageID": "msg_live", "delta": "think"}})
	s.nativeEvent(context.Background(), p, obj{"type": "session.text.delta", "created": float64(base + 1000), "data": obj{"sessionID": "ses_perf", "assistantMessageID": "msg_live", "delta": "hello"}})
	s.nativeEvent(context.Background(), p, obj{"type": "session.execution.succeeded", "created": float64(base + 5000), "data": obj{"sessionID": "ses_perf"}})

	// Ingest via head read; live timing must persist.
	if ok, err := s.ingestUsageHead(context.Background(), key); err != nil || !ok {
		t.Fatalf("ingestUsageHead = %v, %v", ok, err)
	}
	// Forget in-memory timings (simulates Daemon restart) and re-save from history:
	// persisted live timing must NOT be clobbered by a later backfill.
	s.timings.forgetSession(key)
	if ok, err := s.ingestUsageHead(context.Background(), key); err != nil || !ok {
		t.Fatalf("second ingestUsageHead = %v, %v", ok, err)
	}

	// Check GET /api/sessions/{key}/messages?timeline=1 enriches both live and historical messages.
	mux := http.NewServeMux()
	s.historyRoutes(mux)
	s.usageRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions/"+key+"/messages?timeline=1", nil))
	if rec.Code != 200 {
		t.Fatalf("messages status %d: %s", rec.Code, rec.Body.String())
	}
	var hist struct {
		Messages []historyMessage `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	byID := map[string]historyMessage{}
	for _, m := range hist.Messages {
		byID[m.ID] = m
	}
	liveMsg := byID["msg_live"]
	if liveMsg.Timing == nil || liveMsg.Timing.Source != timingSourceLive {
		t.Fatalf("msg_live timing = %+v, want live", liveMsg.Timing)
	}
	// TTFT=500ms, TTFA=1000ms, tool=1000ms, pureGen=(5000-500)-1000=3500ms, 300tok/3.5s=85.7 tok/s.
	if liveMsg.Timing.TtftMs == nil || *liveMsg.Timing.TtftMs != 500 || liveMsg.Timing.TtfaMs == nil || *liveMsg.Timing.TtfaMs != 1000 {
		t.Fatalf("msg_live ttft/ttfa = %+v", liveMsg.Timing)
	}
	if liveMsg.Timing.ToolMs != 1000 || liveMsg.Timing.TokPerSec == nil || math.Abs(*liveMsg.Timing.TokPerSec-85.7) > 0.1 {
		t.Fatalf("msg_live tool/tps = %+v", liveMsg.Timing)
	}
	histMsg := byID["msg_hist"]
	if histMsg.Timing == nil || histMsg.Timing.Source != timingSourceEstimated || histMsg.Timing.TtftMs != nil {
		t.Fatalf("msg_hist timing = %+v, want estimated with nil TTFT", histMsg.Timing)
	}
	if histMsg.Timing.TokPerSec == nil || *histMsg.Timing.TokPerSec != 50.0 {
		t.Fatalf("msg_hist tok/s = %v, want 50.0", histMsg.Timing.TokPerSec)
	}

	// Check GET /api/usage/summary aggregates both live and estimated performance metrics.
	srec := httptest.NewRecorder()
	mux.ServeHTTP(srec, httptest.NewRequest("GET", "/api/usage/summary?from=2025-12-01&to=2025-12-10&tz=UTC&bucket=day&by=model", nil))
	if srec.Code != 200 {
		t.Fatalf("summary status %d: %s", srec.Code, srec.Body.String())
	}
	var summary struct {
		Totals struct {
			Performance *performanceMetrics `json:"performance"`
		} `json:"totals"`
		Breakdowns map[string][]struct {
			Key         string              `json:"key"`
			Performance *performanceMetrics `json:"performance"`
		} `json:"breakdowns"`
	}
	if err := json.Unmarshal(srec.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	perf := summary.Totals.Performance
	if perf == nil || perf.LiveTurns != 1 || perf.TimedTurns != 2 {
		t.Fatalf("summary perf = %+v", perf)
	}
	if perf.AvgTtftMs == nil || *perf.AvgTtftMs != 500 || perf.P50TtftMs == nil || *perf.P50TtftMs != 500 {
		t.Fatalf("summary ttft = %+v", perf)
	}
	if perf.GenTokPerSec == nil || math.Abs(*perf.GenTokPerSec-85.7) > 0.1 {
		t.Fatalf("summary genTokPerSec = %+v", perf)
	}
	// Overall model time: (5000-1000) + 4000 = 8000ms, tokens = 300 + 200 = 500 -> 62.5 tok/s.
	if perf.EstTokPerSec == nil || math.Abs(*perf.EstTokPerSec-62.5) > 0.1 {
		t.Fatalf("summary estTokPerSec = %+v", perf)
	}
	if len(summary.Breakdowns["model"]) != 1 || summary.Breakdowns["model"][0].Performance == nil {
		t.Fatalf("model breakdown missing performance: %+v", summary.Breakdowns["model"])
	}
}

func TestLiveGapMarksTimingUnverified(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "pv", Protocol: "v2"}, epoch: "ep1"}
	key := "pv~ses_gap"
	s.providers["pv"] = p
	s.sessions[key] = Session{Key: key, Provider: "pv", Native: "ses_gap", Status: "running"}
	s.liveGap = map[string]bool{key: true}

	base := int64(1_765_000_000_000)
	s.nativeEvent(context.Background(), p, obj{"type": "session.text.delta", "created": float64(base + 400), "data": obj{"sessionID": "ses_gap", "assistantMessageID": "m1", "delta": "partial"}})

	recs := s.attachLiveTimings(key, []usageRecord{{Message: "m1", Created: base, Completed: base + 2000, messageUsage: messageUsage{Output: 50}}})
	if recs[0].TimingSource != "" || recs[0].FirstTokenAt != 0 {
		t.Fatalf("liveGap step must not claim live TTFT: %+v", recs[0])
	}
}
