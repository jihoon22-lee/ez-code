package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Two tabs can still use the same public key after one switches databases.
// The old tab must never read or change the replacement session.
func TestSessionStoreRequestScope(t *testing.T) {
	s, _ := storeFixture(t)
	p := inactiveProvider(Config{ID: "agent", Protocol: protocolPiRPC, Profile: t.TempDir(), storageScope: strings.Repeat("a", 64)})
	ws := t.TempDir()
	mux := agentState(t, s, p, "same", ws)
	s.sessionTreeRoutes(mux)
	s.contextInspectorRoutes(mux)
	s.insightRoutes(mux)
	s.executionRoutes(mux)
	s.checkpointRoutes(mux)
	s.attentionRoutes(mux, context.Background())
	newSurfaceBroker(s).routes(mux)
	mux.HandleFunc("GET /api/sessions/{key}/native-choices", s.nativeComposerCatalog)
	mux.HandleFunc("GET /api/sessions/{key}", func(w http.ResponseWriter, r *http.Request) {
		if _, p := s.sessionLookup(w, r); p != nil {
			w.WriteHeader(204)
		}
	})
	// Offline: if the check were skipped, history would return an empty page.
	s.health[p.ID] = Health{}
	base := "/api/sessions/agent~same"
	request := func(method, path, body string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		for _, header := range headers {
			r.Header.Add("X-Ez-Session-Store", header)
		}
		r.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, r)
		return resp
	}
	valid := "v1:" + p.storageScope
	for _, path := range []string{"", "/messages?timeline=1", "/messages/item000001", "/export?format=json", "/native-choices", "/context-usage", "/tree", "/insights/plan", "/execution", "/extensions", "/surfaces", "/checkpoints"} {
		t.Run("read"+path, func(t *testing.T) {
			for _, headers := range [][]string{{"v1:"}, {valid, "v1:"}} {
				resp := request("GET", path, "", headers...)
				if resp.Code != 409 || resp.Header().Get(errorCodeHeader) != codeSessionStoreChanged {
					t.Fatalf("stale request returned %d %q", resp.Code, resp.Header().Get(errorCodeHeader))
				}
			}
		})
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/plan", `{"revision":0,"items":[{"text":"old store"}]}`},
		{"POST", "/branch", `{"entryId":"item000001"}`},
		{"POST", "/checkpoints/missing/restore", "{}"},
		{"POST", "/attention/permission/1", "{}"},
		{"POST", "/surfaces/one/answer", `{"action":"submit","version":"1"}`},
	} {
		t.Run("write"+tc.path, func(t *testing.T) {
			resp := request(tc.method, tc.path, tc.body, "v1:")
			if resp.Code != 409 || resp.Header().Get(errorCodeHeader) != codeSessionStoreChanged {
				t.Fatalf("stale request returned %d %q", resp.Code, resp.Header().Get(errorCodeHeader))
			}
		})
	}
	for _, h := range [][]string{nil, {valid}} {
		resp := request("GET", "/messages", "", h...)
		if resp.Code != 200 || !bytes.Contains(resp.Body.Bytes(), []byte("offline")) {
			t.Fatalf("legacy or valid request returned %d", resp.Code)
		}
	}
	scope, _, _, _, _ := s.historyReady("agent~same")
	if plan, err := s.registry.readPlan(scope); err != nil || plan.Revision != 0 || len(plan.Items) != 0 {
		t.Errorf("changed a different plan: %v %v", plan, err)
	}
	// Never resolve a stale cached row against a different provider.
	p.storageScope = ""
	if _, provider, _, _, _ := s.historyReady(scope.Key); provider != nil {
		t.Error("stale row still readable")
	}
	if got := request("GET", "", "", valid); got.Code == 204 {
		t.Error("lookup retained old store")
	}
}

