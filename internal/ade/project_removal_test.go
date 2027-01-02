package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ez-code/internal/commands"
)

// removalFixture is the Project "home" with a second Workspace. Its Provider
// says of what goes on there what the test has it say, and its terminals end
// when they are told to.
type removalFixture struct {
	*commandsFixture
	main, linked Workspace
	said         *saidNative
	stays        atomic.Bool // what ran in a terminal is there after it
}

// saidNative answers the questions about the activity of a Provider: nothing
// goes on unless the test said so.
type saidNative struct {
	mu      sync.Mutex
	answers map[string]any // by path, a saidRefusal too
	writes  []string       // requests that change something
	asked   chan struct{}  // told of each question, when it is set
	hold    chan struct{}  // no answer before it is closed, when it is set
	before  func(path string)
}

type saidRefusal struct {
	status int
	body   obj
}

func (n *saidNative) say(path string, value any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.answers[path] = value
}

func (n *saidNative) sessions(rows ...obj) { n.say("/api/session", rows) }

func (n *saidNative) answer(w http.ResponseWriter, r *http.Request) bool {
	n.mu.Lock()
	if r.Method != http.MethodGet {
		n.writes = append(n.writes, r.Method+" "+r.URL.Path)
		n.mu.Unlock()
		return false
	}
	value, known := n.answers[r.URL.Path]
	asked, hold, before := n.asked, n.hold, n.before
	n.mu.Unlock()
	if before != nil {
		before(r.URL.Path)
	}
	if !known {
		switch r.URL.Path {
		case "/api/session/active":
			value = obj{}
		case "/api/session", "/api/permission/request", "/api/form", "/api/shell":
			value = []obj{}
		default:
			return false
		}
	}
	if asked != nil {
		select {
		case asked <- struct{}{}:
		default:
		}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return true
		}
	}
	if no, refused := value.(saidRefusal); refused {
		w.WriteHeader(no.status)
		writeJSON(w, no.body)
		return true
	}
	writeJSON(w, obj{"data": value})
	return true
}

func saidSession(id, title, directory string) obj {
	return obj{"id": id, "title": title, "location": obj{"directory": directory}}
}

func newRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	f := &removalFixture{commandsFixture: newCommandsFixture(t), said: &saidNative{answers: map[string]any{}}}
	before, err := url.Parse(f.p.address)
	if err != nil {
		t.Fatal(err)
	}
	rest := httputil.NewSingleHostReverseProxy(before)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.said.answer(w, r) {
			rest.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	f.p.address, f.p.client = server.URL, server.Client()
	f.p.Version, f.p.manageSessions, f.p.upstream = "2.4.3", true, true

	f.main = f.home.Workspaces[0]
	linked := filepath.Join(filepath.Dir(f.repo), "side")
	lifecycleGit(t, "-C", f.repo, "worktree", "add", "-q", "-b", "side", linked)
	if f.home, err = f.s.registry.register("side", linked, ""); err != nil || f.home.ID != "home" || len(f.home.Workspaces) != 2 {
		t.Fatalf("a Project with two Workspaces: %+v, %v", f.home, err)
	}
	f.s.projects["home"] = f.home
	f.s.projectsChanged()
	for _, ws := range f.home.Workspaces {
		if ws.ID != f.main.ID {
			f.linked = ws
		}
	}
	f.said.sessions(saidSession("ses_home", "대화", f.repo))
	f.s.terminals = newTerminalRegistry("daemon", func(_ Workspace, _ string, cols, rows uint16) (terminalProcess, error) {
		process := fakeTerminal(cols, rows)
		process.wait <- 143 // known once its output is closed
		if f.stays.Load() {
			process.err = errors.New("unconfirmed")
			process.cleanup = func() error {
				if f.stays.Load() {
					return errors.New("프로세스 1개가 남아 있습니다")
				}
				return nil
			}
		}
		return process, nil
	})
	f.s.managedTrees.routes(f.mux)
	f.s.removalRoutes(f.mux)
	return f
}

