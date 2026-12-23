package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func runningTool(name, message, call string, at int64) *sessionExecution {
	return &sessionExecution{tracker: executionTracker{rows: []executionEntry{{ExecutionItem: ExecutionItem{
		ID: "tool:" + message + ":" + call, Kind: "tool", Status: "running", Title: name, Message: message, Part: call, Observed: at}}}}}
}

// runningCode is a session whose execute call reported what it runs, as
// OpenCode 2.2.5, 2.4.3 and 2.6.7 report it.
func runningCode(t *testing.T, calls string, at int64) *sessionExecution {
	t.Helper()
	record := runningTool("execute", "m3", "c3", at)
	var data obj
	if err := json.Unmarshal([]byte(`{"assistantMessageID":"m3","id":"c3","metadata":{"toolCalls":`+calls+`}}`), &data); err != nil {
		t.Fatal(err)
	}
	record.tracker.apply(&Provider{}, Session{}, "session.tool.progress", data, obj{})
	return record
}

func TestGlobalRequestsGoToTheSessionThatCausedThem(t *testing.T) {
	const server = "my tools"
	for _, tc := range []struct {
		name    string
		running []string
		hidden  int
		calls   map[string]*sessionExecution
		want    AttentionRequest
	}{
		// The flat name could be tool "tools_ask" of a server "my" as well.
		{"a session calling a tool named like the server's", []string{"a", "b"}, 0,
			map[string]*sessionExecution{"a": runningTool("bash", "m0", "c0", 50), "b": runningTool("my_tools_ask", "m1", "c1", 10)},
			AttentionRequest{Native: "b", Message: "m1", Call: "c1", Unsure: true}},
		{"the only session calls such a tool", []string{"b"}, 0,
			map[string]*sessionExecution{"b": runningTool("my_tools_ask", "m1", "c1", 10)},
			AttentionRequest{Native: "b", Message: "m1", Call: "c1"}},
		{"two sessions call it", []string{"a", "b"}, 0,
			map[string]*sessionExecution{"a": runningTool("my_tools_ask", "m1", "c1", 10), "b": runningTool("my_tools_ask", "m2", "c2", 20)},
			AttentionRequest{Native: "b", Message: "m2", Call: "c2", Unsure: true}},
		{"the server's tool runs inside execute", []string{"a", "b"}, 0,
			map[string]*sessionExecution{"a": runningCode(t, `[{"tool":"my_tools.ask","status":"completed"},{"tool":"search","status":"running"}]`, 50),
				"b": runningCode(t, `[{"tool":"my_tools.ask","status":"running"}]`, 10)},
			AttentionRequest{Native: "b", Message: "m3", Call: "c3"}},
		{"a session ez-code does not show runs beside it", []string{"b"}, 1,
			map[string]*sessionExecution{"b": runningCode(t, `[{"tool":"my_tools.ask","status":"running"}]`, 10)},
			AttentionRequest{Native: "b", Message: "m3", Call: "c3", Unsure: true}},
		{"the only running session", []string{"a"}, 0, nil, AttentionRequest{Native: "a"}},
		{"the only one shown", []string{"a"}, 1, nil, AttentionRequest{Native: "a", Unsure: true}},
		{"several running sessions", []string{"a", "b"}, 0, nil, AttentionRequest{Native: "a", Unsure: true}},
		{"no running session", nil, 0, nil, AttentionRequest{Native: globalSession}},
		{"only one that is not shown", nil, 1, nil, AttentionRequest{Native: globalSession}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newState()
			p := &Provider{Config: Config{ID: "p"}, workspaceID: "w"}
			for id, updated := range map[string]int64{"a": 9, "b": 3} {
				s.sessions["p~"+id] = Session{Key: "p~" + id, Provider: "p", Native: id, Workspace: "w", Updated: updated}
				if record := tc.calls[id]; record != nil {
					s.executions["p~"+id] = record
				}
			}
			requests := []AttentionRequest{{ID: "frm_1", Kind: "form", Native: globalSession, Server: server}, {ID: "frm_2", Kind: "form", Native: "b"}}
			s.placeGlobalRequests(p, requests, tc.running, tc.hidden)
			got := requests[0]
			if got.Native != tc.want.Native || got.Message != tc.want.Message || got.Call != tc.want.Call || got.Unsure != tc.want.Unsure || got.address() != globalSession {
				t.Fatalf("placed as %+v, want %+v", got, tc.want)
			}
			if requests[1].Native != "b" || requests[1].address() != "b" {
				t.Fatalf("a request with its own session moved: %+v", requests[1])
			}
		})
	}
}

