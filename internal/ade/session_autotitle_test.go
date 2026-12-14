package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf16"
)

func TestFirstPromptTitleFollowsTheWebClientRule(t *testing.T) {
	korean := strings.Repeat("가나다라마", 20)
	for _, tc := range []struct{ name, prompt, want string }{
		{"short prompts are kept", "로그인 버그를 고쳐줘", "로그인 버그를 고쳐줘"},
		{"surrounding space is trimmed first", "  \n fix the login bug \n", "fix the login bug"},
		{"sixty UTF-16 units, never half a Korean syllable", korean, string([]rune(korean)[:60])},
		{"ASCII is cut at sixty characters", strings.Repeat("abcdefghij", 10), strings.Repeat("abcdefghij", 6)},
		// An emoji is two UTF-16 units. The web client's slice would keep half
		// of the pair at the cut; the title ends before it instead.
		{"no lone surrogate at the cut", strings.Repeat("a", 59) + "😀 tail", strings.Repeat("a", 59)},
		{"an emoji that fits is kept", strings.Repeat("a", 58) + "😀 tail", strings.Repeat("a", 58) + "😀"},
		{"line breaks become spaces", "첫 줄\n둘째 줄\t끝", "첫 줄 둘째 줄 끝"},
		{"a cut that ends in space is trimmed", strings.Repeat("a", 59) + " b", strings.Repeat("a", 59)},
		{"nothing to derive from", " \n\t ", ""},
	} {
		got := firstPromptTitle(tc.prompt)
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if units := len(utf16.Encode([]rune(got))); units > 60 {
			t.Errorf("%s: title has %d UTF-16 units", tc.name, units)
		}
		if got != "" && !surfaceLabel(got) {
			t.Errorf("%s: %q is not a title the rename action accepts", tc.name, got)
		}
	}
}

// titleNative is a Native stand-in that keeps one session's title and
// messages, and records every rename it receives.
type titleNative struct {
	mu          sync.Mutex
	workspace   string
	title       string
	messages    []obj
	renames     []string
	failRename  bool
	rejectInput bool
	// When set before the first request, a prompt POST tells arrived and
	// then waits for gate to close before Native takes it.
	gate    chan struct{}
	arrived chan struct{}
}