// listed has the Daemon take in the sessions, as it does every few seconds.
func (f *removalFixture) listed(t *testing.T) {
	t.Helper()
	for _, ws := range f.home.Workspaces {
		if err := f.s.refreshScope(t.Context(), f.p.inWorkspace("home", ws)); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *removalFixture) look(t *testing.T, workspace string) projectRemoval {
	t.Helper()
	return decoded[projectRemoval](t, f.call(t, "GET", "/api/projects/home/removal?workspace="+url.QueryEscape(workspace), nil), 200)
}

func (f *removalFixture) confirm(t *testing.T, workspace string, seen projectRemoval) *httptest.ResponseRecorder {
	t.Helper()
	clear := []string{}
	for _, item := range seen.Clears {
		clear = append(clear, item.ID)
	}
	return f.call(t, "POST", "/api/projects/home/removal", obj{"workspace": workspace, "clear": clear})
}

func (f *removalFixture) schedule(t *testing.T, id, title string, at Workspace) {
	t.Helper()
	if _, err := f.db.Exec("INSERT INTO prompt_schedules(id,project,workspace,title,text,repeat,enabled,created,updated) VALUES(?,'home',?,?,'아침 점검을 해 줘','daily',1,1,1)", id, at.ID, title); err != nil {
		t.Fatal(err)
	}
}

func (f *removalFixture) terminal(t *testing.T, at Workspace) terminalView {
	t.Helper()
	view, err := f.s.terminals.start("home", at, "", "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func (f *removalFixture) check(t *testing.T, name, script string) commands.Run {
	t.Helper()
	command := f.register(t, checkCommand(name, script))
	return decoded[commands.Run](t, f.call(t, "POST", "/api/workspaces/"+f.main.ID+"/commands/"+command[len(command)-1].ID+"/run", nil), 200)
}

// left counts the rows that wait in the Project, and says whether it is
// registered still.
func (f *removalFixture) left(t *testing.T) (waiting int, registered bool) {
	t.Helper()
	if err := f.db.QueryRow("SELECT (SELECT count(*) FROM prompt_schedules WHERE project='home')+(SELECT count(*) FROM prompt_queue WHERE project='home')").Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	stored, err := listProjects(f.db, "home")
	if err != nil {
		t.Fatal(err)
	}
	f.s.mu.Lock()
	_, shown := f.s.projects["home"]
	f.s.mu.Unlock()
	if shown != (len(stored) == 1) {
		t.Fatalf("the Project is shown: %v, and stored: %v", shown, stored)
	}
	return waiting, shown
}

func TestARemovalSaysEverythingAtOnce(t *testing.T) {
	f := newRemovalFixture(t)
	agent := saidSession("ses_agent", "살펴보기", f.repo)
	agent["parentID"] = "ses_ask"
	sessions := []obj{agent, saidSession("ses_home", "대화", f.repo), saidSession("ses_run", "결제 정리", f.repo), saidSession("ses_ask", "배포 준비", f.repo),
		saidSession("ses_sent", "보낸 직후", f.repo), saidSession("ses_out", "자료 모으기", f.repo),
		saidSession("ses_side", "옆 작업", f.linked.Directory), saidSession("ses_far", "먼 작업", "/somewhere/else")}
	f.said.sessions(sessions...)
	f.listed(t)
	// Begun since then, and one that the list leaves out. Two more are at work in
	// other folders: one Native can tell of, and one the Daemon knows to be there.
	f.said.sessions(append(sessions, saidSession("ses_new", "방금 시작", f.repo))...)
	f.said.say("/api/session/ses_unlisted", saidSession("ses_unlisted", "숨은 작업", f.repo))
	f.said.say("/api/session/ses_beyond", saidSession("ses_beyond", "딴 작업", "/somewhere/else"))
	runs := obj{}
	for _, id := range []string{"ses_run", "ses_side", "ses_far", "ses_new", "ses_unlisted", "ses_beyond", "s1"} {
		runs[id] = obj{"type": "running"}
	}
	f.said.say("/api/session/active", runs)
	f.said.say("/api/permission/request", []obj{{"id": "per_1", "sessionID": "ses_ask", "action": "bash", "resources": []string{"make deploy"}},
		{"id": "per_2", "sessionID": "ses_agent", "action": "bash", "resources": []string{"make"}}})
	f.said.say("/api/form", []obj{{"id": "frm_1", "sessionID": "ses_ask"}})
	f.said.say("/api/shell", []obj{
		{"id": "sh_1", "status": "running", "command": "npm run dev", "cwd": f.repo, "metadata": obj{"sessionID": "ses_run"}},
		{"id": "sh_2", "status": "running", "command": "python -m http.server", "cwd": filepath.Join(f.linked.Directory, "docs")},
		{"id": "sh_3", "status": "running", "command": "make", "cwd": "/somewhere/else"}})
	worktree := decoded[managedWorkspace](t, f.call(t, "POST", "/api/workspaces/"+f.main.ID+"/managed-worktrees", obj{"requestId": strings.Repeat("a", 32), "branch": "feature/login"}), 200)
	f.schedule(t, "sch_0000000000000001", "아침 점검", f.main)
	f.schedule(t, "sch_0000000000000002", "", f.linked)
	f.insertFor(t, queueID(0), "waiting", f.chat.Key, "home", f.main.ID)
	f.insertFor(t, queueID(1), "blocked", "native~ses_side", "home", f.linked.ID)
	f.insertFor(t, queueID(2), "sending", f.chat.Key, "home", f.main.ID)
	f.native.sessions["ses_kept"] = true
	f.insertFor(t, queueID(3), "checking", "native~ses_kept", "home", f.main.ID) // the Daemon does not know its session
	first, second := f.terminal(t, f.main), f.terminal(t, f.linked)
	run := f.check(t, "전체 검사", "sleep 60")
	f.s.surfaces.pending["form"] = &pendingSurface{owner: surfaceOwner{Session: "native~ses_ask", Project: "home", Workspace: f.main.ID}}
	t.Cleanup(func() { delete(f.s.surfaces.pending, "form") })
	// The one sends a file of this Project to a session of another, the other the
	// other way round.
	for session, from := range map[string][2]string{"native~s1": {"home", f.linked.ID}, "native~ses_out": {"proj", "ws"}} {
		if _, err := f.s.transfers.ask(transferApproval{Session: session, Kind: "file", Value: "a.txt", SourceWorkspace: from[1], Target: from[0],
			Items: []transferPart{{Kind: "file", Value: "a.txt", SourceWorkspace: from[1], Target: from[0]}}}, func(string) {}); err != nil {
			t.Fatal(err)
		}
	}
	f.s.mu.Lock()
	f.s.submitting["native~ses_sent"] = true
	f.s.mu.Unlock()
	if _, err := f.db.Exec("INSERT INTO project_access(project,target,kind,created) VALUES('home','far','use',1),('near','home','use',1)"); err != nil {
		t.Fatal(err)
	}

	transfer := removalBlock{Kind: "session", Title: "결제 리팩터링", Reason: "다른 프로젝트의 내용을 보낼 승인을 기다림", Session: "native~s1"}
	side := removalBlock{Kind: "session", Title: "옆 작업", Reason: "실행 중", Session: "native~ses_side"}
	server := removalBlock{Kind: "command", Title: "python -m http.server", Reason: "명령 실행 중", Provider: "native"}
	laterSchedule := removalClear{ID: "schedule:sch_0000000000000002", Kind: "schedule", Title: "아침 점검을 해 줘", Workspace: f.linked.ID}
	blocked := removalClear{ID: "prompt:" + queueID(1), Kind: "prompt", Title: "다음 단계를 진행해", Workspace: f.linked.ID}
	secondTerminal := removalClear{ID: "terminal:" + second.ID, Kind: "terminal", Title: second.Cwd, Workspace: f.linked.ID}
	for _, tc := range []struct {
		name, workspace string
		want            projectRemoval
	}{
		{"all of it", "", projectRemoval{
			Blocks: []removalBlock{
				transfer,
				{Kind: "session", Title: "결제 정리", Reason: "실행 중 · 명령 1개 실행 중", Session: "native~ses_run"},
				{Kind: "session", Title: "대화", Reason: "보낸 메시지가 도착했는지 확인하는 중", Session: f.chat.Key},
				{Kind: "session", Title: "방금 시작", Reason: "실행 중", Session: "native~ses_new"},
				{Kind: "session", Title: "배포 준비", Reason: "승인 요청 2개 · 질문 1개 · 화면 입력을 기다림", Session: "native~ses_ask"},
				{Kind: "session", Title: "보낸 직후", Reason: "실행 중", Session: "native~ses_sent"},
				{Kind: "session", Title: "숨은 작업", Reason: "실행 중", Session: "native~ses_unlisted"},
				side,
				{Kind: "session", Title: "자료 모으기", Reason: "다른 프로젝트의 내용을 보낼 승인을 기다림", Session: "native~ses_out"},
				server,
				{Kind: "worktree", Title: "feature/login", Reason: "정리하지 않은 Worktree", Workspace: worktree.Workspace},
			},
			Clears: []removalClear{
				{ID: "schedule:sch_0000000000000001", Kind: "schedule", Title: "아침 점검", Workspace: f.main.ID},
				laterSchedule,
				{ID: "prompt:" + queueID(0), Kind: "prompt", Title: "다음 단계를 진행해", Workspace: f.main.ID},
				blocked,
				{ID: "prompt:" + queueID(3), Kind: "prompt", Title: "다음 단계를 진행해", Workspace: f.main.ID},
				{ID: "terminal:" + first.ID, Kind: "terminal", Title: first.Cwd, Workspace: f.main.ID},
				secondTerminal,
				{ID: "run:" + run.ID, Kind: "run", Title: "전체 검사", Workspace: f.main.ID},
			},
			Grants: 2,
		}},
		{"one path", f.linked.ID, projectRemoval{
			Blocks: []removalBlock{transfer, side, server},
			Clears: []removalClear{laterSchedule, blocked, secondTerminal},
		}},
	} {
		if got := f.look(t, tc.workspace); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, jsonText(got), jsonText(tc.want))
		}
	}

	// A page from before says the same in a sentence, and nothing has changed.
	old := f.call(t, "DELETE", "/api/projects/home/workspaces/"+f.linked.ID, nil)
	refusedSaying(t, old, 409, "등록을 해제하려면 먼저 끝내거나 지우세요: 결제 리팩터링 (다른 프로젝트의 내용을 보낼 승인을 기다림), 옆 작업 (실행 중), python -m http.server (명령 실행 중), 예약 1개, 보내지 않은 메시지 1개, 터미널 1개")
	if waiting, registered := f.left(t); waiting != 6 || !registered || len(f.s.terminals.active(f.linked.ID)) != 1 {
		t.Errorf("after the look %d wait, registered: %v", waiting, registered)
	}
}