func TestGuessedGlobalRequestMovesOnceItsSessionIsKnown(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "p"}, workspaceID: "w"}
	for id, updated := range map[string]int64{"a": 9, "b": 3} {
		s.sessions["p~"+id] = Session{Key: "p~" + id, Provider: "p", Native: id, Workspace: "w", Updated: updated}
	}
	place := func() AttentionRequest {
		requests := []AttentionRequest{{ID: "frm_1", Kind: "form", Native: globalSession, Server: "my tools"}}
		s.placeGlobalRequests(p, requests, []string{"a", "b"}, 0)
		return requests[0]
	}
	guess := place()
	if guess.Native != "a" || !guess.Unsure {
		t.Fatalf("guess = %+v", guess)
	}
	entry := &inboxEntry{AttentionRequest: guess, Provider: "p", Workspace: "w", Status: "pending"}
	s.inbox[attentionKey{"p~a", "form", "frm_1"}] = entry
	s.sessions["p~b"] = Session{Key: "p~b", Provider: "p", Native: "b", Workspace: "w", Updated: 99}
	if again := place(); again.Native != "a" || !again.Unsure {
		t.Fatalf("another guess moved it: %+v", again)
	}
	s.executions["p~b"] = runningCode(t, `[{"tool":"my_tools.ask","status":"running"}]`, 10)
	entry.Status = "sending"
	if answering := place(); answering.Native != "a" {
		t.Fatalf("moved while its answer was on the way: %+v", answering)
	}
	entry.Status = "pending"
	if known := place(); known.Native != "b" || known.Unsure || known.Call != "c3" || known.address() != globalSession {
		t.Fatalf("known = %+v", known)
	}
}

// What OpenCode 2.4.3, 2.6.3 and 2.6.7 answer while an MCP tool waits for input.
const globalForm = `{"id":"frm_2a27","sessionID":"global","title":"probe is requesting input","metadata":{"kind":"mcp-elicitation","server":"probe","message":"Which environment?"},"fields":[{"key":"env","title":"Environment","required":true,"type":"string"}]}`

