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

	"ez-code/internal/acp"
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
					a := newACPAdapter(ompCLI, cfg)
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
	if err := a.beginTurn(ctx, sid, sid, dir, "", "msg_one", "repeat", nil); err != nil {
		t.Fatal(err)
	}
	a.step(sid, "msg_one", "stream_1", "")
	a.step(sid, "msg_one", "stream_2", "")
	if err := a.beginTurn(ctx, sid, sid, dir, "", "msg_two", "repeat", nil); err != nil {
		t.Fatal(err)
	}
	a.step(sid, "msg_two", "stream_3", "")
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

// A response that failed and was retried leaves a streamed message without a
// stored one. Matching by order then gives its entry to the wrong ID, until
// the adapter reads which entry the later message really is.
func TestAgentMessageLinkReadFromTheFileReplacesOneMatchedByOrder(t *testing.T) {
	s, _ := storeFixture(t)
	for name, a := range map[string]*agentSessions{"registry": new(agentSessions), "standalone": new(agentSessions)} {
		t.Run(name, func(t *testing.T) {
			if name == "registry" {
				if err := a.open(Config{ID: "agent", SessionPath: t.TempDir()}, s.surfaces); err != nil {
					t.Fatal(err)
				}
			}
			ctx := context.Background()
			if err := a.recordLink(ctx, "one", agentMessageLink{public: "msg_one", digest: handoffDigest("go")}); err != nil {
				t.Fatal(err)
			}
			a.step("one", "msg_one", "dropped", "")
			history := func() []obj {
				return []obj{{"id": "u1", "type": "user", "text": "go"}, {"id": "a1", "type": "assistant"}, {"id": "a2", "type": "assistant"}}
			}
			ids := func() (out []any) {
				items := history()
				if err := a.resolveLinks(ctx, "one", items); err != nil {
					t.Fatal(err)
				}
				for _, item := range items {
					out = append(out, item["id"])
				}
				return out
			}
			ids()
			a.step("one", "msg_one", "kept", "")
			a.step("one", "msg_one", "kept", "a1")
			a.step("one", "msg_one", "next", "a2")
			if got := ids(); !slices.Equal(got, []any{"msg_one", "kept", "next"}) {
				t.Fatalf("history = %v", got)
			}
		})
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
	if hits, _, err := s.searchIndex.search(ctx, "Hello", 10, scope); err != nil || len(hits) != 1 || hits[0].Session != key {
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
	if _, err := scoped.sendPrompt(ctx, sid, "Say hi again", agent, "mock/mock-llm", "msg_resume", agentTestDocuments()...); err != nil {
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
				if err != nil || len(hist) != 4 || hist[3].ID != id || hist[2].ID != "msg_resume" || hist[2].Text != "Say hi again" || len(hist[2].Parts) != 3 || hist[1].ID != previous || hist[0].ID != "msg_fixture" {
					t.Fatalf("resumed history changed: %+v %v", hist, err)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestPiReservedHistoryPathDoesNotHideLostOrCorruptFiles(t *testing.T) {
	dir, file := t.TempDir(), filepath.Join(t.TempDir(), "new.jsonl")
	a := &piRPCAdapter{sessions: map[string]*piSessionState{
		"new": {ID: "new", Directory: dir, FilePath: file, filePending: true},
	}}
	a.buildRoutes()
	get := func(status, count int) {
		t.Helper()
		rec := httptest.NewRecorder()
		a.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/session/new/message?order=desc", nil))
		if rec.Code != status {
			t.Fatalf("history status %d, want %d: %s", rec.Code, status, rec.Body)
		}
		if status == http.StatusOK {
			var page obj
			if json.Unmarshal(rec.Body.Bytes(), &page) != nil || object(page["cursor"]) == nil || rows(page["data"]) == nil || len(rows(page["data"])) != count {
				t.Fatalf("invalid history page: %s", rec.Body)
			}
		}
	}
	get(http.StatusOK, 0)
	if err := os.WriteFile(file, []byte("invalid JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	get(http.StatusBadGateway, 0)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	get(http.StatusBadGateway, 0)
	writeAgentFixture(t, file, "other", dir, 2, false)
	get(http.StatusBadGateway, 0)
	writeAgentFixture(t, file, "new", dir, 2, false)
	get(http.StatusOK, 2)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	get(http.StatusBadGateway, 0)
}

func TestMultiPageAgentHistoryNeverReusesAnotherOwnerOrMutation(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "long.jsonl")
	writeAgentFixture(t, file, "long", dir, 240, true)
	var a agentSessions
	one, err := a.readHistory("long", dir, file)
	if err != nil || len(one) != 240 || a.history.Load() == nil {
		t.Fatalf("first read: %v", err)
	}
	hit := a.history.Load()
	// A filtered page changes order in place. A receipt changes the public
	// ID. Neither may change the Native snapshot read for the next request.
	linkAgentMessages(one, []agentMessageLink{{public: "public", digest: handoffDigest("한글표식 0")}})
	if one[0]["id"] != "public" {
		t.Fatal("fixture not linked")
	}
	writeAgentHistory(httptest.NewRecorder(), httptest.NewRequest("GET", "/?order=desc&type=user&limit=1", nil), one)
	two, err := a.readHistory("long", dir, file)
	if err != nil || two[0]["id"] != "item000000" || two[1]["type"] != "assistant" || hit != a.history.Load() {
		t.Fatalf("history mutated: %v", err)
	}
	if _, err := a.readHistory("long", t.TempDir(), file); err == nil {
		t.Fatal("unrelated workspace hit cache")
	}
	if _, err := a.readHistory("other", dir, file); err == nil {
		t.Fatal("unrelated session hit cache")
	}
	original := hit.info.ModTime()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(file, []byte(strings.Replace(string(b), "한글표식 0", "변경표식 0", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, original, original); err != nil {
		t.Fatal(err)
	}
	three, err := a.readHistory("long", dir, file)
	if err != nil || projectMessageText(three[0]) != "변경표식 0" {
		t.Fatalf("same-size edit hidden: %v", err)
	}
	next := file + ".new"
	writeAgentFixture(t, next, "long", dir, 240, true)
	if err := os.Chtimes(next, original, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, file); err != nil {
		t.Fatal(err)
	}
	four, err := a.readHistory("long", dir, file)
	if err != nil || projectMessageText(four[0]) != "한글표식 0" {
		t.Fatalf("file replacement hidden: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := a.readHistory("long", dir, file); !os.IsNotExist(err) {
		t.Fatal("deleted file hit cache")
	}
}

func TestAgentHistoryToolMetadataIsPrivateToEachReader(t *testing.T) {
	a := &acpAdapter{sessions: map[string]*acpSession{"x": {}}}
	a.recordToolMeta("x", &acp.Update{ToolCall: acp.ToolCall{ID: "call1", Meta: obj{"intent": "read"}, Locations: []acp.Location{{Path: "a.go", Line: 3}}}})
	a.recordToolMeta("x", &acp.Update{ToolCall: acp.ToolCall{ID: "call2", Meta: obj{"intent": "write"}}})
	parts := []any{obj{"type": "tool", "id": "call1", "state": obj{"metadata": obj{"tag": "prior"}}}, obj{"type": "tool", "id": "call2", "state": obj{}}}
	native := obj{"content": parts}
	done := make(chan []obj, 8)
	for range 8 {
		go func() {
			msgs := []obj{native}
			a.enrichMessagesWithToolMeta("x", msgs)
			done <- msgs
		}()
	}
	for range 8 {
		msgs := <-done
		enriched := rows(msgs[0]["content"])
		first := object(object(object(enriched[0])["state"])["metadata"])
		second := object(object(object(enriched[1])["state"])["metadata"])
		if first["intent"] != "read" || len(first["locations"].([]obj)) != 1 || first["tag"] != "prior" || second["intent"] != "write" {
			t.Fatalf("missing metadata: %v", msgs)
		}
	}
	if object(object(object(parts[0])["state"])["metadata"])["intent"] != nil || object(object(parts[1])["state"])["metadata"] != nil {
		t.Fatal("mutated a shared session")
	}
}