// Looking is not listing: the rows stay as the screens show them and no page is
// told anything, although only what Native says now counts for a removal.
func TestALookAtARemovalChangesNothing(t *testing.T) {
	f := newRemovalFixture(t)
	f.listed(t)
	for _, typ := range []string{"started", "succeeded"} {
		f.s.nativeEvent(t.Context(), f.p.inWorkspace("home", f.main), obj{"type": "session.execution." + typ, "data": obj{"sessionID": "ses_home"}})
	}
	// OpenCode names a session as active for a moment after its end.
	f.said.say("/api/session/active", obj{"ses_home": obj{"type": "running"}})
	shown := func() (Session, int) {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return f.s.sessions[f.chat.Key], len(f.s.history)
	}
	row, told := shown()
	if row.Status != "succeeded" {
		t.Fatalf("the run did not end: %+v", row)
	}
	want := []removalBlock{{Kind: "session", Title: "대화", Reason: "실행 중", Session: f.chat.Key}}
	if got := f.look(t, ""); !slices.Equal(got.Blocks, want) {
		t.Errorf("blocks %s", jsonText(got.Blocks))
	}
	if after, now := shown(); after != row || now != told {
		t.Errorf("after the look: %+v, %d events more", after, now-told)
	}
}

// The answers of a Provider are from different moments. What begins between them
// is asked about once more.
func TestARemovalSeesWhatBeginsWhileItLooks(t *testing.T) {
	f := newRemovalFixture(t)
	f.listed(t)
	rounds := 0
	while := func(tell func()) {
		f.said.mu.Lock()
		defer f.said.mu.Unlock()
		rounds = 0
		f.said.before = func(path string) {
			if path == "/api/form" { // the last question of a round
				rounds++
				tell()
			}
		}
	}
	event := func(typ string, data obj) {
		f.s.nativeEvent(t.Context(), f.p.inWorkspace("home", f.main), obj{"type": typ, "location": obj{"directory": f.repo}, "data": data})
	}
	while(func() {
		if rounds == 1 {
			f.said.say("/api/session/active", obj{"ses_home": obj{"type": "running"}})
			event("session.execution.started", obj{"sessionID": "ses_home"})
		}
	})
	if got := f.look(t, f.main.ID); rounds != 2 || len(got.Blocks) != 1 || got.Blocks[0].Session != f.chat.Key {
		t.Errorf("after %d rounds: %s", rounds, jsonText(got.Blocks))
	}
	f.said.say("/api/session/active", obj{})
	while(func() { event("session.renamed", obj{"sessionID": "ses_home", "title": fmt.Sprint("대화 ", rounds)}) })
	if got := f.look(t, f.main.ID); rounds != 3 || len(got.Blocks) != 1 || got.Blocks[0].Kind != "provider" {
		t.Errorf("when it does not come to rest, after %d rounds: %s", rounds, jsonText(got.Blocks))
	}
}