func (n *titleNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const session = "/api/session/ses_1"
	if n.gate != nil && r.Method == http.MethodPost && r.URL.Path == session+"/prompt" {
		n.arrived <- struct{}{}
		<-n.gate
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	current := func() obj {
		return obj{"id": "ses_1", "title": n.title, "location": obj{"directory": n.workspace}, "time": obj{"updated": float64(len(n.renames) + 1)}}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == session:
		writeJSON(w, obj{"data": current()})
	case r.Method == http.MethodPatch && r.URL.Path == session:
		var in struct{ Title string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || n.failRename {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		n.renames = append(n.renames, in.Title)
		n.title = in.Title
		writeJSON(w, obj{"data": current()})
	case r.Method == http.MethodGet && r.URL.Path == session+"/message":
		items := make([]any, 0, len(n.messages))
		for i := len(n.messages) - 1; i >= 0; i-- {
			items = append(items, n.messages[i])
		}
		writeJSON(w, obj{"data": items})
	case r.Method == http.MethodPost && r.URL.Path == session+"/prompt":
		var in struct{ ID, Text string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || n.rejectInput {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		item := obj{"id": in.ID, "sessionID": "ses_1", "type": "user", "payload": obj{"text": in.Text}}
		n.messages = append(n.messages, item)
		writeJSON(w, obj{"data": item})
	default:
		http.NotFound(w, r)
	}
}

type titleFixture struct {
	t      *testing.T
	s      *State
	native *titleNative
	row    Session
	mux    *http.ServeMux
}

func newTitleFixture(t *testing.T) *titleFixture {
	t.Helper()
	native := &titleNative{title: defaultSessionTitle}
	server := httptest.NewServer(native)
	t.Cleanup(server.Close)
	s := promptTestState(t, filepath.Join(t.TempDir(), "receipts.sqlite"))
	native.workspace = initTestGitRepo(t)
	profile, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{ID: "one", Protocol: "v2", Profile: profile}, epoch: "first", client: server.Client(), address: server.URL, manageSessions: true}
	p.catalog = new(atomic.Pointer[nativeCatalog])
	p.catalog.Store(&nativeCatalog{agents: []string{"build"}, models: []string{"a/b"}})
	s.projects["project"] = Project{ID: "project", Workspaces: []Workspace{{ID: "workspace", Directory: native.workspace}}}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{Process: true, API: true}
	s.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
	row := Session{Key: "one~ses_1", Native: "ses_1", Provider: p.ID, Project: "project", Workspace: "workspace", Title: defaultSessionTitle, Status: "idle", Attention: Attention{Known: true}}
	s.sessions[row.Key] = row
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sessions/{key}/prompt", s.promptRoute(context.Background(), s.sessionLookup))
	return &titleFixture{t: t, s: s, native: native, row: row, mux: mux}
}

func (f *titleFixture) prompt(body obj) *httptest.ResponseRecorder {
	f.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/"+f.row.Key+"/prompt", strings.NewReader(string(data))))
	return w
}

func (f *titleFixture) renames() []string {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	return append([]string(nil), f.native.renames...)
}

func (f *titleFixture) nativeTitle() string {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	return f.native.title
}

func (f *titleFixture) stateTitle() string {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return f.s.sessions[f.row.Key].Title
}

func TestFirstPromptNamesASessionThatStillHasTheDefaultTitle(t *testing.T) {
	const prompt = "  결제 모듈의 반올림 오류를 찾아서 고쳐줘.\n테스트도 추가해줘  "
	const want = "결제 모듈의 반올림 오류를 찾아서 고쳐줘. 테스트도 추가해줘"
	for _, tc := range []struct {
		name string
		body obj
	}{
		{"with a receipt", obj{"text": prompt, "requestId": token()[:32]}},
		{"without a receipt", obj{"text": prompt}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTitleFixture(t)
			if w := f.prompt(tc.body); w.Code != http.StatusAccepted {
				t.Fatalf("prompt returned %d: %s", w.Code, w.Body.String())
			}
			if got := f.renames(); len(got) != 1 || got[0] != want {
				t.Fatalf("Native renames %q, want one rename to %q", got, want)
			}
			if got := f.stateTitle(); got != want {
				t.Fatalf("session title in state is %q, want %q", got, want)
			}
			// Later prompts never rename it again.
			second := obj{"text": "이어서 문서도 고쳐줘"}
			if tc.body["requestId"] != nil {
				second["requestId"] = token()[:32]
			}
			f.s.mu.Lock()
			delete(f.s.submitting, f.row.Key)
			f.s.mu.Unlock()
			if w := f.prompt(second); w.Code != http.StatusAccepted {
				t.Fatalf("second prompt returned %d: %s", w.Code, w.Body.String())
			}
			if got := f.renames(); len(got) != 1 {
				t.Fatalf("a later prompt renamed the session again: %q", got)
			}
		})
	}
}

// queue puts a prompt into the session's queue and lets the drain worker
// handle it once, as it does when the session is idle.
func (f *titleFixture) queue(id, text string) {
	f.t.Helper()
	f.s.mu.Lock()
	f.s.health[f.row.Provider] = Health{Process: true, API: true, Stream: true}
	delete(f.s.submitting, f.row.Key)
	generation, epoch := f.s.generation, f.s.providers[f.row.Provider].epoch
	f.s.mu.Unlock()
	db := f.s.registry.db
	if _, err := db.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES(?,?,?,?,?,?,?,'waiting',1,(SELECT coalesce(max(position),0)+1 FROM prompt_queue))",
		id, f.row.Key, f.row.Project, f.row.Workspace, epoch, generation, text); err != nil {
		f.t.Fatal(err)
	}
	q, err := scanQueue(db.QueryRow("SELECT "+queueColumns+" FROM prompt_queue WHERE id=?", id))
	if err != nil {
		f.t.Fatal(err)
	}
	f.s.drainQueueItem(f.t.Context(), db, q)
}

// A prompt the queue delivers names an unnamed session the way a prompt sent
// directly does: a schedule or a queue that fills a new session is its first
// prompt as much as a typed one is.
func TestQueuedFirstPromptNamesASessionThatStillHasTheDefaultTitle(t *testing.T) {
	const prompt = "  매일 아침 빌드 상태를 확인해 줘\n실패하면 원인도 적어 줘  "
	const want = "매일 아침 빌드 상태를 확인해 줘 실패하면 원인도 적어 줘"
	f := newTitleFixture(t)
	f.queue(token()[:32], prompt)
	f.native.mu.Lock()
	delivered := len(f.native.messages)
	f.native.mu.Unlock()
	if delivered != 1 {
		t.Fatalf("the queue delivered %d prompts", delivered)
	}
	if got := f.renames(); len(got) != 1 || got[0] != want {
		t.Fatalf("Native renames %q, want one rename to %q", got, want)
	}
	if got := f.stateTitle(); got != want {
		t.Fatalf("session title in state is %q, want %q", got, want)
	}
	// The next queued prompt finds a user message and a title: no rename.
	f.queue(token()[:32], "이어서 문서도 고쳐줘")
	if got := f.renames(); len(got) != 1 {
		t.Fatalf("a later queued prompt renamed the session again: %q", got)
	}
}

// A queued prompt leaves a session alone that a direct prompt would leave
// alone: one the user named, and a sub-agent session.
func TestQueuedPromptLeavesNamedAndSubAgentSessionsAlone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(f *titleFixture)
	}{
		{"the user named it", func(f *titleFixture) {
			f.native.title = "내 작업"
			f.row.Title = "내 작업"
			f.s.sessions[f.row.Key] = f.row
		}},
		{"a sub-agent session", func(f *titleFixture) {
			f.row.ParentNative = "ses_parent"
			f.s.sessions[f.row.Key] = f.row
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTitleFixture(t)
			tc.arrange(f)
			before := f.nativeTitle()
			f.queue(token()[:32], "새 프롬프트")
			f.native.mu.Lock()
			delivered := len(f.native.messages)
			f.native.mu.Unlock()
			if delivered != 1 {
				t.Fatalf("the queue delivered %d prompts", delivered)
			}
			if got := f.renames(); len(got) != 0 || f.nativeTitle() != before {
				t.Fatalf("the session was renamed to %q", got)
			}
		})
	}
}

