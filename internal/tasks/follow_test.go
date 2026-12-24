package tasks

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// at is a time of the clock of a testStore, whose looks count seconds.
func at(second int) int64 {
	return time.Date(2026, 12, 24, 9, 0, second, 0, time.Local).UnixMilli()
}

// follow brings the tasks up to date with the runs of sessions.
func (s *testStore) follow(runs map[string]Run) {
	s.t.Helper()
	asked, made := 0, 0
	let := func() (func(), error) { asked++; return func() { made++ }, nil }
	if err := s.Follow(ctx, func(session string) (Run, bool) { r, ok := runs[session]; return r, ok }, let); err != nil || asked != made {
		s.t.Fatal(asked, made, err)
	}
}

// assign gives a task to sessions as the caller of Assign does.
func (s *testStore) assign(t Task, by Actor, sessions ...string) error {
	s.t.Helper()
	for _, key := range sessions {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			s.t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := s.Assign(ctx, tx, here, t.ID, by, Link{Target: key, Label: "세션 " + key}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			s.t.Fatal(err)
		}
	}
	return nil
}

func (s *testStore) assigned(by Actor, in Draft, sessions ...string) Task {
	s.t.Helper()
	task := s.create(user, in)
	if err := s.assign(task, by, sessions...); err != nil {
		s.t.Fatal(err)
	}
	return s.reload(task)
}

// ran writes how a run went into the history of a task, and nothing else.
func (s *testStore) ran(t Task, text string) {
	s.t.Helper()
	err := s.write(ctx, here, app, func(w *txn) (bool, error) {
		return true, w.say(t.ID, Entry{Kind: "run", Text: text})
	})
	if err != nil {
		s.t.Fatal(err)
	}
}

// set makes the clock show a time for the next change.
func (s *testStore) set(second int) {
	s.now = func() time.Time { return time.UnixMilli(at(second)) }
}

// steps is a history in words: what happened, from what to what, and the text.
func steps(history []Entry) []string {
	out := []string{}
	for _, e := range history {
		if e.Kind == "linked" || e.Kind == "unlinked" {
			e.To = ""
		}
		out = append(out, strings.Join(slices.DeleteFunc([]string{e.Kind, e.From, e.To, e.Text}, func(s string) bool { return s == "" }), " "))
	}
	return out
}

func TestAssign(t *testing.T) {
	s := newStore(t)
	for status, want := range map[string][]string{
		Proposed: {"proposed", "accepted proposed doing", "assigned 세션 a"},
		Todo:     {"created", "status todo doing", "assigned 세션 a"},
		Held:     {"created", "status todo held", "status held doing", "assigned 세션 a"},
		Doing:    {"created", "status todo doing", "assigned 세션 a"},
	} {
		for _, by := range []Actor{user, app} {
			task := s.inStatus(status)
			if status == Doing {
				task = s.reload(task)
			}
			if err := s.assign(task, by, "a"); err != nil {
				t.Fatal(err)
			}
			got := s.reload(task)
			if got.Status != Doing || len(got.Links) == 0 || got.Links[len(got.Links)-1].Role != Assigned {
				t.Errorf("%s by %s: %+v", status, by.Kind, got.Row)
			}
			equal(t, status, steps(got.History), want)
			if last := got.History[len(got.History)-1]; last.Actor != by.Kind {
				t.Errorf("%s was assigned by %s", status, last.Actor)
			}
			if edited := got.Revision > task.Revision; edited != (status != Doing) {
				t.Errorf("%s: revision %d after %d", status, got.Revision, task.Revision)
			}
		}
	}
}