// What the Daemon last saw of a session says nothing where its Provider runs
// nothing: in a folder without the answer. It was of an earlier process.
func TestAnOldRowHoldsNoProjectBack(t *testing.T) {
	f := newRemovalFixture(t)
	f.home.ConfigTrusted = false
	f.s.mu.Lock()
	row := f.s.sessions[f.chat.Key]
	row.Status, row.Attention = "running", Attention{Permissions: 1}
	f.s.sessions[f.chat.Key] = row
	f.s.projects["home"] = f.home
	f.s.projectsChanged()
	f.s.mu.Unlock()
	if got := f.look(t, ""); len(got.Blocks) != 0 {
		t.Fatalf("blocks %s", jsonText(got.Blocks))
	}
	if w := f.confirm(t, "", projectRemoval{}); w.Code != http.StatusNoContent {
		t.Errorf("confirming: %d %s", w.Code, w.Body)
	}
}

// Messages that no screen shows and nobody can send go without a word, for an
// older page too.
func TestMessagesWithoutASessionHoldNoProjectBack(t *testing.T) {
	f := newRemovalFixture(t)
	f.insertFor(t, queueID(0), "waiting", "native~ses_gone", "home", f.main.ID)              // Native does not have it
	f.insertFor(t, queueID(1), "sending", "removed~ses_home", "home", f.main.ID)             // nor is there its Provider
	f.insertFor(t, queueID(2), "blocked", "otherstore/native~ses_home", "home", f.linked.ID) // another store of the Provider
	if got := f.look(t, ""); len(got.Blocks)+len(got.Clears) != 0 {
		t.Errorf("the look: %s", jsonText(got))
	}
	if w := f.call(t, "DELETE", "/api/projects/home", nil); w.Code != http.StatusNoContent {
		t.Fatalf("an older page: %d %s", w.Code, w.Body)
	}
	if waiting, registered := f.left(t); waiting != 0 || registered {
		t.Errorf("%d waiting, registered: %v", waiting, registered)
	}
}

// What nobody can tell holds a Project back, and why is said where it is known.
func TestARemovalSaysWhatNobodyCanTell(t *testing.T) {
	running := obj{"type": "running"}
	for _, tc := range []struct {
		name   string
		active obj
		form   string // the session a question names
		reason error  // nil when nothing holds it back
	}{
		{"a session that does nothing", obj{"ses_home": obj{"type": "idle"}}, "", nil},
		{"a question of no session", obj{}, globalSession, errUnplacedRequest},
		{"a session that was not linked", obj{"ses_apart": running}, "", errUnlinkedSession},
		{"a session without a folder", obj{"ses_lost": running}, "", errActivityUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemovalFixture(t)
			f.said.sessions(saidSession("ses_home", "대화", f.repo), saidSession("ses_apart", "따로 연 세션", f.repo))
			f.said.say("/api/session/ses_lost", obj{"id": "ses_lost", "title": "어딘가"})
			f.s.mu.Lock()
			f.s.imports.filters = map[string]importFilter{f.main.ID: {"native": {"ses_home": true}}}
			f.s.mu.Unlock()
			f.said.say("/api/session/active", tc.active)
			if tc.form != "" {
				f.said.say("/api/form", []obj{{"id": "frm_1", "sessionID": tc.form}})
			}
			want := []removalBlock{}
			if tc.reason != nil {
				want = append(want, removalBlock{Kind: "provider", Title: "Native", Reason: tc.reason.Error(), Provider: "native"})
			}
			if got := f.look(t, f.main.ID); !slices.Equal(got.Blocks, want) {
				t.Errorf("blocks %s, want %s", jsonText(got.Blocks), jsonText(want))
			}
		})
	}
}

func TestWhatCannotBeReadHoldsAProjectBack(t *testing.T) {
	f := newRemovalFixture(t)
	for table, title := range map[string]string{"prompt_schedules": "예약", "prompt_queue": "대기 중인 메시지", "managed_worktrees": "Worktree", "command_runs": "실행 중인 명령", "project_access": "허락"} {
		if _, err := f.db.Exec("ALTER TABLE " + table + " RENAME TO aside"); err != nil {
			t.Fatal(err)
		}
		if got, want := f.look(t, ""), []removalBlock{{Kind: "unread", Title: title, Reason: "읽지 못했습니다."}}; !slices.Equal(got.Blocks, want) {
			t.Errorf("without %s: %s, want %s", table, jsonText(got.Blocks), jsonText(want))
		}
		if _, err := f.db.Exec("ALTER TABLE aside RENAME TO " + table); err != nil {
			t.Fatal(err)
		}
	}
}