func TestBranchRetainsSessionStoreAndWorkspace(t *testing.T) {
	for _, protocol := range []string{protocolPiRPC, protocolOMPACP} {
		t.Run(protocol, func(t *testing.T) {
			s, _ := storeFixture(t)
			root := t.TempDir()
			c := Config{ID: "agent", Protocol: protocol, Profile: t.TempDir(), SessionPath: root, storageScope: strings.Repeat("b", 64)}
			p := inactiveProvider(c)
			dir := t.TempDir()
			mux := agentState(t, s, p, "same", dir)
			s.sessionTreeRoutes(mux)
			base := "/api/sessions/agent~same"
			call := func(path, scope string) *httptest.ResponseRecorder {
				method, body := "GET", ""
				if path == "/branch" {
					method, body = "POST", `{"entryId":"item000001","title":"새 분기"}`
				}
				r := httptest.NewRequest(method, base+path, strings.NewReader(body))
				r.Header.Set("X-Ez-Session-Store", "v1:"+scope)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, r)
				return rec
			}
			file := filepath.Join(root, "same.jsonl")
			for _, tc := range []struct{ id, cwd string }{{"same", t.TempDir()}, {"other", dir}} {
				writeAgentFixture(t, file, tc.id, tc.cwd, 2, protocol == protocolOMPACP)
				for _, path := range []string{"/tree", "/branch"} {
					if rec := call(path, c.storageScope); rec.Code == 200 || strings.Contains(rec.Body.String(), "한글표식") {
						t.Errorf("other history %s returned %d", path, rec.Code)
					}
				}
			}
			writeAgentFixture(t, file, "same", dir, 2, protocol == protocolOMPACP)
			for _, path := range []string{"/tree", "/branch"} {
				if got := call(path, ""); got.Code != 409 {
					t.Errorf("stale %s returned %d", path, got.Code)
				}
			}
			if rec := call("/tree", c.storageScope); rec.Code != 200 || !strings.Contains(rec.Body.String(), "item000001") {
				t.Fatalf("valid tree %d %s", rec.Code, rec.Body.String())
			}
			row := s.sessions["agent~same"]
			row.ReadOnlyReview = true
			s.sessions[row.Key] = row
			if got := call("/branch", c.storageScope); got.Code != 409 {
				t.Errorf("read-only review branched: %d", got.Code)
			}
			row.ReadOnlyReview = false
			s.sessions[row.Key] = row
			if files, err := os.ReadDir(root); err != nil || len(files) != 1 {
				t.Errorf("unexpected branch files %d %v", len(files), err)
			}
			rec := call("/branch", c.storageScope)
			var answer struct{ Key string }
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &answer) != nil {
				t.Fatalf("valid branch: %d %s", rec.Code, rec.Body.String())
			}
			newRow := s.sessions[answer.Key]
			if newRow.storedKey() != c.storedKey(answer.Key) || newRow.storageProfile != c.storageKey() || newRow.ParentNative != "same" || newRow.Workspace != "w1" {
				t.Errorf("branch lost store: %+v", newRow)
			}
		})
	}
}

func TestCreateSessionInSelectedStore(t *testing.T) {
	if !slices.Contains(ReleaseContract().Provides, "session-store-requests-v1") {
		t.Fatal("missing session store request capability")
	}
	f := newScheduleFixture(t)
	create := f.s.createSessionRoute(t.Context())
	call := func(owner, extra string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(`{"provider":"native","project":"proj","workspace":"ws","agent":"build","model":"demo/demo","title":"new"`+extra+`}`))
		req.Header.Set("X-Ez-Session-Store", owner)
		w := httptest.NewRecorder()
		create(w, req)
		return w
	}
	reject := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != 409 || rec.Header().Get(errorCodeHeader) != codeSessionStoreChanged {
			t.Fatalf("unexpected refusal: %d %s", rec.Code, rec.Body)
		}
	}
	reject(call("invalid", ""))
	reject(call("v1:previous", ""))
	ok := call("v1:", "")
	var result struct {
		Key          string
		StorageScope *string
	}
	if ok.Code != 200 || json.Unmarshal(ok.Body.Bytes(), &result) != nil || result.StorageScope == nil || *result.StorageScope != "" || result.Key == "" {
		t.Fatalf("creation: %d %s", ok.Code, ok.Body)
	}
	reject(call("v1:", `,"reviewSource":"`+result.Key+`","reviewSourceStore":"old"`))
}

