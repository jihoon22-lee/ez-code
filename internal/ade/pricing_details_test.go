package ade

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestPricingDetailsAreStoredAndVersioned(t *testing.T) {
	s, root := storeFixture(t)
	mux := http.NewServeMux()
	s.pricingBudgetRoutes(mux)
	save := func(name string, data obj, status int) {
		t.Helper()
		if w := doJSONReq(t, mux, "PUT", "/api/usage/"+name, data); w.Code != status {
			t.Fatalf("%s %d: %s", name, w.Code, w.Body.String())
		}
	}
	read := func(s *State) modelPrice {
		t.Helper()
		prices, err := s.loadModelPricing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		price, ok := matchModelPrice("oc/fixture", prices)
		if !ok {
			t.Fatal("missing saved model")
		}
		return price
	}
	in := obj{"model": "fixture", "inputPerM": 0, "cacheReadPerM": 1, "cacheWritePerM": 3, "expectedUpdated": 0}
	save("pricing", in, 200)
	price := read(s)
	if price.InputPerM != 0 || price.CacheReadPerM != 1 || price.CacheWritePerM != 3 || !slices.Equal(price.Unspecified, []string{"outputPerM"}) {
		t.Fatalf("stored: %+v", price)
	}
	save("pricing", in, 409)
	in["expectedUpdated"] = price.Updated
	in["cacheWritePerM"] = 0
	save("pricing", in, 200)
	save("pricing", in, 409)
	del := func(rev int64, status int) {
		t.Helper()
		if w := doJSONReq(t, mux, "DELETE", "/api/usage/pricing?model=fixture&expectedUpdated="+strconv.FormatInt(rev, 10), nil); w.Code != status {
			t.Fatalf("delete %d: %s", w.Code, w.Body.String())
		}
	}
	del(price.Updated, 409)
	price = read(s)
	in["expectedUpdated"] = price.Updated
	delete(in, "cacheReadPerM")
	save("pricing", in, 200)
	if err := s.registry.db.Close(); err != nil {
		t.Fatal(err)
	}
	registry, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	later := newState()
	later.registry = registry
	price = read(later)
	if price.CacheWritePerM != 0 || !slices.Equal(price.Unspecified, []string{"outputPerM", "cacheReadPerM"}) {
		t.Fatalf("after restart: %+v", price)
	}
	s.registry = registry
	del(price.Updated, 204)
	in["expectedUpdated"] = price.Updated
	save("pricing", in, 409) // No resurrection after deletion.
	save("pricing", obj{"model": "empty"}, 400)
	save("pricing", obj{"model": "bad", "cacheWritePerM": -1}, 400)
}