// A Worktree that ez-code made is reclaimed first, whichever end of it is to
// leave the registry. One that is gone, or was never there, holds nothing back.
func TestAWorktreeIsReclaimedBeforeARemoval(t *testing.T) {
	f := newRemovalFixture(t)
	made := decoded[managedWorkspace](t, f.call(t, "POST", "/api/workspaces/"+f.main.ID+"/managed-worktrees", obj{"requestId": strings.Repeat("a", 32), "branch": "feature/login"}), 200)
	f.reserve(t)
	expect := func(what, workspace string, want ...removalBlock) {
		t.Helper()
		if got := f.look(t, workspace); !slices.Equal(got.Blocks, want) {
			t.Errorf("%s: %s, want %s", what, jsonText(got.Blocks), jsonText(want))
		}
	}
	row := removalBlock{Kind: "worktree", Title: "feature/login", Reason: "정리하지 않은 Worktree", Workspace: made.Workspace}
	expect("the Project", "", row)
	expect("the path it was made from", f.main.ID, row)
	expect("the Worktree itself", made.Workspace, row)
	expect("another path", f.linked.ID)
	for _, over := range []string{"archived", "removed"} {
		if _, err := f.db.Exec("UPDATE managed_worktrees SET status=? WHERE id=?", over, made.ID); err != nil {
			t.Fatal(err)
		}
		expect("one that is "+over, "")
	}
}

// reserve leaves what a Daemon does that ends before the Worktree is there.
func (f *removalFixture) reserve(t *testing.T) {
	t.Helper()
	if _, err := f.db.Exec("INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source) VALUES('never-made','home',?,'','','','creating',1)", f.main.ID); err != nil {
		t.Fatal(err)
	}
}

// What a Provider does is its to say. One that is off does nothing, and one
// that cannot say hides nothing of what the others said.
func TestARemovalNeedsTheWordOfEachProviderThatRuns(t *testing.T) {
	reaped := make(chan struct{})
	close(reaped)
	for _, tc := range []struct {
		name    string
		control *providerControl
		busy    bool // its state is being changed
		reason  string
	}{
		{"never started", &providerControl{lifecycle: "stopped"}, false, ""},
		{"stopped", &providerControl{lifecycle: "stopped", done: reaped}, false, ""},
		{"failed", &providerControl{lifecycle: "failed", done: reaped}, false, ""},
		{"failed, and its process may be there", &providerControl{lifecycle: "failed", done: make(chan struct{})}, false, "실행 상태를 확인하지 못했습니다."},
		{"failed, and starts again by itself", &providerControl{lifecycle: "failed", done: reaped, autoRestart: true}, false, "실행 상태를 확인하지 못했습니다."},
		{"starting", &providerControl{lifecycle: "starting", done: make(chan struct{})}, false, "실행 상태를 확인하지 못했습니다."},
		{"running without an answer", &providerControl{lifecycle: "running", done: make(chan struct{})}, false, "실행 상태를 확인하지 못했습니다."},
		{"being stopped", &providerControl{lifecycle: "running", done: make(chan struct{})}, true, "시작하거나 멈추는 중입니다."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemovalFixture(t)
			f.s.providers["second"] = &Provider{Config: Config{ID: "second", Name: "둘째", Protocol: "v2", Profile: t.TempDir()}, epoch: "other"}
			f.s.controls["second"] = tc.control
			// What was last seen of its sessions is not what they do.
			f.s.sessions["second~ses_old"] = Session{Key: "second~ses_old", Native: "ses_old", Title: "예전 작업", Provider: "second", Project: "home", Workspace: f.main.ID, Status: "running"}
			if tc.busy {
				held, over := make(chan struct{}), make(chan struct{})
				go func() {
					tc.control.admission.Lock()
					defer tc.control.admission.Unlock()
					close(held)
					<-over
				}()
				<-held
				defer close(over)
			}
			// Without that, nothing can come any more of a message on its way.
			f.insertFor(t, queueID(0), "sending", "second~ses_old", "home", f.main.ID)
			sent := []removalClear{{ID: "prompt:" + queueID(0), Kind: "prompt", Title: "다음 단계를 진행해", Workspace: f.main.ID}}
			f.said.say("/api/session/active", obj{"ses_home": obj{"type": "running"}})
			want := []removalBlock{{Kind: "session", Title: "대화", Reason: "실행 중", Session: f.chat.Key}}
			if tc.reason != "" {
				want = append(want, removalBlock{Kind: "provider", Title: "둘째", Reason: tc.reason, Provider: "second"})
			}
			got := f.look(t, "")
			if !slices.Equal(got.Blocks, want) || !slices.Equal(got.Clears, sent) {
				t.Errorf("got %s, want %s and %s", jsonText(got), jsonText(want), jsonText(sent))
			}
			// Once the session has ended, only the second can hold it back.
			f.said.say("/api/session/active", obj{})
			code := http.StatusNoContent
			if tc.reason != "" {
				code = http.StatusConflict
			}
			if w := f.confirm(t, "", got); w.Code != code {
				t.Errorf("confirming: %d %s, want %d", w.Code, w.Body, code)
			}
		})
	}
}

func TestARemovalDoesNotWaitLongForASilentProvider(t *testing.T) {
	limit := removalAskLimit
	removalAskLimit = 50 * time.Millisecond
	t.Cleanup(func() { removalAskLimit = limit })
	f := newRemovalFixture(t)
	f.schedule(t, "sch_0000000000000001", "아침 점검", f.main)
	f.said.hold = make(chan struct{})
	t.Cleanup(func() { close(f.said.hold) })
	began := time.Now()
	got := f.look(t, "")
	if want := []removalBlock{{Kind: "provider", Title: "Native", Reason: "실행 상태를 확인하지 못했습니다.", Provider: "native"}}; !slices.Equal(got.Blocks, want) || len(got.Clears) != 1 {
		t.Errorf("beside a Provider that is silent: %s", jsonText(got))
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it was waited for: %v", took)
	}
}