// The failures go to the session that has the task now, and to nobody when it
// has gone on to another one.
func TestRetriedIsTheLastSession(t *testing.T) {
	s := newStore(t)
	now := func() (sessions []string) {
		t.Helper()
		list, err := s.Retried(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range list {
			sessions = append(sessions, r.Session)
		}
		return sessions
	}
	task := s.create(user, Draft{Title: "하나", Retry: true})
	other := s.create(user, Draft{Title: "둘"})
	for i, to := range []struct {
		task    Task
		session string
		want    []string
	}{{task, "a", []string{"a"}}, {task, "b", []string{"b"}}, {task, "a", []string{"a"}}, {other, "a", nil}} {
		s.set(100 + i)
		if err := s.assign(s.reload(to.task), user, to.session); err != nil {
			t.Fatal(err)
		}
		if got := now(); !slices.Equal(got, to.want) {
			t.Errorf("after step %d: %q, want %q", i, got, to.want)
		}
	}
}

func TestAssignRefusals(t *testing.T) {
	s := newStore(t)
	done := s.inStatus(Done)
	s.unchanged(func() {
		refused(t, s.assign(done, user, "a"), Limit, "The user marked this task as done. Open it again first.")
		if err := s.assign(Task{Row: Row{ID: "tsk_none"}}, user, "a"); !errors.Is(err, ErrNotFound) {
			t.Error(err)
		}
	})
	var links []Link
	for i := range maxLinks {
		links = append(links, Link{Kind: LinkPR, Target: fmt.Sprint("owner/name#", i+1)})
	}
	full := s.create(user, Draft{Title: "작업", Links: links})
	s.unchanged(func() { refused(t, s.assign(full, user, "a"), Limit, "Take away a link first: there can be 50.") })
	// One it has needs no room.
	must(s.Unlink(ctx, here, full.ID, user, LinkPR, "owner/name#1"))(t)
	for range 2 {
		if err := s.assign(full, user, "a"); err != nil {
			t.Fatal(err)
		}
	}
	// Every run of a schedule brings a session: there the oldest makes room.
	if err := s.assign(full, Actor{Kind: App}, "b"); err != nil {
		t.Fatal(err)
	}
	if got := s.reload(full); len(got.Links) != maxLinks || got.link(LinkSession, "a") >= 0 || got.link(LinkSession, "b") < 0 {
		t.Errorf("links: %+v", got.Links)
	}
	s.unchanged(func() { refused(t, s.assign(full, user, "c"), Limit, "Take away a link first: there can be 50.") })
	// Nothing is left of an assignment whose transaction does not go through.
	task := s.create(user, Draft{Title: "작업"})
	s.unchanged(func() {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Assign(ctx, tx, here, task.ID, user, Link{Target: "a"}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	})
}

// A task that was given away at second 100, in the state of its session at
// different times.
func TestFollow(t *testing.T) {
	working := func(started int) Run { return Run{Working: true, Started: at(started)} }
	over := func(ended int) Run { return Run{Ended: at(ended), Outcome: "succeeded"} }
	created := []string{"created", "status todo doing", "assigned 세션 a"}
	for name, test := range map[string]struct {
		runs   []map[string]Run
		before func(*testStore, Task) // between the assignment and the runs
		status string
		says   []string
	}{
		"nothing yet":        {runs: []map[string]Run{{"a": {}}}, status: Doing},
		"unknown session":    {runs: []map[string]Run{{}}, status: Doing},
		"an older run":       {runs: []map[string]Run{{"a": over(90)}}, status: Doing},
		"at work":            {runs: []map[string]Run{{"a": working(101)}}, status: Doing},
		"over":               {runs: []map[string]Run{{"a": working(101)}, {"a": over(110)}}, status: Review, says: []string{"run succeeded", "status doing review"}},
		"over between looks": {runs: []map[string]Run{{"a": over(110)}}, status: Review, says: []string{"run succeeded", "status doing review"}},
		"told once":          {runs: []map[string]Run{{"a": over(110)}, {"a": over(110)}, {"a": over(110)}}, status: Review, says: []string{"run succeeded", "status doing review"}},
		"goes on":            {runs: []map[string]Run{{"a": over(110)}, {"a": working(210)}}, status: Doing, says: []string{"run succeeded", "status doing review", "status review doing"}},
		"is over again":      {runs: []map[string]Run{{"a": over(110)}, {"a": over(220)}}, status: Review, says: []string{"run succeeded", "status doing review", "run succeeded"}},
		"decided in between": {runs: []map[string]Run{{"a": working(101)}}, before: (*testStore).back, status: Todo, says: []string{"status doing todo"}},
		"decided and over":   {runs: []map[string]Run{{"a": over(160)}}, before: (*testStore).back, status: Review, says: []string{"status doing todo", "run succeeded", "status todo review"}},
		"over, then decided": {runs: []map[string]Run{{"a": over(140)}}, before: (*testStore).back, status: Todo, says: []string{"status doing todo", "run succeeded"}},
		"started after":      {runs: []map[string]Run{{"a": working(160)}}, before: (*testStore).back, status: Doing, says: []string{"status doing todo", "status todo doing"}},
		"held":               {runs: []map[string]Run{{"a": over(160)}}, before: (*testStore).hold, status: Held, says: []string{"status doing held"}},
		"one of two at work": {runs: []map[string]Run{{"a": over(160), "b": working(101)}}, before: (*testStore).second, status: Doing, says: []string{"assigned 세션 b", "run succeeded"}},
		"both through":       {runs: []map[string]Run{{"a": over(160), "b": working(101)}, {"a": over(160), "b": over(170)}}, before: (*testStore).second, status: Review, says: []string{"assigned 세션 b", "run succeeded", "run succeeded", "status doing review"}},
		"taken away":         {runs: []map[string]Run{{"a": over(160)}}, before: (*testStore).take, status: Doing, says: []string{"unlinked 세션 a"}},
		"only linked":        {runs: []map[string]Run{{"x": over(160)}}, before: (*testStore).link, status: Doing, says: []string{"linked 세션 x"}},
		"a linked one is given": {runs: []map[string]Run{{"x": over(155)}, {"x": over(170)}}, before: (*testStore).linkThenAssign, status: Review,
			says: []string{"linked 세션 x", "assigned 세션 x", "run succeeded", "status doing review"}},
		"its session has a new task": {runs: []map[string]Run{{"a": over(160)}}, before: (*testStore).another, status: Doing},
		"and then this one again": {runs: []map[string]Run{{"a": over(170)}}, before: (*testStore).anotherAndBack, status: Review,
			says: []string{"assigned 세션 a", "run succeeded", "status doing review"}},
	} {
		s := newStore(t)
		s.set(100)
		task := s.assigned(user, Draft{Title: "작업"}, "a")
		if test.before != nil {
			s.set(150)
			test.before(s, task)
		}
		s.set(200)
		for _, runs := range test.runs {
			s.follow(runs)
		}
		got := s.reload(task)
		if got.Status != test.status {
			t.Errorf("%s: %s", name, got.Status)
		}
		equal(t, name, steps(got.History), append(created[:len(created):len(created)], test.says...))
	}
}

// Nothing changes, and nobody is asked for leave, when there is no news; a
// change that is refused is made at the next look.
func TestFollowAsksBeforeAChange(t *testing.T) {
	s := newStore(t)
	s.set(100)
	task := s.assigned(user, Draft{Title: "작업"}, "a")
	s.set(200)
	no, runs := errors.New("not now"), map[string]Run{"a": {Working: true, Started: at(101)}}
	look := func(session string) (Run, bool) { return runs[session], true }
	never := func() (func(), error) { t.Error("asked without news"); return func() {}, nil }
	if err := s.Follow(ctx, look, never); err != nil {
		t.Fatal(err)
	}
	runs["a"] = Run{Ended: at(110), Outcome: "failed", Text: "한도 초과"}
	s.unchanged(func() {
		if err := s.Follow(ctx, look, func() (func(), error) { return nil, no }); !errors.Is(err, no) {
			t.Error(err)
		}
	})
	s.follow(runs)
	if got := s.reload(task); got.Status != Review || steps(got.History)[3] != "run failed 한도 초과" {
		t.Errorf("%s %v", got.Status, steps(got.History))
	}
}

func (s *testStore) back(t Task) { s.update(t, user, Change{Status: ptr(Todo)}) }
func (s *testStore) hold(t Task) { s.update(t, bot, Change{Status: ptr(Held)}) }
func (s *testStore) take(t Task) { must(s.Unlink(ctx, here, t.ID, user, LinkSession, "a"))(s.t) }
func (s *testStore) link(t Task) {
	must(s.Link(ctx, here, t.ID, user, Link{Kind: LinkSession, Target: "x", Label: "세션 x"}))(s.t)
}
func (s *testStore) second(t Task) {
	if err := s.assign(t, user, "b"); err != nil {
		s.t.Fatal(err)
	}
}
func (s *testStore) another(Task) { s.assigned(user, Draft{Title: "다음 작업"}, "a") }
func (s *testStore) anotherAndBack(t Task) {
	s.another(t)
	s.set(160)
	if err := s.assign(t, user, "a"); err != nil {
		s.t.Fatal(err)
	}
}
func (s *testStore) linkThenAssign(t Task) {
	s.set(150)
	s.link(t)
	s.set(160)
	if err := s.assign(t, user, "x"); err != nil {
		s.t.Fatal(err)
	}
}

// What went wrong with a run is the text of a program. Agents read it as they
// read what was written for them.
func TestTextOfARun(t *testing.T) {
	s := newStore(t)
	task := s.assigned(user, Draft{Title: "작업"}, "a")
	for i, text := range [][2]string{
		{"실패했다:\n 키 " + madeUp + " 거부", "실패했다: 키 <REDACTED> 거부"},
		{"실패\u200b했다: 키 " + madeUp[:9] + "\u2060" + madeUp[9:], "실패했다: 키 <REDACTED>"},
		{strings.Repeat("끝", 2*maxRun), strings.Repeat("끝", maxRun-1) + "…"},
		{"", ""},
	} {
		s.follow(map[string]Run{"a": {Ended: at(100 + i), Outcome: "failed", Text: text[0]}})
		runs := slices.DeleteFunc(s.reload(task).History, func(e Entry) bool { return e.Kind != "run" })
		if len(runs) != i+1 || runs[i].Text != text[1] || runs[i].To != "failed" {
			t.Errorf("%q is told as %+v", text[0], runs)
		}
	}
}

// The outcome of a check goes to the tasks that are worked on in its folder.
func TestCheck(t *testing.T) {
	s := newStore(t)
	const folder = "/work/task-1"
	tree := Link{Kind: LinkWorkspace, Target: folder, Label: "task-1"}
	s.set(100)
	linked := s.create(user, Draft{Title: "Worktree의 작업", Links: []Link{tree}})
	earlier, given := s.assigned(user, Draft{Title: "먼저 맡은 작업"}, "a"), Task{}
	s.set(110)
	given = s.assigned(user, Draft{Title: "지금 맡은 작업"}, "a")
	open := s.update(s.assigned(user, Draft{Title: "다시 할 일"}, "b"), user, Change{Status: ptr(Todo)})
	others := []Task{earlier, open,
		s.update(s.create(user, Draft{Title: "끝난 작업", Links: []Link{tree}}), user, Change{Status: ptr(Done)}),
		s.update(s.create(user, Draft{Title: "보류한 작업", Links: []Link{tree}}), user, Change{Status: ptr(Held)}),
		s.create(user, Draft{Title: "다른 경로", Links: []Link{{Kind: LinkWorkspace, Target: folder + "-2"}}}),
		s.assigned(user, Draft{Title: "다른 세션"}, "c")}
	asked, made := 0, 0
	let := func() (func(), error) { asked++; return func() { made++ }, nil }
	work, check := Work{Directory: folder, Sessions: []string{"a", "b"}}, Checked{Run: "run_1", Name: "단위\n시험", Outcome: "passed"}
	if told := s.toldOf(func() {
		if err := s.Check(ctx, here, work, check, let); err != nil {
			t.Fatal(err)
		}
	}); len(told) != 1 || asked != 1 || made != 1 {
		t.Fatal(told, asked, made)
	}
	for _, task := range []Task{linked, given} {
		history := s.reload(task).History
		if last := history[len(history)-1]; last.Kind != "check" || last.From != "run_1" || last.To != "passed" || last.Text != "단위 시험" || last.Actor != App {
			t.Errorf("%s: %+v", task.Title, last)
		}
	}
	for _, task := range others {
		if got := s.reload(task); len(got.History) != len(task.History) {
			t.Errorf("%s: %v", got.Title, steps(got.History))
		}
	}
	never := func() (func(), error) { t.Error("asked although no task is about it"); return func() {}, nil }
	no := errors.New("not now")
	s.unchanged(func() {
		if err := s.Check(ctx, here, Work{Directory: "/elsewhere"}, check, never); err != nil {
			t.Error(err)
		}
		if err := s.Check(ctx, "/other", work, check, never); err != nil {
			t.Error(err)
		}
		if err := s.Check(ctx, here, work, check, func() (func(), error) { return nil, no }); !errors.Is(err, no) {
			t.Error(err)
		}
	})
}

// A pull request goes once to the tasks that are worked on where it came from,
// and a task the user has cut it from does not get it back with the same news.
func TestLinkWork(t *testing.T) {
	s := newStore(t)
	const folder = "/work/task-1"
	s.set(100)
	task := s.create(user, Draft{Title: "Worktree의 작업", Links: []Link{{Kind: LinkWorkspace, Target: folder}}})
	other := s.create(user, Draft{Title: "다른 작업"})
	let := func() (func(), error) { return func() {}, nil }
	pull := Link{Kind: LinkPR, Target: "owner/name#12", Label: "로그인 고치기"}
	link := func() {
		if err := s.LinkWork(ctx, here, Work{Directory: folder}, pull, let); err != nil {
			t.Fatal(err)
		}
	}
	if told := s.toldOf(link); len(told) != 1 {
		t.Fatal(told)
	}
	got := s.reload(task)
	if at := slices.IndexFunc(got.Links, func(l Link) bool { return l.Kind == LinkPR }); at < 0 || got.Links[at].Target != pull.Target || got.Links[at].Label != pull.Label {
		t.Error(got.Links)
	}
	if last := got.History[len(got.History)-1]; last.Kind != "linked" || last.To != LinkPR || last.Actor != App {
		t.Errorf("%+v", last)
	}
	if got := s.reload(other); len(got.Links) != 0 {
		t.Error(got.Links)
	}
	s.unchanged(link)
	found, err := s.Linked(ctx, here, LinkPR, []string{pull.Target, "owner/name#13"})
	if err != nil || len(found) != 1 || found[pull.Target] != (Named{task.ID, task.Number, task.Title, task.Status}) {
		t.Error(found, err)
	}
}
