package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Synthetic entries with the title preamble of OMP 19.8.0 and the message
// shape of Pi 1.10.0. No user profile, event log or network is needed.
func writeAgentFixture(t testing.TB, file, sid, cwd string, n int, omp bool) {
	t.Helper()
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	write := func(o obj) {
		if err := enc.Encode(o); err != nil {
			t.Fatal(err)
		}
	}
	if omp {
		write(obj{"type": "title", "v": 1, "title": "OMP 대화", "pad": " "})
	}
	const start = 1797644400000
	write(obj{"type": "session", "version": 3, "id": sid, "cwd": cwd, "timestamp": start})
	var previous any
	for i := range n {
		id := fmt.Sprintf("item%06d", i)
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msg := obj{"role": role, "content": []obj{{"type": "text", "text": fmt.Sprintf("한글표식 %d", i)}}, "timestamp": start + i}
		if role == "assistant" {
			msg["provider"], msg["model"], msg["stopReason"] = "demo", "local", "stop"
			msg["usage"] = obj{"input": 20, "output": 5, "totalTokens": 25}
		}
		write(obj{"type": "message", "id": id, "timestamp": start + i, "parentId": previous, "message": msg})
		previous = id
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func agentState(t *testing.T, s *State, p *Provider, sid, dir string) *http.ServeMux {
	t.Helper()
	if err := s.initImports(); err != nil {
		t.Fatal(err)
	}
	var err error
	if s.searchIndex, err = initMessageSearchIndex(s.registry.db); err != nil {
		t.Fatal(err)
	}
	ws := Workspace{ID: "w1", Directory: dir}
	key := p.ID + "~" + sid
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true, Stream: true}
	s.projects["p1"] = Project{ID: "p1", Name: "one", Workspaces: []Workspace{ws}}
	s.sessions[key] = Session{Key: key, Native: sid, Provider: p.ID, Project: "p1", Workspace: ws.ID, Title: "fixture", StorageScope: p.storageScope}
	mux := http.NewServeMux()
	s.historyRoutes(mux)
	s.exportRoutes(mux)
	return mux
}

func agentExport(t *testing.T, mux *http.ServeMux, key string) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sessions/"+key+"/export?format=json", nil))
	var out struct {
		Messages  []Message
		Truncated bool
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Truncated {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	var ids []string
	for _, m := range out.Messages {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestAgentHistoryAndExportByNativeID(t *testing.T) {
	for _, protocol := range []string{protocolPiRPC, protocolOMPACP} {
		for _, n := range []int{0, 2, 60, 101, 240} {
			t.Run(fmt.Sprintf("%s/%d", protocol, n), func(t *testing.T) {
				s, _ := storeFixture(t)
				cfg := Config{ID: "provider", Protocol: protocol, Profile: t.TempDir(), SessionPath: t.TempDir()}
				const sid = "conversation"
				const key = "provider~conversation"
				work := t.TempDir()
				file := filepath.Join(cfg.SessionPath, sid+".jsonl")
				seed := func(n int) { writeAgentFixture(t, file, sid, work, n, protocol == protocolOMPACP) }
				seed(n)
				var handler http.Handler
				if protocol == protocolPiRPC {
					a := &piRPCAdapter{cfg: cfg, sessions: map[string]*piSessionState{}}
					if err := a.store.open(cfg, s.surfaces); err != nil {
						t.Fatal(err)
					}
					a.buildRoutes()
					handler = a.mux
				} else {
					a := &ompACPAdapter{cfg: cfg, sessions: map[string]*ompSessionState{}}
					if err := a.store.open(cfg, s.surfaces); err != nil {
						t.Fatal(err)
					}
					a.buildRoutes()
					handler = a.mux
				}
				p := inactiveProvider(cfg)
				p.address = "http://test"
				p.client = &http.Client{Transport: &inProcessTransport{handler: handler}}
				mux := agentState(t, s, p, sid, work)
				var got, want []string
				for i := range n {
					want = append(want, fmt.Sprintf("item%06d", i))
				}
				cursor, first := "", ""
				for step := 0; ; step++ {
					if step > 4 {
						t.Fatal("page loop")
					}
					rec := historyTestGET(mux, key, "?limit=60&timeline=1&cursor="+url.QueryEscape(cursor))
					var page historyTestPage
					if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Messages) != min(60, n-step*60) {
						t.Fatalf("page %d: status %d, %d messages", step, rec.Code, len(page.Messages))
					}
					ids := []string{}
					for _, m := range page.Messages {
						ids = append(ids, m.ID)
					}
					got = append(ids, got...)
					cursor = page.Older
					if cursor == "" {
						break
					}
					if step == 0 {
						first = cursor
					}
				}
				if !slices.Equal(got, want) || !slices.Equal(agentExport(t, mux, key), want) {
					t.Fatal("lost, reordered or duplicated messages")
				}
				if n > 0 {
					if code := historyTestGET(mux, key, "/item000000").Code; code != 200 {
						t.Fatalf("message: %d", code)
					}
					if code := historyTestGET(mux, key, "/absent").Code; code != 404 {
						t.Fatalf("missing message: %d", code)
					}
				}
				checkAgentUsage(t, s, key, n/2*25)
				if n == 101 {
					seed(105)
					suffix := "?cursor=" + url.QueryEscape(first)
					rec := historyTestGET(mux, key, suffix)
					var page historyTestPage
					if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Messages) != 41 || page.Messages[40].ID != "item000040" {
						t.Fatal("new appends shifted older history")
					}
					seed(20)
					if rec = historyTestGET(mux, key, suffix); rec.Code != 409 {
						t.Fatalf("removed anchor: %d", rec.Code)
					}
					if err := os.WriteFile(file, []byte("broken\n"), 0600); err != nil {
						t.Fatal(err)
					}
					if rec = historyTestGET(mux, key, ""); rec.Code != 502 {
						t.Fatalf("unreadable history marked as complete: %d", rec.Code)
					}
				}
			})
		}
	}
}

func TestAgentSummaryCacheInvalidatesChangedReplacedAndGoneFiles(t *testing.T) {
	a := new(agentSessions)
	root, dir := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "first.jsonl")
	load := func(want string) {
		t.Helper()
		rows, err := a.list(root, dir)
		if err != nil || len(rows) != 1 || rows[0].ID != want {
			t.Fatalf("list: %+v %v", rows, err)
		}
	}
	writeAgentFixture(t, file, "first", dir, 2, true)
	load("first")
	cached := a.summaries[file]
	load("first")
	if cached.info != a.summaries[file].info {
		t.Fatal("re-read unchanged file")
	}
	writeAgentFixture(t, file, "newer", dir, 4, true)
	load("newer")
	old := a.summaries[file].info
	replacement := filepath.Join(root, "next")
	writeAgentFixture(t, replacement, "third", dir, 4, true)
	if err := os.Chtimes(replacement, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, file); err != nil {
		t.Fatal(err)
	}
	load("third")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if rows, err := a.list(root, dir); err != nil || len(rows) != 0 || len(a.summaries) != 0 {
		t.Fatalf("stale summary: %v %v", rows, err)
	}
}

func TestAgentMessageLinksSurviveRestartsAndRespectScope(t *testing.T) {
	s, _ := storeFixture(t)
	cfg := Config{ID: "agent", SessionPath: t.TempDir(), storageScope: "first"}
	dir := t.TempDir()
	open := func() *agentSessions {
		a := new(agentSessions)
		if err := a.open(cfg, s.surfaces); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := open()
	ctx := context.Background()
	const sid = "same"
	if err := a.beginTurn(ctx, sid, sid, dir, "", "msg_one", "repeat"); err != nil {
		t.Fatal(err)
	}
	a.step(sid, "msg_one", "stream_1")
	a.step(sid, "msg_one", "stream_2")
	if err := a.beginTurn(ctx, sid, sid, dir, "", "msg_two", "repeat"); err != nil {
		t.Fatal(err)
	}
	a.step(sid, "msg_two", "stream_3")
	history := func() []obj {
		return []obj{
			{"type": "user", "text": "repeat", "id": "u1"},
			{"type": "assistant", "id": "a1"},
			{"type": "assistant", "id": "a2"},
			{"type": "user", "text": "repeat", "id": "u2"},
			{"type": "assistant", "id": "a3"},
		}
	}
	for range 2 {
		a = open()
		items := history()
		if err := a.resolveLinks(ctx, sid, items); err != nil {
			t.Fatal(err)
		}
		for i, id := range []string{"msg_one", "stream_1", "stream_2", "msg_two", "stream_3"} {
			if items[i]["id"] != id || items[i]["nativeID"] != history()[i]["id"] {
				t.Fatalf("%d: %+v", i, items)
			}
		}
	}
	// A later branch can contain the same text but a different identity.
	items := history()[3:]
	if err := a.resolveLinks(ctx, sid, items); err != nil || items[0]["id"] != "msg_two" {
		t.Fatalf("wrong turn after branch: %v %v", items, err)
	}
	cfg.storageScope = "second"
	items = history()
	if err := open().resolveLinks(ctx, sid, items); err != nil || items[0]["id"] != "u1" {
		t.Fatal("another store inherited aliases")
	}
}

func TestHistoryReadFailuresBackOffUntilTheSessionChanges(t *testing.T) {
	n := 0
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) { n++; http.Error(w, "unavailable", http.StatusBadGateway) })
	visits := map[string]indexVisit{}
	key := "provider~ses_one"
	try := func() { s.indexSessionPage(context.Background(), key, indexProgress{}, visits) }
	try()
	try()
	if n != 1 || visits[key].failures != 1 {
		t.Fatalf("repeated reads: %d", n)
	}
	row := s.sessions[key]
	row.Updated++
	s.sessions[key] = row
	try()
	if n != 2 || visits[key].failures != 1 {
		t.Fatal("new turn did not reset backoff")
	}
	v := visits[key]
	now := time.Now()
	for range 24 {
		v.failed(now)
	}
	if v.retryAt.Sub(now) != 10*time.Minute {
		t.Fatalf("unbounded backoff: %v", v)
	}
}