func TestFirstPromptTitleLeavesOtherSessionsAlone(t *testing.T) {
	earlier := obj{"id": "msg_old", "sessionID": "ses_1", "type": "user", "payload": obj{"text": "earlier"}}
	for _, tc := range []struct {
		name    string
		arrange func(f *titleFixture)
		code    int
	}{
		{"the user renamed it", func(f *titleFixture) {
			f.native.title = "내 작업"
			f.row.Title = "내 작업"
			f.s.sessions[f.row.Key] = f.row
		}, http.StatusAccepted},
		{"the user renamed it and this Daemon has not seen it yet", func(f *titleFixture) {
			f.native.title = "방금 바꾼 이름"
		}, http.StatusAccepted},
		{"an earlier user message exists", func(f *titleFixture) {
			f.native.messages = []obj{earlier}
		}, http.StatusAccepted},
		{"an earlier user message sits behind other items", func(f *titleFixture) {
			f.native.messages = []obj{earlier, {"id": "msg_a", "sessionID": "ses_1", "type": "assistant"}}
		}, http.StatusAccepted},
		{"the history is longer than the check reads", func(f *titleFixture) {
			for range firstPromptHistoryLimit {
				f.native.messages = append(f.native.messages, obj{"id": "msg_a", "sessionID": "ses_1", "type": "assistant"})
			}
		}, http.StatusAccepted},
		{"a sub-agent session", func(f *titleFixture) {
			f.row.ParentNative = "ses_parent"
			f.s.sessions[f.row.Key] = f.row
		}, http.StatusAccepted},
		{"Native refused the prompt", func(f *titleFixture) {
			f.native.rejectInput = true
		}, http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTitleFixture(t)
			tc.arrange(f)
			before := f.nativeTitle()
			if w := f.prompt(obj{"text": "새 프롬프트"}); w.Code != tc.code {
				t.Fatalf("prompt returned %d: %s", w.Code, w.Body.String())
			}
			if got := f.renames(); len(got) != 0 || f.nativeTitle() != before {
				t.Fatalf("the session was renamed to %q", got)
			}
		})
	}
}