func TestBudgetThresholdsForRepeatedCharges(t *testing.T) {
	s, _ := storeFixture(t)
	s.usage = &usageLedger{db: s.registry.db}
	mux := http.NewServeMux()
	s.pricingBudgetRoutes(mux)
	for path, data := range map[string]obj{
		"pricing": {"model": "fixture", "cacheWritePerM": 1},
		"budget":  {"scope": "global", "dailyUsd": 1, "monthlyUsd": 1},
	} {
		if w := doJSONReq(t, mux, "PUT", "/api/usage/"+path, data); w.Code != 200 {
			t.Fatalf("save %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	now := time.Now()
	for _, charge := range []float64{0, 0.1} {
		if _, err := s.registry.db.Exec("DELETE FROM usage_ledger"); err != nil {
			t.Fatal(err)
		}
		for i := range 10 {
			// Unpriced turns cost 10 cents in cache writes. A reported
			// charge covers the entire turn and replaces this estimate.
			_, err := s.registry.db.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,model,created,completed,input,output,reasoning,cache_read,cache_write,cost)
			 VALUES('s', ?, 'p', 'w','oc','s','oc/fixture',?,?,0,0,0,0,100000,?)`, strconv.Itoa(i), now.UnixMilli(), now.UnixMilli(), charge)
			if err != nil {
				t.Fatal(err)
			}
			status, err := s.computeBudgetStatus(t.Context(), "global", now)
			if err != nil {
				t.Fatal(err)
			}
			want := "ok"
			if i >= 7 {
				want = "warning"
			}
			if i == 9 {
				want = "exceeded"
			}
			if i == 9 && (status.Daily.TotalUSD != 1 || status.Monthly.TotalUSD != 1 || (charge == 0 && status.Daily.Estimate.CacheWrite != 1)) {
				t.Errorf("repeated charges: %+v", status)
			}
			if status.Daily.State != want || status.Monthly.State != want || status.AutoPaused != (i == 9) {
				t.Errorf("cost=%g after %d rows: daily=%+v monthly=%+v", charge, i+1, status.Daily, status.Monthly)
			}
		}
	}
	if got := evaluatePeriod(1, 0.29, 0, 29); got.State != "warning" {
		t.Errorf("29 percent equals the configured warning: %+v", got)
	}
	if got := evaluatePeriod(1, 0.999999, 0, 80); got.State != "warning" {
		t.Errorf("below cap: %+v", got)
	}
}

func TestBudgetScopesAndCacheComponents(t *testing.T) {
	s, _ := storeFixture(t)
	s.projects["p1"] = Project{ID: "p1"}
	s.projects["p2"] = Project{ID: "p2"}
	s.usage = &usageLedger{db: s.registry.db}
	mux := http.NewServeMux()
	s.pricingBudgetRoutes(mux)
	put := func(path string, req obj, status int) {
		t.Helper()
		if w := doJSONReq(t, mux, "PUT", "/api/usage/"+path, req); w.Code != status {
			t.Fatalf("%s %d: %s", path, w.Code, w.Body.String())
		}
	}
	put("pricing", obj{"model": "fixture", "cacheReadPerM": 1, "cacheWritePerM": 4, "outputPerM": 0}, 200)
	now := time.Now()
	for _, id := range []string{"p1", "p2"} {
		_, err := s.registry.db.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,model,created,completed,input,output,reasoning,cache_read,cache_write,cost)
		 VALUES(?, 'm1',?, 'w','oc','s','oc/fixture',?,?,1000,500,25,100000,50000,0),
		 (?, 'm2',?, 'w','oc','s','oc/fixture',?,?,1000,500,25,100000,50000,0.20)`,
			"oc~"+id, id, now.UnixMilli(), now.UnixMilli(), "oc~"+id, id, now.UnixMilli(), now.UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
	}
	put("budget", obj{"scope": "global", "dailyUsd": 1, "expectedUpdated": 0}, 200)
	put("budget", obj{"scope": "p1", "dailyUsd": 0.50, "expectedUpdated": 0}, 200)
	put("budget", obj{"scope": "p1", "dailyUsd": 3, "expectedUpdated": 0}, 409)
	one, err := s.computeBudgetStatus(t.Context(), "p1", now)
	if err != nil {
		t.Fatal(err)
	}
	day := one.Daily
	if !one.AutoPaused || day.TotalUSD != 0.5 || day.ReportedUSD != 0.2 || day.EstimatedUSD != 0.3 || day.Estimate.CacheRead != 0.1 || day.Estimate.CacheWrite != 0.2 || !day.Estimate.Partial || one.Monthly.TotalUSD != day.TotalUSD {
		t.Fatalf("p1: %+v", one)
	}
	if !s.isAutoBudgetPaused(t.Context(), "p2") {
		t.Fatal("global limit not applied to second project")
	}
	limit, err := s.loadBudget(t.Context(), "global")
	if err != nil {
		t.Fatal(err)
	}
	put("budget", obj{"scope": "global", "dailyUsd": 2, "expectedUpdated": limit.Updated}, 200)
	put("budget", obj{"scope": "global", "dailyUsd": 0, "expectedUpdated": limit.Updated}, 409)
	if s.isAutoBudgetPaused(t.Context(), "p2") || !s.isAutoBudgetPaused(t.Context(), "p1") {
		t.Fatal("project limits were mixed")
	}
	_, zero := estimateRowCost(ledgerRow{Model: "fixture", Input: 1}, []modelPrice{{Model: "fixture"}})
	if zero.Partial {
		t.Fatal("an explicit zero is an available price")
	}
}