func TestLiveTimingsUseTheHistoryOwner(t *testing.T) {
	s := newState()
	p := inactiveProvider(Config{ID: "p", Protocol: protocolOpenCodeV2, storageScope: "new"})
	key := "p~ses_same"
	row := Session{Key: key, Native: "ses_same", Provider: p.ID, StorageScope: "new", Project: "proj", Workspace: "ws"}
	s.providers[p.ID] = p
	s.sessions[key] = row
	const start = 1765000000000
	s.nativeEvent(t.Context(), p, obj{"type": "session.execution.started", "created": float64(start), "data": obj{"sessionID": row.Native}})
	s.nativeEvent(t.Context(), p, obj{"type": "session.reasoning.delta", "created": float64(start + 150), "data": obj{"sessionID": row.Native, "assistantMessageID": "m", "delta": "think"}})
	s.nativeEvent(t.Context(), p, obj{"type": "session.text.delta", "created": float64(start + 450), "data": obj{"sessionID": row.Native, "assistantMessageID": "m", "delta": "answer"}})
	first := func(owner string) int64 {
		return s.attachLiveTimings(owner, []usageRecord{{Message: "m", Created: start, Completed: start + 1100}})[0].FirstTokenAt
	}
	if first(key) != 0 || first(row.storedKey()) != start+150 {
		t.Errorf("timing mixed across stores: %d %d", first(key), first(row.storedKey()))
	}
	s.detachSession(key)
	if first(row.storedKey()) != 0 {
		t.Error("detached store retained live timing")
	}
}

func TestOMPTreeResolvesOnlyScopedACPFile(t *testing.T) {
	s, _ := storeFixture(t)
	c := Config{ID: "omp", Protocol: protocolOMPACP, Profile: t.TempDir(), SessionPath: t.TempDir(), storageScope: "other"}
	p := inactiveProvider(c)
	dir := t.TempDir()
	mux := agentState(t, s, p, "public", dir)
	s.sessionTreeRoutes(mux)
	var store agentSessions
	if err := store.open(c, newSurfaceBroker(s)); err != nil {
		t.Fatal(err)
	}
	writeAgentFixture(t, filepath.Join(c.SessionPath, "public.jsonl"), "public", dir, 1, true)
	writeAgentFixture(t, filepath.Join(c.SessionPath, "actual.jsonl"), "actual", dir, 2, true)
	if err := store.saveSettings(t.Context(), agentSettings{id: "public", native: "actual", dir: dir, review: true}); err != nil {
		t.Fatal(err)
	}
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/sessions/omp~public/tree", nil)
		req.Header.Set("X-Ez-Session-Store", "v1:"+c.storageScope)
		mux.ServeHTTP(w, req)
		return w
	}
	if w := get(); w.Code != 200 || !strings.Contains(w.Body.String(), "item000001") {
		t.Fatalf("did not resolve ACP session: %d %s", w.Code, w.Body)
	}
	if _, err := s.registry.db.Exec("UPDATE agent_session_settings SET directory=?", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Code != 409 || strings.Contains(w.Body.String(), "item000000") {
		t.Fatalf("wrong workspace: %d %s", w.Code, w.Body)
	}
}

func TestBranchRejectsBrokenOrCircularHistory(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "a.jsonl")
	for _, parent := range []string{"missing", "cycle"} {
		writeAgentFixture(t, file, "a", dir, 2, false)
		f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		err = json.NewEncoder(f).Encode(obj{"type": "message", "id": "cycle", "parentId": parent})
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := branchJSONLSession(file, "a", dir, "cycle", "", ""); err == nil {
			t.Errorf("accepted %s history", parent)
		}
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 1 {
		t.Fatalf("wrote unexpected files: %v %v", files, err)
	}
}