func TestFirstPromptTitleFailureDoesNotFailThePrompt(t *testing.T) {
	for _, body := range []obj{{"text": "첫 프롬프트", "requestId": token()[:32]}, {"text": "첫 프롬프트"}} {
		f := newTitleFixture(t)
		f.native.failRename = true
		w := f.prompt(body)
		if w.Code != http.StatusAccepted {
			t.Fatalf("a failed rename failed the prompt: %d %s", w.Code, w.Body.String())
		}
		f.native.mu.Lock()
		delivered := len(f.native.messages)
		f.native.mu.Unlock()
		if delivered != 1 || f.stateTitle() != defaultSessionTitle {
			t.Fatalf("delivered %d messages, title %q", delivered, f.stateTitle())
		}
	}
}

// A plain prompt that reaches a session whose run is under way is refused:
// Native would fold it into that turn. The sender (a browser whose view was
// a moment behind, or a script) chooses the queue or an immediate
// instruction instead. The mirror of errSteerIdle.
func TestAPlainPromptIsRefusedWhileTheSessionRuns(t *testing.T) {
	f := newTitleFixture(t)
	f.s.mu.Lock()
	row := f.s.sessions[f.row.Key]
	row.Status = "running"
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	id := token()[:32]
	w := f.prompt(obj{"text": "두 번째 요청", "requestId": id})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), errSessionRunning.Error()) {
		t.Fatalf("plain prompt during a run: %d %s", w.Code, w.Body)
	}
	f.native.mu.Lock()
	sent := len(f.native.messages)
	f.native.mu.Unlock()
	if sent != 0 {
		t.Fatalf("Native received %d prompts", sent)
	}
	var stored int
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM prompt_receipts WHERE request_id=?", id).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("receipts stored for the refused prompt: %d %v", stored, err)
	}
	row.Status = "succeeded"
	f.s.mu.Lock()
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	first := f.prompt(obj{"text": "두 번째 요청", "requestId": id})
	if first.Code != http.StatusAccepted {
		t.Fatalf("the same prompt once the run ended: %d %s", first.Code, first.Body)
	}
	// A repeat of it while its own run is under way is answered from the
	// receipt, and a different prompt is still refused.
	row.Status = "running"
	f.s.mu.Lock()
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	again := f.prompt(obj{"text": "두 번째 요청", "requestId": id})
	if again.Code != first.Code || again.Body.String() != first.Body.String() {
		t.Fatalf("a repeat during the run: %d %s, first %d %s", again.Code, again.Body, first.Code, first.Body)
	}
	if w := f.prompt(obj{"text": "세 번째 요청", "requestId": token()[:32]}); w.Code != http.StatusConflict {
		t.Fatalf("another prompt during the run: %d %s", w.Code, w.Body)
	}
	f.native.mu.Lock()
	sent = len(f.native.messages)
	f.native.mu.Unlock()
	if sent != 1 {
		t.Fatalf("Native received %d prompts", sent)
	}
}
