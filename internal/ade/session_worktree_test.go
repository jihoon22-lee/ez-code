package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// openedAnswer is what a page hears of the session it asked for.
type openedAnswer struct {
	Key, Workspace         string
	Queued, ReadOnlyReview bool
}

// openingFixture opens sessions the way a page asks for them.
type openingFixture struct{ *commandsFixture }

func newOpeningFixture(t *testing.T) *openingFixture {
	t.Helper()
	f := &openingFixture{newCommandsFixture(t)}
	f.mux.HandleFunc("POST /api/sessions", f.s.createSessionRoute(context.Background()))
	return f
}

// open asks for a session in "home" under the n-th request ID, 0 for none.
func (f *openingFixture) open(t *testing.T, n int, extra obj) *httptest.ResponseRecorder {
	t.Helper()
	in := obj{"provider": "native", "agent": "build", "model": "demo/demo", "project": "home", "workspace": f.chat.Workspace, "title": "고치기"}
	if n > 0 {
		in["requestId"] = managedRequestID(n)
	}
	for k, v := range extra {
		in[k] = v
	}
	return f.call(t, "POST", "/api/sessions", in)
}

func (f *openingFixture) trees(t *testing.T) []managedWorkspace {
	t.Helper()
	list, err := f.s.managedTrees.records(t.Context(), f.chat.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// A session can begin in a Worktree that is made for it. The Worktree has the
// ID of the request, so a page that got no answer finds it again.
func TestASessionInAWorktreeOfItsOwn(t *testing.T) {
	f := newOpeningFixture(t)
	plain := decoded[openedAnswer](t, f.open(t, 0, nil), 200)
	if plain != (openedAnswer{Key: "native~ses_new1", Workspace: f.chat.Workspace}) || len(f.trees(t)) != 0 {
		t.Fatalf("without one: %+v", plain)
	}

	in := obj{"worktree": obj{}, "text": "고쳐 줘", "variant": "high"}
	got := decoded[openedAnswer](t, f.open(t, 1, in), 200)
	list := f.trees(t)
	if len(list) != 1 || list[0].ID != managedRequestID(1) || list[0].Workspace != got.Workspace || !regexp.MustCompile(`^refs/heads/session-\d{8}-\d{4}$`).MatchString(list[0].CreatedBranch) {
		t.Fatalf("Worktrees: %+v, opened %+v", list, got)
	}
	if dir := str(object(f.opened()[1]["location"])["directory"]); dir != list[0].Directory || f.s.sessions[got.Key].Variant != "high" {
		t.Errorf("the session works in %s: %+v", dir, f.s.sessions[got.Key])
	}
	// Nothing keeps Native from getting the prompt: the page sends it.
	if got.Queued || len(f.queueRows(t)) != 0 {
		t.Errorf("queued: %+v", f.queueRows(t))
	}
	if again := decoded[openedAnswer](t, f.open(t, 1, in), 200); again != got || len(f.opened()) != 2 || len(f.trees(t)) != 1 {
		t.Errorf("asked again: %+v, %d sessions, %d Worktrees", again, len(f.opened()), len(f.trees(t)))
	}
	refusedSaying(t, f.open(t, 1, obj{"worktree": obj{}, "text": "다른 일"}), 409, "다른 요청에 이미 사용했습니다.")

	named := decoded[openedAnswer](t, f.open(t, 2, obj{"worktree": obj{"branch": "fix/login"}}), 200)
	if list = f.trees(t); len(list) != 2 || list[0].Workspace != named.Workspace || list[0].CreatedBranch != "refs/heads/fix/login" {
		t.Errorf("Worktrees: %+v, opened %+v", list, named)
	}
}

// While the Workspace is being prepared Native would not get the first prompt:
// it goes into the queue along with the session, and only once.
func TestTheFirstPromptWaitsForThePreparation(t *testing.T) {
	f := newOpeningFixture(t)
	f.register(t, prepareCommand(`while ! test -e "$EZ_SOURCE_PATH/go"; do sleep 0.01; done`))
	in := obj{"worktree": obj{}, "text": "고쳐 줘"}
	got := decoded[openedAnswer](t, f.open(t, 1, in), 200)
	rows := f.queueOf(t, got.Key)
	if !got.Queued || len(rows) != 1 || rows[0].ID != managedRequestID(1) || rows[0].Text != "고쳐 줘" || rows[0].Reason != "prepare" {
		t.Fatalf("opened %+v, queued %+v", got, rows)
	}
	if again := decoded[openedAnswer](t, f.open(t, 1, in), 200); again != got || len(f.queueRows(t)) != 1 {
		t.Errorf("asked again: %+v, queued %+v", again, f.queueRows(t))
	}
	// Another session beside it, and one that gets no prompt.
	beside := decoded[openedAnswer](t, f.open(t, 2, obj{"workspace": got.Workspace, "text": "나도"}), 200)
	empty := decoded[openedAnswer](t, f.open(t, 3, obj{"workspace": got.Workspace, "text": " \n"}), 200)
	if !beside.Queued || beside.Workspace != got.Workspace || empty.Queued || len(f.queueRows(t)) != 2 {
		t.Errorf("beside it %+v, without a prompt %+v, queued %+v", beside, empty, f.queueRows(t))
	}

	if err := os.WriteFile(filepath.Join(f.repo, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.until(t, "open Worktree", func() bool { return f.s.commands.hold(got.Workspace) == nil })
	f.s.mu.Lock()
	row := f.s.sessions[got.Key]
	row.Attention.Known = true // as a refresh finds it
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	for range 2 { // it goes out, and its row goes once there is a receipt
		f.drain(t, managedRequestID(1))
	}
	if f.native.sent() != 1 {
		t.Fatalf("%d prompts were sent", f.native.sent())
	}
	// The page that lost the answer asks once more: the prompt is out.
	if again := decoded[openedAnswer](t, f.open(t, 1, in), 200); again != got || f.native.sent() != 1 || slices.ContainsFunc(f.queueRows(t), func(q queueItem) bool { return q.ID == managedRequestID(1) }) {
		t.Errorf("asked after it went out: %+v, queued %+v", again, f.queueRows(t))
	}
}

// A page whose connection broke asks again while the first request is at work.
func TestOneSessionForSimultaneousRequests(t *testing.T) {
	f := newOpeningFixture(t)
	arrived, release := f.holdOpening()
	answers := make(chan *httptest.ResponseRecorder, 2)
	ask := func() { answers <- f.open(t, 1, obj{"worktree": obj{}}) }
	go ask()
	<-arrived
	go ask()
	refusedSaying(t, f.open(t, 1, nil), 409, "다른 요청에 이미 사용했습니다.")
	release()
	first, second := decoded[openedAnswer](t, <-answers, 200), decoded[openedAnswer](t, <-answers, 200)
	if first != second || len(f.opened()) != 1 || len(f.trees(t)) != 1 || len(f.s.openings.calls) != 0 {
		t.Errorf("%+v and %+v, %d sessions, %d Worktrees", first, second, len(f.opened()), len(f.trees(t)))
	}
}

// What was made for a session that did not come about goes again.
func TestNothingStaysOfASessionThatCouldNotOpen(t *testing.T) {
	f := newOpeningFixture(t)
	f.register(t, prepareCommand("sleep 60"))
	nothing := func(n int) {
		t.Helper()
		if list := f.trees(t); len(list) != 0 {
			t.Errorf("Worktrees: %+v", list)
		}
		if _, err := os.Lstat(managedDir(managedRequestID(n), false)); !os.IsNotExist(err) {
			t.Errorf("the folder: %v", err)
		}
		if out, err := exec.Command("git", "-C", f.repo, "for-each-ref", "--format=%(refname)", "refs/heads").Output(); err != nil || string(out) != "refs/heads/main\n" {
			t.Errorf("branches: %s %v", out, err)
		}
	}
	// What it cannot have shows before there is a Worktree.
	refusedSaying(t, f.open(t, 1, obj{"worktree": obj{}, "model": "demo/none"}), 400, "모델과 Agent 모드")
	nothing(1)
	refusedSaying(t, f.open(t, 2, obj{"worktree": obj{"branch": "main"}}), 409, "이미 있는 브랜치")
	nothing(2)
	in := obj{"worktree": obj{}, "text": "고쳐 줘"}
	f.createStatus = http.StatusInternalServerError
	if w := f.open(t, 3, in); w.Code != http.StatusBadGateway {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	nothing(3)
	f.createStatus = 0

	// The queue is full.
	if _, err := f.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO prompt_queue(`+queueColumns+`,position) SELECT 'full'||i,'s'||i,'home','w','e','g','t','waiting',1,1 FROM n`, queueLimit); err != nil {
		t.Fatal(err)
	}
	refusedSaying(t, f.open(t, 4, in), 409, "대기열 한도에 도달했습니다.")
	nothing(4)
	if gone := f.deletedSessions(); len(gone) != 1 || gone[0] != "ses_new1" || f.listed("native~ses_new1") {
		t.Errorf("deleted %v", gone)
	}
	if _, err := f.db.Exec("DELETE FROM prompt_queue"); err != nil {
		t.Fatal(err)
	}
	// Native had said no: the page asks the same again, and now gets it.
	if got := decoded[openedAnswer](t, f.open(t, 3, in), 200); !got.Queued || len(f.trees(t)) != 1 {
		t.Errorf("the next one: %+v", got)
	}
}

// A store that fails for a moment costs neither the message nor a second
// session: the page asks the same once more.
func TestTheSameRequestAfterTheStoreFailed(t *testing.T) {
	f := newOpeningFixture(t)
	f.register(t, prepareCommand("sleep 60"))
	in := obj{"worktree": obj{}, "text": "고쳐 줘"}
	fails := func(when string) {
		t.Helper()
		if _, err := f.db.Exec("CREATE TRIGGER fails BEFORE " + when + " BEGIN SELECT RAISE(ABORT,'disk full'); END"); err != nil {
			t.Fatal(err)
		}
	}
	works := func() {
		t.Helper()
		if _, err := f.db.Exec("DROP TRIGGER fails"); err != nil {
			t.Fatal(err)
		}
	}

	// The message could not be queued: the session went again.
	fails("INSERT ON prompt_queue")
	refusedSaying(t, f.open(t, 1, in), 503, "첫 메시지를 대기열에 넣지 못했습니다.")
	if f.listed("native~ses_new1") || len(f.trees(t)) != 0 {
		t.Errorf("it stays behind: %+v", f.trees(t))
	}
	works()
	got := decoded[openedAnswer](t, f.open(t, 1, in), 200)
	if got.Key != "native~ses_new2" || !got.Queued || len(f.queueOf(t, got.Key)) != 1 {
		t.Errorf("%+v, queue %+v", got, f.queueOf(t, got.Key))
	}

	// That of another session could not either, and Native did not take it back.
	fails("INSERT ON prompt_queue")
	f.native.keeps = true
	refusedSaying(t, f.open(t, 2, in), 503, "첫 메시지를 대기열에 넣지 못했습니다.")
	works()
	if got = decoded[openedAnswer](t, f.open(t, 2, in), 200); got.Key != "native~ses_new3" || !got.Queued || len(f.opened()) != 3 {
		t.Errorf("%+v, %d sessions opened", got, len(f.opened()))
	}

	// Which session it was could not be written down: it is in the list, and
	// the same request does not open another.
	fails("UPDATE OF session ON work_requests")
	refusedSaying(t, f.open(t, 3, in), 503, "세션 목록에서 확인하세요.")
	works()
	refusedSaying(t, f.open(t, 3, in), 409, "세션 목록을 확인하세요.")
	if !f.listed("native~ses_new4") || len(f.opened()) != 4 || len(f.trees(t)) != 3 {
		t.Errorf("%d sessions opened, %d Worktrees", len(f.opened()), len(f.trees(t)))
	}
}

func TestWhatASessionCannotOpenWith(t *testing.T) {
	f := newOpeningFixture(t)
	for name, test := range map[string]struct {
		request  int
		in       obj
		sentence string
	}{
		"a Worktree without an ID":                {0, obj{"worktree": obj{}}, "세션 생성 요청 번호를 확인하세요."},
		"a prompt without an ID":                  {0, obj{"text": "고쳐 줘"}, "세션 생성 요청 번호를 확인하세요."},
		"a review in a Worktree":                  {1, obj{"worktree": obj{}, "reviewSource": f.chat.Key}, "읽기 전용 리뷰에는"},
		"a review with a prompt":                  {1, obj{"text": "고쳐 줘", "reviewSource": f.chat.Key}, "읽기 전용 리뷰에는"},
		"a prompt that is too long for the queue": {1, obj{"text": strings.Repeat("a", queueTextLimit+1)}, "대기 메시지 길이를 확인하세요."},
	} {
		t.Run(name, func(t *testing.T) { refusedSaying(t, f.open(t, test.request, test.in), 400, test.sentence) })
	}
	if len(f.opened()) != 0 || len(f.trees(t)) != 0 {
		t.Errorf("%d sessions, %d Worktrees", len(f.opened()), len(f.trees(t)))
	}
	// The longest one fits into the request, whatever it is made of.
	decoded[openedAnswer](t, f.open(t, 1, obj{"text": strings.Repeat("\n", queueTextLimit)}), 200)

	// The receipts an earlier version left are still those of their requests.
	if raw, err := json.Marshal(sessionRequest{}); err != nil || strings.Contains(string(raw), "Worktree") || strings.Contains(string(raw), "Text") {
		t.Errorf("%s %v", raw, err)
	}
}