func checkLiveAgentHistory(t *testing.T, s *State, p *Provider, dir, sid, stream string) {
	t.Helper()
	key := p.ID + "~" + sid
	mux := agentState(t, s, p, sid, dir)
	ctx := context.Background()
	newest, older, err := p.historyPage(ctx, sid, historyCursor{}, 1, true)
	if err != nil || len(newest) != 1 || newest[0].ID != stream || stream == "" || older.Native == "" {
		t.Fatalf("newest page: %+v %v", newest, err)
	}
	user, end, err := p.historyPage(ctx, sid, older, 1, true)
	if err != nil || len(user) != 1 || user[0].ID != "msg_fixture" || end.Native != "" {
		t.Fatalf("oldest page: %+v %v", user, err)
	}
	if rec := historyTestGET(mux, key, "/msg_fixture"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Say hi") {
		t.Fatalf("single message: %d %s", rec.Code, rec.Body)
	}
	if ids := agentExport(t, mux, key); !slices.Equal(ids, []string{"msg_fixture", stream}) {
		t.Fatalf("export %q", ids)
	}
	if !s.indexSessionPage(ctx, key, indexProgress{}, map[string]indexVisit{}) {
		t.Fatal("not indexed")
	}
	scope := map[string]string{key: searchOwner(s.sessions[key], dir, p.storageKey())}
	if hits, err := s.searchIndex.search(ctx, "Hello", 10, scope); err != nil || len(hits) != 1 || hits[0].Session != key {
		t.Fatalf("search: %v %v", hits, err)
	}
}

