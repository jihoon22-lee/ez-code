package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnboardingDetectReadOnlyCLIsAndSuggestedProject(t *testing.T) {
	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "opencode")
	script := "#!/bin/sh\necho 'opencode 2.6.7'\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	repoDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(repoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EZ_CODE_LAUNCH_CWD", repoDir)

	s := newState()
	out := s.detectOnboarding(context.Background(), []string{binDir}, false)
	if needs, _ := out["needsOnboarding"].(bool); !needs {
		t.Fatalf("expected needsOnboarding=true on empty state: %+v", out)
	}
	clis, _ := out["detectedCLIs"].([]detectedCLI)
	foundOC := false
	for _, c := range clis {
		if c.Kind == "opencode" {
			foundOC = true
			if !c.Found || c.Path != fakeBin || !strings.Contains(c.Version, "2.6.7") || c.Registered {
				t.Fatalf("unexpected opencode detection: %+v", c)
			}
		}
	}
	if !foundOC {
		t.Fatal("opencode candidate missing")
	}
	sug, ok := out["suggestedProject"].(*suggestedProject)
	if !ok || sug == nil || !sug.IsGit || sug.Directory != resolveExistingPath(repoDir) {
		t.Fatalf("unexpected suggestedProject: %#v", out["suggestedProject"])
	}
}