func TestGlobalRequestIsShownAndAnswered(t *testing.T) {
	s := newState()
	reg, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	s.registry = reg
	project := projects[0]
	ws := project.Workspaces[0]
	s.projects[project.ID] = project
	var mu sync.Mutex
	active := obj{"ses_a": obj{"type": "busy"}}
	forms := []json.RawMessage{json.RawMessage(globalForm)}
	var answered string
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		session := func(id string) obj {
			return obj{"id": id, "title": id, "location": obj{"directory": ws.Directory}, "time": obj{"created": 1, "updated": 2}}
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/session":
			writeJSON(w, obj{"data": []obj{session("ses_a"), session("ses_b")}, "cursor": obj{}})
		case "GET /api/session/active":
			writeJSON(w, obj{"data": active})
		case "GET /api/session/ses_a":
			writeJSON(w, obj{"data": session("ses_a")})
		case "GET /api/permission/request":
			writeJSON(w, obj{"data": []obj{}})
		case "GET /api/form":
			writeJSON(w, obj{"data": forms})
		case "POST /api/session/global/form/frm_2a27/reply":
			// Without the folder Native looks in its own and answers this.
			if r.URL.Query().Get("location[directory]") != ws.Directory {
				w.WriteHeader(http.StatusNotFound)
				writeJSON(w, obj{"_tag": "FormNotFoundError", "id": "frm_2a27"})
				return
			}
			var body bytes.Buffer
			_, _ = body.ReadFrom(r.Body)
			answered, forms = body.String(), nil
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Native call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer native.Close()
	p := &Provider{Config: Config{ID: "p", Protocol: "v2", Profile: t.TempDir()}, epoch: "gen", address: native.URL, client: native.Client(), refreshRequests: make(chan *Provider, 1)}
	s.providers["p"] = p
	s.controls = map[string]*providerControl{"p": {config: p.Config, lifecycle: "running"}}
	s.health["p"] = Health{Process: true, API: true, Stream: true}
	scope := p.inWorkspace(project.ID, ws)
	refresh := func() {
		t.Helper()
		if err := s.refreshScope(t.Context(), scope, false); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	entry := s.inbox[attentionKey{"p~ses_a", "form", "frm_2a27"}]
	if entry == nil || entry.Title != "MCP 서버 ‘probe’의 입력 요청" || entry.Prompt != "Which environment?" || entry.Unsure || !slices.Equal(entry.Decisions, []string{"answer", "reject"}) {
		t.Fatalf("inbox = %+v", s.inbox)
	}
	if row := s.sessions["p~ses_a"]; row.Attention.Questions != 1 || s.sessions["p~ses_b"].Attention.Questions != 0 {
		t.Fatalf("counted at the wrong session: %+v", s.sessions)
	}
	// A second session starts. The request stays where it was shown.
	mu.Lock()
	active["ses_b"] = obj{"type": "busy"}
	mu.Unlock()
	refresh()
	if again := s.inbox[attentionKey{"p~ses_a", "form", "frm_2a27"}]; len(s.inbox) != 1 || again == nil || again.Unsure {
		t.Fatalf("the request moved: %+v", s.inbox)
	}
	mux := http.NewServeMux()
	s.attentionRoutes(mux, context.Background())
	body, _ := json.Marshal(obj{"epoch": "gen", "version": entry.Version, "action": "answer", "answers": obj{"env": "staging"}})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/sessions/p~ses_a/attention/form/frm_2a27", bytes.NewReader(body)))
	mu.Lock()
	got := answered
	mu.Unlock()
	if w.Code != http.StatusNoContent || got != `{"answer":{"env":"staging"}}` {
		t.Fatalf("answer: %d %s, Native got %q", w.Code, w.Body, got)
	}
	refresh()
	if len(s.inbox) != 0 {
		t.Fatalf("answered request is still shown: %+v", s.inbox)
	}
}

// "global" says nothing about a folder: a request that names it is sent when
// it also names a folder whose config is accepted.
func TestAGlobalRequestIsSentForAnAcceptedFolderOnly(t *testing.T) {
	f := newTrustFixture(t)
	root := t.TempDir()
	trusted := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "yes")), "trust": true}))
	asked := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "no"))}))
	reply := func(directory string) error {
		path := "/api/session/global/form/frm_1/reply"
		if directory != "" {
			path += "?location%5Bdirectory%5D=" + url.QueryEscape(directory)
		}
		f.native.forget()
		_, err := f.reads.call(t.Context(), http.MethodPost, path, obj{"answer": obj{}})
		return err
	}
	if err := reply(trusted.Directory); errors.Is(err, errConfigUntrusted) || len(f.native.sent("POST /api/session/global/form/frm_1/reply")) != 1 {
		t.Fatalf("accepted folder: %v", err)
	}
	if err := reply(asked.Directory); !errors.Is(err, errConfigUntrusted) || errors.Is(err, errSessionUnknown) || len(f.native.sent("")) != 0 {
		t.Fatalf("folder without the answer: %v", err)
	}
	if err := reply(""); err != errSessionUnknown || len(f.native.sent("")) != 0 {
		t.Fatalf("no folder: %v", err)
	}
}

// A request that belongs to no session still keeps its Project registered.
func TestUnplacedGlobalRequestBlocksUnregistering(t *testing.T) {
	s := newState()
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := any([]obj{})
		switch r.URL.Path {
		case "/api/session/active":
			data = obj{}
		case "/api/form":
			data = []json.RawMessage{json.RawMessage(globalForm)}
		}
		writeJSON(w, obj{"data": data, "cursor": obj{}})
	}))
	defer native.Close()
	p := &Provider{Config: Config{ID: "p", Protocol: "v2"}, address: native.URL, client: native.Client()}
	err := s.refreshScope(t.Context(), p.inWorkspace("one", Workspace{ID: "w", Directory: t.TempDir()}), true)
	if err == nil || err.Error() != "어느 세션의 것인지 알 수 없는 입력 요청이 남아 있습니다." {
		t.Fatalf("err = %v", err)
	}
}