// An OpenCode that was started after a folder was deleted refuses every question
// about it. Nothing can go on there then, and neither the Project nor an update
// is held back for good.
func TestADeletedFolderHoldsNothingBack(t *testing.T) {
	gone := saidRefusal{http.StatusNotFound, obj{"_tag": "LocationNotFoundError", "message": "Location not found: /gone", "location": obj{"directory": "/gone"}}}
	unknown := saidRefusal{http.StatusNotFound, obj{"_tag": "RouteNotFoundError", "message": "Not found"}}
	silent := removalBlock{Kind: "provider", Title: "Native", Reason: errActivityUnknown.Error(), Provider: "native"}
	for _, tc := range []struct {
		name    string
		refused saidRefusal
		at      string // the question that is refused, all of them when empty
		active  obj
		want    []removalBlock
		update  []impact
	}{
		{"nothing runs", gone, "", obj{}, nil, nil},
		{"a session goes on", gone, "", obj{"ses_home": obj{"type": "running"}},
			[]removalBlock{{Kind: "session", Title: "대화", Reason: "실행 중", Session: "native~ses_home"}},
			[]impact{{Project: "repo", Title: "대화", Key: "native~ses_home", Reason: "실행 중"}}},
		{"another refusal of the requests", unknown, "/api/permission/request", obj{}, []removalBlock{silent}, []impact{{Title: "Native", Reason: "실행 상태 확인 불가", held: true}}},
		{"another refusal of the commands", unknown, "/api/shell", obj{}, []removalBlock{silent}, []impact{{Title: "Native", Reason: "실행 상태 확인 불가", held: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemovalFixture(t)
			f.listed(t)
			for _, path := range []string{"/api/permission/request", "/api/form", "/api/shell"} {
				if tc.at == "" || tc.at == path {
					f.said.say(path, tc.refused)
				}
			}
			f.said.say("/api/session/active", tc.active)
			if got := f.look(t, ""); !slices.Equal(got.Blocks, tc.want) {
				t.Errorf("blocks %s, want %s", jsonText(got.Blocks), jsonText(tc.want))
			}
			if got := f.s.impact(t.Context(), f.p); !slices.Equal(got, tc.update) {
				t.Errorf("an update waits for %+v, want %+v", got, tc.update)
			}
			code := http.StatusNoContent
			if len(tc.want) > 0 {
				code = http.StatusConflict
			}
			if w := f.confirm(t, "", projectRemoval{}); w.Code != code {
				t.Errorf("confirming: %d %s, want %d", w.Code, w.Body, code)
			}
		})
	}
}

// The user has answered for the Project, but not for the folder above it: the
// Provider is not asked before that, and the answer is all it takes.
func TestARemovalNamesTheAnswerThatIsMissing(t *testing.T) {
	f := newRemovalFixture(t)
	f.said.say("/api/session/active", obj{"ses_home": obj{"type": "running"}})
	above, err := f.s.registry.register("above", filepath.Dir(f.repo), "")
	if err != nil {
		t.Fatal(err)
	}
	f.s.projects["above"] = above
	f.s.projectsChanged()
	got := f.look(t, "")
	if len(got.Blocks) != 1 || got.Blocks[0].Kind != "trust" || got.Blocks[0].Provider != "native" || got.Blocks[0].Title != "Native" ||
		got.Blocks[0].Workspace != f.main.ID && got.Blocks[0].Workspace != f.linked.ID || got.Blocks[0].Reason == "" {
		t.Fatalf("without the answer for the folder above: %s", jsonText(got.Blocks))
	}
	above.ConfigTrusted = true
	f.s.projects["above"] = above
	f.s.projectsChanged()
	if got := f.look(t, ""); len(got.Blocks) != 1 || got.Blocks[0].Kind != "session" {
		t.Errorf("with the answer: %s", jsonText(got.Blocks))
	}
}

func TestARemovalTakesOnlyWhatTheUserWasShown(t *testing.T) {
	f := newRemovalFixture(t)
	f.schedule(t, "sch_0000000000000001", "아침 점검", f.main)
	f.insertFor(t, queueID(0), "waiting", f.chat.Key, "home", f.main.ID)
	seen := f.look(t, "")

	refused := func(what string, now projectRemoval) {
		t.Helper()
		w := f.confirm(t, "", seen)
		var said struct {
			Message string         `json:"message"`
			Removal projectRemoval `json:"removal"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &said); err != nil || w.Code != http.StatusConflict || w.Header().Get(errorCodeHeader) != codeRemovalChanged ||
			said.Message == "" || !reflect.DeepEqual(said.Removal, now) {
			t.Fatalf("%s: %d %s %s", what, w.Code, w.Header().Get(errorCodeHeader), w.Body)
		}
	}
	f.schedule(t, "sch_0000000000000002", "저녁 점검", f.linked)
	now := f.look(t, "")
	refused("with a schedule the user has not seen", now)
	if waiting, registered := f.left(t); waiting != 3 || !registered {
		t.Fatalf("a refused removal left %d waiting, registered: %v", waiting, registered)
	}
	seen = now
	f.said.say("/api/session/active", obj{"ses_home": obj{"type": "running"}})
	refused("with a session that has begun to work", f.look(t, ""))
	f.said.say("/api/session/active", obj{})

	// A schedule that is no longer there takes nothing away from the yes.
	if _, err := f.db.Exec("DELETE FROM prompt_schedules WHERE id='sch_0000000000000001'; INSERT INTO prompt_schedules(id,project,workspace,text,repeat,enabled,created,updated) VALUES('sch_0000000000000009','proj','ws','x','daily',1,1,1)"); err != nil {
		t.Fatal(err)
	}
	f.c.runMu.Lock()
	f.c.notices = map[string]scheduleNotice{"sch_0000000000000002": {}}
	f.c.runMu.Unlock()
	if w := f.confirm(t, "", seen); w.Code != http.StatusNoContent {
		t.Fatalf("confirming what was seen: %d %s", w.Code, w.Body)
	}
	if waiting, registered := f.left(t); waiting != 0 || registered {
		t.Errorf("after the removal %d wait, registered: %v", waiting, registered)
	}
	if f.c.noticeOf("sch_0000000000000002") != nil {
		t.Error("the notice of a schedule stays after it")
	}
	if _, err := f.c.get(t.Context(), "sch_0000000000000009"); err != nil {
		t.Errorf("a schedule of another Project is gone: %v", err)
	}
	f.s.mu.Lock()
	_, known := f.s.sessions[f.chat.Key]
	f.s.mu.Unlock()
	if known || len(f.said.writes) != 0 {
		t.Errorf("the session is listed still: %v; the Provider was told %v", known, f.said.writes)
	}
}

func TestARemovalEndsCommandsAndTerminals(t *testing.T) {
	f := newRemovalFixture(t)
	f.terminal(t, f.main)
	f.terminal(t, f.linked)
	run := f.check(t, "전체 검사", "sleep 60")
	began := time.Now()
	if w := f.confirm(t, "", f.look(t, "")); w.Code != http.StatusNoContent {
		t.Fatalf("confirming: %d %s", w.Code, w.Body)
	}
	if took := time.Since(began); took > removalEndLimit/2 {
		t.Errorf("the command was waited for: %v", took)
	}
	if got := f.told(t, run.ID); got[len(got)-1] != commands.Cancelled {
		t.Errorf("the command: %v", got)
	}
	if open := listedTerminalIDs(f.s); len(open) != 0 {
		t.Errorf("terminals stay: %v", open)
	}
}

// Whatever knew the Project learns of it, and no yes that was given there is
// left for a registration of the same folder.
func TestWhatKnewAProjectLearnsOfItsRemoval(t *testing.T) {
	f := newRemovalFixture(t)
	f.register(t, checkCommand("전체 검사", "true"))
	item := transferApproval{Session: "native~s1", Kind: "file", Value: "a.txt", SourceWorkspace: f.main.ID, Target: "home",
		Items: []transferPart{{Kind: "file", Value: "a.txt", SourceWorkspace: f.main.ID, Target: "home"}}}
	id, err := f.s.transfers.ask(item, func(string) {})
	if _, answered := f.s.transfers.answer(item.Session, id, "once"); err != nil || !answered {
		t.Fatalf("the transfer was not approved: %v", err)
	}
	seen := f.look(t, "")
	select {
	case <-f.s.wakeQueue:
	default:
	}
	if w := f.confirm(t, "", seen); w.Code != http.StatusNoContent {
		t.Fatalf("confirming: %d %s", w.Code, w.Body)
	}
	select {
	case <-f.s.wakeQueue:
	default:
		t.Error("the queue does not look again")
	}
	if _, answers := f.s.transfers.list(item.Session, true); len(answers) != 0 {
		t.Errorf("the approval stays: %v", answers)
	}
	if n := f.commandsOf(t, "home"); n != 0 {
		t.Errorf("%d commands stay", n)
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	at := slices.IndexFunc(f.s.history, func(e Event) bool { return e.Kind == "projects" })
	if at < 0 || strings.Contains(string(f.s.history[at].Data), `"home"`) {
		t.Errorf("the pages were not told: %+v", f.s.history)
	}
}

func (f *removalFixture) commandsOf(t *testing.T, project string) (n int) {
	t.Helper()
	if err := f.db.QueryRow("SELECT count(*) FROM project_commands WHERE project=?", project).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// closedTerminal is told when it is closed, and ends a little later.
type closedTerminal struct {
	*fakeTerminalProcess
	closed func()
}

func (p closedTerminal) Close() error {
	p.closed()
	return p.fakeTerminalProcess.Close()
}

// The user has confirmed it. That their browser stops waiting, here while a
// terminal ends, leaves nothing half done.
func TestARemovalGoesOnWithoutTheBrowser(t *testing.T) {
	f := newRemovalFixture(t)
	f.register(t, checkCommand("전체 검사", "true"))
	ctx, leave := context.WithCancel(t.Context())
	f.s.terminals = newTerminalRegistry("daemon", func(_ Workspace, _ string, cols, rows uint16) (terminalProcess, error) {
		process := fakeTerminal(cols, rows)
		return closedTerminal{process, sync.OnceFunc(func() {
			leave()
			time.AfterFunc(50*time.Millisecond, func() { process.wait <- 143 })
		})}, nil
	})
	view := f.terminal(t, f.main)
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/projects/home/removal", strings.NewReader(`{"clear":["terminal:`+view.ID+`"]}`)).WithContext(ctx))
	if w.Code != http.StatusNoContent || ctx.Err() == nil {
		t.Fatalf("%d %s, the browser has gone: %v", w.Code, w.Body, ctx.Err())
	}
	if _, registered := f.left(t); registered || len(listedTerminalIDs(f.s)) != 0 || f.commandsOf(t, "home") != 0 {
		t.Errorf("registered: %v, terminals %v, commands %d", registered, listedTerminalIDs(f.s), f.commandsOf(t, "home"))
	}
}

// What cannot be stored or ended leaves the registration as it is, and nothing
// that waits is lost by the attempt.
func TestARemovalThatFailsTakesNothingAway(t *testing.T) {
	f := newRemovalFixture(t)
	f.schedule(t, "sch_0000000000000001", "아침 점검", f.linked)
	f.insertFor(t, queueID(0), "waiting", f.chat.Key, "home", f.main.ID)
	f.reserve(t)
	refuse := func(table string) (again func()) {
		t.Helper()
		if _, err := f.db.Exec("CREATE TRIGGER refuse BEFORE DELETE ON " + table + " BEGIN SELECT RAISE(ABORT,'refused'); END"); err != nil {
			t.Fatal(err)
		}
		return func() {
			t.Helper()
			if _, err := f.db.Exec("DROP TRIGGER refuse"); err != nil {
				t.Fatal(err)
			}
		}
	}
	// What was reserved for a Worktree that was never made goes first.
	open, again := f.terminal(t, f.main), refuse("managed_worktrees")
	refusedSaying(t, f.confirm(t, "", f.look(t, "")), http.StatusConflict, "Worktree의 상태를 확인하지 못해 등록을 해제하지 않았습니다.")
	if waiting, registered := f.left(t); waiting != 2 || !registered || len(f.s.terminals.active(f.main.ID)) != 1 {
		t.Fatalf("beside a reservation that stays: %d waiting, registered: %v, terminal %s is open: %v", waiting, registered, open.ID, f.s.terminals.active(f.main.ID))
	}
	again()
	f.stays.Store(true)
	view := f.terminal(t, f.linked)

	seen := f.look(t, "")
	refusedSaying(t, f.confirm(t, "", seen), http.StatusConflict, "터미널을 닫지 못해 등록을 해제하지 않았습니다.")
	if waiting, registered := f.left(t); waiting != 2 || !registered {
		t.Fatalf("beside a terminal that stays: %d waiting, registered: %v", waiting, registered)
	}
	if f.s.terminals.lookup(f.linked.ID, view.ID) == nil {
		t.Fatal("the terminal is out of sight while something of it runs")
	}
	f.stays.Store(false)

	for table, workspace := range map[string]string{"projects": "", "workspaces": f.linked.ID} {
		again := refuse(table)
		if w := f.confirm(t, workspace, seen); w.Code/100 == 2 {
			t.Fatalf("a removal from %s that was not stored: %d %s", table, w.Code, w.Body)
		}
		if waiting, registered := f.left(t); waiting != 2 || !registered {
			t.Errorf("a removal from %s that was not stored left %d waiting, registered: %v", table, waiting, registered)
		}
		again()
	}
	if w := f.confirm(t, "", seen); w.Code != http.StatusNoContent {
		t.Fatalf("once it can be: %d %s", w.Code, w.Body)
	}
}

func TestRemovingOnePathLeavesTheOthers(t *testing.T) {
	f := newRemovalFixture(t)
	f.schedule(t, "sch_0000000000000001", "아침 점검", f.main)
	f.schedule(t, "sch_0000000000000002", "저녁 점검", f.linked)
	f.insertFor(t, queueID(0), "waiting", f.chat.Key, "home", f.main.ID)
	stays := f.terminal(t, f.main)
	f.terminal(t, f.linked)
	// The session of another path does not hold this one back.
	f.said.say("/api/session/active", obj{"ses_home": obj{"type": "running"}})
	if w := f.confirm(t, f.linked.ID, f.look(t, f.linked.ID)); w.Code != http.StatusNoContent {
		t.Fatalf("confirming one path: %d %s", w.Code, w.Body)
	}
	f.s.mu.Lock()
	home := f.s.projects["home"]
	f.s.mu.Unlock()
	if len(home.Workspaces) != 1 || home.Workspaces[0].ID != f.main.ID {
		t.Errorf("paths after it: %+v", home.Workspaces)
	}
	if waiting, registered := f.left(t); waiting != 2 || !registered {
		t.Errorf("%d waiting, registered: %v", waiting, registered)
	}
	if got := listedTerminalIDs(f.s); !slices.Equal(got, []string{stays.ID}) {
		t.Errorf("terminals after it: %v", got)
	}
	for _, method := range []string{"GET", "POST"} {
		w := f.call(t, method, "/api/projects/home/removal?workspace="+f.main.ID, map[string]any{"GET": nil, "POST": obj{"workspace": f.main.ID}}[method])
		refusedSaying(t, w, http.StatusConflict, "마지막 작업 경로는 프로젝트 등록 해제를 사용하세요.")
		if w := f.call(t, method, "/api/projects/home/removal?workspace="+f.linked.ID, map[string]any{"GET": nil, "POST": obj{"workspace": f.linked.ID}}[method]); w.Code != http.StatusNotFound {
			t.Errorf("%s of a path that is gone: %d %s", method, w.Code, w.Body)
		}
	}
}

// Looking at it takes as long as the slowest Provider. Meanwhile the Project
// can be used and the Provider be stopped; the removal itself lets nothing new
// begin.
func TestOnlyTheRemovalItselfHoldsTheProject(t *testing.T) {
	f := newRemovalFixture(t)
	for _, tc := range []struct {
		name, method string
		free         bool
	}{{"the look", "GET", true}, {"the removal", "POST", false}} {
		f.said.mu.Lock()
		f.said.asked, f.said.hold = make(chan struct{}, 1), make(chan struct{})
		asked, hold := f.said.asked, f.said.hold
		f.said.mu.Unlock()
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			w, body := httptest.NewRecorder(), strings.NewReader("")
			if tc.method == "POST" {
				body = strings.NewReader(`{"clear":[]}`)
			}
			f.mux.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/projects/home/removal", body))
			answered <- w
		}()
		<-asked
		lock := f.s.projectLock("home")
		free := lock.TryRLock()
		if free {
			lock.RUnlock()
		}
		admission := &f.s.control("native").admission
		stoppable := admission.TryLock()
		if stoppable {
			admission.Unlock()
		}
		if free != tc.free || stoppable != tc.free {
			t.Errorf("during %s the Project can be used: %v, and the Provider be stopped: %v", tc.name, free, stoppable)
		}
		close(hold)
		if w := <-answered; w.Code/100 != 2 {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
}
