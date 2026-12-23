package ade

import (
	"net/url"
	"reflect"
	"testing"
)

func TestUsageProviderModel(t *testing.T) {
	s, mux := usageQueryState(t)
	const model = "lab/테스트 모델/A +#"
	other := Session{Key: "second~ses_one", Provider: "second", Native: "ses_one", Project: "one", Workspace: "ws-one"}
	s.providers["second"] = &Provider{Config: Config{ID: "second", Name: "Lab"}}
	s.sessions[other.Key] = other
	for _, row := range []Session{other, s.sessions["provider~ses_child"]} {
		rec, _ := nativeUsageRecord(usageItem("pair", ms("2026-03-02T14:00:00Z"), 70))
		rec.Model, rec.FirstTokenAt, rec.TimingSource = model, rec.Created+700, timingSourceLive
		if err := s.usage.save(t.Context(), row, nil, []usageRecord{rec}); err != nil {
			t.Fatal(err)
		}
	}
	const params = "?from=2026-03-02&to=2026-03-02&tz=Asia%2FSeoul&project=one"
	const summary = "/api/usage/summary" + params + "&bucket=week"
	const byPair = summary + "&by=provider_model"
	var legacy, out usageTestSummary
	usageGET(t, mux, summary, 200, &legacy)
	usageGET(t, mux, byPair, 200, &out)
	pairs := out.Breakdowns["provider_model"]
	delete(out.Breakdowns, "provider_model")
	if len(pairs) != 4 || !reflect.DeepEqual(pairs, out.Buckets[0].Groups) || !reflect.DeepEqual(out.Breakdowns, legacy.Breakdowns) || len(legacy.Breakdowns) != 4 || !reflect.DeepEqual(out.Totals, legacy.Totals) {
		t.Fatalf("unexpected groups: %+v", pairs)
	}
	filter := "&providerId=provider&modelId=" + url.QueryEscape(model)
	usageGET(t, mux, byPair+filter, 200, &out)
	g := out.Breakdowns["provider_model"][0]
	if g.Key != `["provider","lab/테스트 모델/A +#"]` || g.ProviderID != "provider" || g.ModelID == nil || *g.ModelID != model || g.Label != "OpenCode · "+model || g.Sessions != 1 || g.Turns != 1 || g.Total != turnTotal(70) || g.Performance == nil || g.Performance.LiveTurns != 1 || g.Performance.AvgTtftMs == nil || *g.Performance.AvgTtftMs != 700 || !reflect.DeepEqual(g.usageTotals, out.Totals) || !reflect.DeepEqual(g, out.Buckets[0].Groups[0]) {
		t.Fatalf("pair: %+v", g)
	}
	var sessions usageTestSessions
	usageGET(t, mux, "/api/usage/sessions"+params+filter, 200, &sessions)
	if len(sessions.Rows) != 2 || sessions.Rows[0].Total != 0 || sessions.Rows[0].Rollup.Total != g.Total || sessions.Rows[1].Total != g.Total || sessions.Rows[1].Depth != 1 {
		t.Fatalf("filtered tree: %+v", sessions)
	}
	s.imports.filters = map[string]importFilter{"ws-one": {"provider": {"ses_one": true}}}
	var filtered struct {
		ProviderModelOptions []usageGroupInfo
		Totals               usageTotals
	}
	usageGET(t, mux, byPair+filter, 200, &filtered)
	if filtered.Totals.Turns != 0 || len(filtered.ProviderModelOptions) != 1 || *filtered.ProviderModelOptions[0].ModelID == model {
		t.Fatalf("scope: %+v", filtered)
	}
	usageGET(t, mux, byPair+"&providerId=provider", 400, nil)
	usageGET(t, mux, byPair+"&modelId=m", 400, nil)
}

func TestUsagePairUnknownModelAndPreviousPeriod(t *testing.T) {
	s, mux := usageQueryState(t)
	row := s.sessions["provider~ses_one"]
	for _, day := range []string{"01", "02"} {
		rec, _ := nativeUsageRecord(usageItem("unknown"+day, ms("2026-03-"+day+"T02:00:00Z"), 8))
		rec.Model = ""
		if err := s.usage.save(t.Context(), row, nil, []usageRecord{rec}); err != nil {
			t.Fatal(err)
		}
	}
	var out usageTestSummary
	usageGET(t, mux, "/api/usage/summary?from=2026-03-02&to=2026-03-02&bucket=month&by=provider_model&providerId=provider&modelId=", 200, &out)
	groups := out.Breakdowns["provider_model"]
	if len(groups) != 1 || groups[0].ModelID == nil || *groups[0].ModelID != "" || groups[0].Key != `["provider",""]` || out.Previous.Input != 8 || out.Totals.Input != 8 || out.Buckets[0].Input != 8 {
		t.Fatalf("unexpected unknown model group: %+v", out)
	}
}
