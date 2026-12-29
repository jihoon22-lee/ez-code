package ade

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestA2UIRichV2ContractAndGuideRoutes(t *testing.T) {
	if !slices.Contains(ReleaseContract().Provides, "a2ui-rich-v2") {
		t.Fatal("ReleaseContract().Provides missing a2ui-rich-v2")
	}

	g := newUIGuideStore()
	if !g.effective("") || !g.effective("oc~s1") {
		t.Fatal("rich UI guide should default to enabled")
	}

	mux := http.NewServeMux()
	g.routes(mux)

	// Per-session override disables only that session.
	body := bytes.NewBufferString(`{"sessionKey":"oc~s1","enabled":false}`)
	req := httptest.NewRequest(http.MethodPut, "/api/ui-guide", body)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/ui-guide status = %d", rec.Code)
	}
	if g.effective("oc~s1") {
		t.Fatal("expected oc~s1 to be disabled")
	}
	if !g.effective("oc~s2") {
		t.Fatal("expected oc~s2 to inherit global default true")
	}

	// Reset per-session override restores inheritance.
	req = httptest.NewRequest(http.MethodPut, "/api/ui-guide", bytes.NewBufferString(`{"sessionKey":"oc~s1","reset":true}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !g.effective("oc~s1") {
		t.Fatal("expected oc~s1 to inherit global default after reset")
	}

	// Global toggle off disables sessions without override.
	req = httptest.NewRequest(http.MethodPut, "/api/ui-guide", bytes.NewBufferString(`{"enabled":false}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if g.effective("") || g.effective("oc~s2") {
		t.Fatal("expected global toggle off to disable effective guide")
	}

	// GET snapshot returns current state.
	req = httptest.NewRequest(http.MethodGet, "/api/ui-guide", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var snap struct {
		Enabled  bool            `json:"enabled"`
		Sessions map[string]bool `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if snap.Enabled {
		t.Fatal("expected snapshot enabled=false")
	}
}

func TestTierBReactiveSurfaceBlocksValidation(t *testing.T) {
	minVal, maxVal, stepVal := 1.0, 50.0, 1.0
	doc := surfaceDocument{
		Kind:     "panel",
		Layout:   "column",
		Title:    "Reactive Estimate & Decision",
		Fallback: "Estimate summary",
		State: map[string]any{
			"seats":  10.0,
			"plan":   "Pro",
			"annual": true,
			"rows":   []any{map[string]any{"item": "API", "cost": 29.0}},
		},
		Blocks: []surfaceBlock{
			{Kind: "slider", Label: "좌석 수", Bind: "seats", Min: &minVal, Max: &maxVal, Step: &stepVal, Unit: "석"},
			{Kind: "choice", Label: "요금제", Bind: "plan", Options: []string{"Basic", "Pro"}},
			{Kind: "toggle", Label: "연간 결제", Bind: "annual", Text: "20% 할인"},
			{Kind: "editable_table", Label: "항목", Bind: "rows", Keys: []string{"item", "cost"}},
			{Kind: "metric", Label: "월 총액", Expr: "fmt($seats * ($plan == 'Pro' ? 29 : 12))"},
			{Kind: "plan", Label: "실행 계획", PlanSteps: []surfacePlanStep{{Title: "스키마 추가", Files: []string{"internal/ade/surface_blocks.go"}, Risk: "low", Estimate: "1h"}}},
			{Kind: "decision", Label: "큐 선택", Criteria: []string{"처리량", "운영비"}, DecisionOptions: []surfaceDecisionOption{
				{Name: "pg-boss", Scores: []float64{4, 5}, Pros: []string{"Postgres 재사용"}},
				{Name: "BullMQ", Scores: []float64{5, 2}, Cons: []string{"Redis 필요"}},
			}},
			{Kind: "actions", Label: "다음 작업", CardActions: []surfaceCardAction{
				{ID: "go", Label: "진행", Mode: "send", Text: "진행해 주세요", Variant: "primary"},
				{ID: "edit", Label: "수정", Mode: "prefill", Text: "수정 요청: "},
			}},
		},
		Actions: []surfaceCardAction{
			{ID: "confirm", Label: "확정", Mode: "send", Variant: "primary"},
		},
	}
	if !doc.valid() {
		t.Fatal("expected Tier B reactive panel document to be valid")
	}

	// Verify MCP tool definitions expose full document schema & instructions.
	defs := mcpSurfaceToolDefs()
	raw, _ := json.Marshal(defs)
	if !strings.Contains(string(raw), "decisionOptions") || !strings.Contains(string(raw), "editable_table") {
		t.Fatalf("expected mcpSurfaceToolDefs to include full Tier B schema: %s", string(raw))
	}
}

func TestUIGuideConfirmationIsBoundToTheActiveStore(t *testing.T) {
	f := newAssignFixture(t)
	row := f.chat
	row.StorageScope = "test-scope"
	f.s.sessions[row.Key] = row
	guide := newSurfaceBroker(f.s).guide
	mux := http.NewServeMux()
	guide.routes(mux)
	put := func(owner string, data obj) int {
		t.Helper()
		b, _ := json.Marshal(data)
		req := httptest.NewRequest("PUT", "/api/ui-guide", bytes.NewReader(b))
		req.Header.Set("X-Ez-Session-Store", "v1:"+owner)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code
	}
	body := obj{"sessionKey": row.Key, "enabled": false}
	if code := put("old", body); code != 409 || !guide.effective(row.storedKey()) {
		t.Fatalf("stale session: %d", code)
	}
	if code := put(row.StorageScope, body); code != 200 || guide.effective(row.storedKey()) || !guide.effective(row.Key) {
		t.Fatalf("scope: %d", code)
	}
	if code := put(row.StorageScope, obj{"sessionKey": row.Key}); code != 400 {
		t.Fatalf("no action: %d", code)
	}
}