func TestUpdaterRoutesStagedAndOptInRemoteAndDrain(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	stagedDir := filepath.Join(root, "releases", "v0.14.0")
	if err := os.MkdirAll(filepath.Join(stagedDir, "web"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedDir, "ez-code"), []byte("bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedDir, "web", "index.html"), []byte("<html/>"), 0644); err != nil {
		t.Fatal(err)
	}

	remoteHits := 0
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteHits++
		writeJSON(w, obj{
			"tag_name":     "v0.99.0",
			"html_url":     "https://github.com/jihoon22-lee/ez-code/releases/tag/v0.99.0",
			"published_at": "2026-12-27T00:00:00Z",
		})
	}))
	defer remoteSrv.Close()
	t.Setenv("EZ_CODE_UPDATE_CHECK_URL", remoteSrv.URL)

	s := newState()
	s.admission = &releaseAdmission{}
	mux := http.NewServeMux()
	s.updaterRoutes(mux)

	// Default GET does NOT contact remote server (opt-in only).
	w := doJSONReq(t, mux, "GET", "/api/system/updates", nil)
	if w.Code != http.StatusOK || remoteHits != 0 {
		t.Fatalf("default updates check = %d remoteHits=%d body=%s", w.Code, remoteHits, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"v0.14.0"`) {
		t.Fatalf("staged release missing: %s", w.Body.String())
	}

	// Explicit checkRemote=1 queries remote endpoint and compares semver.
	w = doJSONReq(t, mux, "GET", "/api/system/updates?checkRemote=1", nil)
	if w.Code != http.StatusOK || remoteHits != 1 || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("remote check = %d remoteHits=%d body=%s", w.Code, remoteHits, w.Body.String())
	}

	// Stage validation verifies staged release and returns switch command.
	w = doJSONReq(t, mux, "POST", "/api/system/updates/stage", obj{"version": "v0.14.0"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `release activate daemon v0.14.0 --drain`) || !strings.Contains(w.Body.String(), `release activate gateway v0.14.0`) {
		t.Fatalf("stage check = %d body=%s", w.Code, w.Body.String())
	}

	// Drain toggle switches admission drain mode cleanly.
	w = doJSONReq(t, mux, "POST", "/api/system/updates/drain", obj{"enabled": true})
	if w.Code != http.StatusOK || !s.admission.isDraining() {
		t.Fatalf("drain enable = %d draining=%v", w.Code, s.admission.isDraining())
	}
	w = doJSONReq(t, mux, "POST", "/api/system/updates/drain", obj{"enabled": false})
	if w.Code != http.StatusOK || s.admission.isDraining() {
		t.Fatalf("drain disable = %d draining=%v", w.Code, s.admission.isDraining())
	}
}

func TestPricingAndPersonalBudgetAlertsAndAutoPause(t *testing.T) {
	s, _ := storeFixture(t)
	s.usage = &usageLedger{db: s.registry.db}
	mux := http.NewServeMux()
	s.pricingBudgetRoutes(mux)

	// Upsert custom pricing for a custom model (provider reports cost=0).
	w := doJSONReq(t, mux, "PUT", "/api/usage/pricing", obj{
		"model":          "my-local-model",
		"inputPerM":      10.0,
		"outputPerM":     20.0,
		"cacheReadPerM":  1.0,
		"cacheWritePerM": 0.0,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("put pricing = %d %s", w.Code, w.Body.String())
	}

	// Insert two usage rows for today:
	// 1. Provider-reported cost = $0.50
	// 2. Unpriced turn (cost=0) with 50k input ($0.50 est) + 25k output ($0.50 est) = $1.00 est
	nowMs := time.Now().UnixMilli()
	_, err := s.registry.db.Exec(
		`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,model,created,completed,input,output,reasoning,cache_read,cache_write,cost)
		 VALUES('oc~s1','m1','p1','w1','oc','s1','reported-model',?,?,1000,1000,0,0,0,0.50),
		       ('oc~s1','m2','p1','w1','oc','s1','oc/my-local-model',?,?,50000,25000,0,0,0,0.0)`,
		nowMs, nowMs, nowMs, nowMs,
	)
	if err != nil {
		t.Fatal(err)
	}

	// Set global daily budget to $1.80 (total $1.50 = 83.3% => warning, autoPaused=false).
	w = doJSONReq(t, mux, "PUT", "/api/usage/budget", obj{
		"scope":          "global",
		"dailyUsd":       1.80,
		"monthlyUsd":     20.0,
		"warnPct":        80,
		"pauseAutoOnCap": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("put budget warning = %d %s", w.Code, w.Body.String())
	}
	var st budgetStatusView
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Daily.State != "warning" || st.AutoPaused || st.Daily.ReportedUSD < 0.49 || st.Daily.EstimatedUSD < 0.99 {
		t.Fatalf("expected warning with reported=0.50 estimated=1.00, got %+v", st)
	}
	if s.isAutoBudgetPaused(context.Background(), "p1") {
		t.Fatal("should not pause automatic runs at warning threshold")
	}

	// Lower daily cap to $1.40 (total $1.50 >= 100% => exceeded, autoPaused=true).
	w = doJSONReq(t, mux, "PUT", "/api/usage/budget", obj{
		"scope":          "global",
		"dailyUsd":       1.40,
		"monthlyUsd":     20.0,
		"warnPct":        80,
		"pauseAutoOnCap": true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("put budget exceeded = %d %s", w.Code, w.Body.String())
	}
	if !s.isAutoBudgetPaused(context.Background(), "p1") {
		t.Fatal("expected automatic execution to pause at 100% cap")
	}

	// Delete custom price and verify DELETE returns 204.
	w = doJSONReq(t, mux, "DELETE", "/api/usage/pricing?model="+url.QueryEscape("my-local-model"), nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete pricing = %d", w.Code)
	}
}

func TestGatewayOpenTokenAndQRPairCode(t *testing.T) {
	root := t.TempDir()
	b, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()

	// 1. Write a fresh 60s open-token and redeem via GET /auth/open?token=...
	tok := "0123456789abcdef0123456789abcdef"
	if err := writePrivateFile(filepath.Join(root, "open-token"), []byte(tok)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/auth/open?token="+tok, nil)
	w := httptest.NewRecorder()
	b.redeemOpenToken(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("redeemOpenToken = %d loc=%q body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "ez_session" {
		t.Fatalf("expected ez_session cookie, got %+v", cookies)
	}

	// Reusing the consumed token must fail with 401.
	w2 := httptest.NewRecorder()
	b.redeemOpenToken(w2, httptest.NewRequest("GET", "/auth/open?token="+tok, nil))
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused open-token, got %d", w2.Code)
	}

	// 2. Authenticated POST /auth/pair-code generates a fresh code and URLs.
	w3 := httptest.NewRecorder()
	b.handle(w3, httptest.NewRequest("POST", "/auth/pair-code", nil), "cur", Access{Local: 24242, DNS: "box.ts.net", Public: 8443})
	if w3.Code != http.StatusOK {
		t.Fatalf("pair-code = %d %s", w3.Code, w3.Body.String())
	}
	var issued struct {
		Code       string `json:"code"`
		LocalURL   string `json:"localUrl"`
		TailnetURL string `json:"tailnetUrl"`
	}
	if err := json.Unmarshal(w3.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if len(issued.Code) != 24 || issued.LocalURL != "http://localhost:24242" || issued.TailnetURL != "https://box.ts.net:8443" {
		t.Fatalf("unexpected pair-code response: %+v", issued)
	}
}