func checkAgentUsage(t *testing.T, s *State, key string, want int) {
	t.Helper()
	ctx := context.Background()
	ledger, err := initUsageLedger(s.registry.db)
	if err != nil {
		t.Fatal(err)
	}
	ledger.ctx = ctx
	s.usage = ledger
	defer func() { s.usage = nil }()
	for i := 0; i < 5; i++ {
		progress, err := ledger.loadProgress(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if progress[key].Complete {
			break
		}
		if ok, err := s.ingestUsagePage(ctx, key, progress[key]); !ok || err != nil {
			t.Fatalf("failed usage page %d: %v", i, err)
		}
	}
	progress, err := ledger.loadProgress(ctx)
	if err != nil || !progress[key].Complete {
		t.Fatalf("incomplete coverage: %v", err)
	}
	// Re-reading the latest page must not count it twice.
	if _, err = s.ingestUsageHead(ctx, key); err != nil {
		t.Fatal(err)
	}
	var total int
	if err = s.registry.db.QueryRow("SELECT coalesce(sum(input+output),0) FROM usage_ledger WHERE session=?", key).Scan(&total); err != nil || total != want {
		t.Fatalf("got %d, want %d tokens: %v", total, want, err)
	}
}

func TestAgentLinksDoNotClaimEarlierMessagesOrAnotherTurn(t *testing.T) {
	items := []obj{{"type": "user", "id": "u0", "text": "repeat"}, {"type": "assistant", "id": "anchor"}, {"type": "user", "id": "u1", "text": "repeat"}, {"type": "user", "id": "u2", "text": "different"}, {"type": "assistant", "id": "a2"}}
	links := []agentMessageLink{
		{public: "orphan", after: "deleted", digest: handoffDigest("repeat")},
		{public: "user", after: "anchor", digest: handoffDigest("repeat")},
		{public: "step", turn: "user"},
		{public: "bad", after: "u1", digest: handoffDigest("mismatch")},
	}
	added := linkAgentMessages(items, links)
	if len(added) != 1 || added[0].native != "u1" || items[0]["id"] != "u0" || items[4]["id"] != "a2" {
		t.Fatalf("wrong identity association: %+v", added)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetPathValue("msgID", "u1")
	w := httptest.NewRecorder()
	serveAgentHistory(w, req, items, nil)
	var body struct{ Data struct{ ID string } }
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Data.ID != "user" {
		t.Fatalf("native ID did not resolve: %s", w.Body)
	}
}

func TestAgentRetryNeverStealsAnEstablishedID(t *testing.T) {
	for _, bound := range []string{"", "u"} {
		items := []obj{{"type": "user", "id": "u", "text": "retry", "time": obj{"created": float64(4100)}}, {"type": "assistant", "id": "a"}}
		links := []agentMessageLink{
			{public: "old", sent: 1000, digest: handoffDigest("retry")},
			{public: "current", sent: 4000, digest: handoffDigest("retry"), native: bound},
			{public: "reply", turn: "current"},
		}
		linkAgentMessages(items, links)
		if items[0]["id"] != "current" || items[1]["id"] != "reply" {
			t.Fatalf("wrong retry identity (bound=%q): %+v", bound, items)
		}
	}
}

func checkResumedAgentTurn(t *testing.T, ctx context.Context, p *Provider, dir, sid, previous string) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan obj, 32)
	ready := make(chan struct{})
	go func() {
		_ = p.subscribe(ctx, func() { close(ready) }, func(e obj) {
			select {
			case events <- e:
			case <-ctx.Done():
			}
		}, nil)
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	scoped := p.inWorkspace("p1", Workspace{ID: "w1", Directory: dir})
	agent := "build"
	if p.Protocol == protocolOMPACP {
		agent = "default"
	}
	if _, err := scoped.sendPrompt(ctx, sid, "Say hi again", agent, "mock/mock-llm", "msg_resume"); err != nil {
		t.Fatal(err)
	}
	var id string
	var text strings.Builder
	for {
		select {
		case e := <-events:
			switch str(e["type"]) {
			case "session.text.delta":
				data := object(e["data"])
				got := str(data["assistantMessageID"])
				if got == "" || got == previous || id != "" && id != got {
					t.Fatalf("history replayed as new turn: %q %q", id, got)
				}
				id = got
				text.WriteString(str(data["delta"]))
			case "session.execution.failed":
				t.Fatal("resume failed")
			case "session.execution.succeeded":
				if text.String() != "Hello from mock LLM!" {
					t.Fatalf("unexpected text after reload: %q", text.String())
				}
				hist, _, err := scoped.historyPage(ctx, sid, historyCursor{}, 4, true)
				if err != nil || len(hist) != 4 || hist[3].ID != id || hist[2].ID != "msg_resume" || hist[1].ID != previous || hist[0].ID != "msg_fixture" {
					t.Fatalf("resumed history changed: %+v %v", hist, err)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
