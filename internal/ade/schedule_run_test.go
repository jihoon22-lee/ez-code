package ade

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ez-code/internal/tasks"
)

// plan is a schedule that opens a session with every run, with extra fields.
func plan(extra obj) obj {
	body := obj{"project": "home", "provider": "native", "agent": "build", "model": "demo/demo", "text": scheduleText, "repeat": "daily", "minute": 9 * 60}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

// planned makes one in the repository of the fixture.
func (f *assignFixture) planned(t *testing.T, extra obj) schedule {
	t.Helper()
	extra["workspace"] = f.home.Workspaces[0].ID
	return f.create(t, plan(extra))
}

// due moves the clock to the schedule's due time and lets it run.
func (f *assignFixture) due(t *testing.T, id string) schedule {
	t.Helper()
	f.at(time.UnixMilli(f.row(t, id).Next))
	f.step(t)
	f.s.showQueue(t.Context())
	return f.row(t, id)
}

// ended has the sessions that got a prompt be through with it.
func (f *assignFixture) ended(t *testing.T) {
	t.Helper()
	if _, err := f.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) SELECT id,'b','h',id,'accepted' FROM prompt_queue; DELETE FROM prompt_queue"); err != nil {
		t.Fatal(err)
	}
	f.s.showQueue(t.Context())
}

// begins has a session start to work.
func (f *assignFixture) begins(t *testing.T, key string) {
	t.Helper()
	_, native, _ := strings.Cut(key, "~")
	f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution.started", "data": obj{"sessionID": native}})
}

func TestNextInterval(t *testing.T) {
	first := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	for after, want := range map[time.Duration]time.Duration{-time.Hour: 0, -time.Millisecond: 0, 0: 30 * time.Minute, 29 * time.Minute: 30 * time.Minute, 30 * time.Minute: time.Hour, 95 * time.Minute: 2 * time.Hour} {
		if got := nextInterval(first.UnixMilli(), 30, first.Add(after)); !got.Equal(first.Add(want)) {
			t.Errorf("after %v: %v, want %v", after, got.Sub(first), want)
		}
	}
	if !nextInterval(first.UnixMilli(), 0, first).IsZero() {
		t.Error("runs without a step")
	}
}

// v0.11.0 can come back on this registry as it is. It runs every row with
// next>0, and "지금 실행" there sends the text.
func TestOldReleasesDoNotRunWhatTheyDoNotKnow(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "로그인"})
	stored := func(id string) (next, due int64, text, note string) {
		t.Helper()
		if err := f.db.QueryRow("SELECT next,due,text,note FROM prompt_schedules WHERE id=?", id).Scan(&next, &due, &text, &note); err != nil {
			t.Fatal(err)
		}
		return next, due, text, note
	}
	plain := f.planned(t, obj{})
	if next, due, text, note := stored(plain.ID); next != plain.Next || due != 0 || text != scheduleText || note != "" {
		t.Errorf("plain: %d %d %q %q", next, due, text, note)
	}
	for name, extra := range map[string]obj{
		"task": {"task": task.ID, "text": "서버부터"}, "worktree": {"worktree": true}, "variant": {"variant": "high"},
		"interval": {"repeat": "interval", "every": 30}, "runs": {"maxRuns": 3}, "until": {"until": "2027-01-31"},
	} {
		sc := f.planned(t, extra)
		next, due, text, note := stored(sc.ID)
		if next != 0 || due != sc.Next || due == 0 {
			t.Errorf("%s: next %d, due %d, shown %d", name, next, due, sc.Next)
		}
		if name == "task" && (!strings.HasPrefix(text, "# 작업 #1: 로그인\n") || !strings.Contains(text, "서버부터") || note != "서버부터" || sc.Text != "서버부터") {
			t.Errorf("task: %q %q %q", text, note, sc.Text)
		}
		// Edited there, the time it was given there counts.
		if _, err := f.db.Exec("UPDATE prompt_schedules SET next=42 WHERE id=?", sc.ID); err != nil {
			t.Fatal(err)
		}
		if got := f.row(t, sc.ID).Next; got != 42 {
			t.Errorf("%s: next %d", name, got)
		}
	}
	// It becomes a plain one again.
	sc := f.planned(t, obj{"maxRuns": 3})
	sc = decoded[schedule](t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"maxRuns": 0}), http.StatusOK)
	if next, due, _, _ := stored(sc.ID); next != sc.Next || due != 0 {
		t.Errorf("plain again: %d %d, shown %d", next, due, sc.Next)
	}
}

func TestScheduleEveryFewMinutes(t *testing.T) {
	f := newAssignFixture(t)
	start := f.now()
	sc := f.planned(t, obj{"repeat": "interval", "every": 30, "minute": 0})
	if want := start.Add(30 * time.Minute).UnixMilli(); sc.Next != want || sc.At != want {
		t.Fatalf("first run at %d, want %d: %+v", sc.Next, want, sc)
	}
	first := f.due(t, sc.ID)
	if first.LastStatus != "queued" || first.LastSession != "native~ses_new1" || first.Next != sc.Next+30*60_000 || first.Runs != 1 {
		t.Fatalf("first run: %+v", first)
	}
	// Its prompt still waits, then its session works: nothing piles up.
	for range 2 {
		passed := f.due(t, sc.ID)
		if passed.LastStatus != "passed" || !strings.Contains(passed.LastDetail, "아직 실행 중") || passed.Runs != 1 || !passed.Enabled || len(f.opened()) != 1 {
			t.Fatalf("while the session works: %+v", passed)
		}
		f.ended(t)
		f.begins(t, "native~ses_new1")
	}
	f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution.succeeded", "data": obj{"sessionID": "ses_new1"}, "created": float64(time.Now().Add(-time.Minute).UnixMilli())})
	next := f.due(t, sc.ID)
	if next.LastStatus != "queued" || next.LastSession != "native~ses_new2" || next.Next != sc.Next+4*30*60_000 {
		t.Fatalf("the session is through: %+v", next)
	}
	// Runs that were missed do not move the ones that follow.
	f.at(time.UnixMilli(next.Next).Add(100 * time.Minute))
	f.step(t)
	if late := f.row(t, sc.ID); late.LastStatus != "missed" || late.Next != next.Next+4*30*60_000 {
		t.Errorf("after a pause: %+v", late)
	}
	// With a first run of its own.
	at := start.Add(3 * time.Hour).UnixMilli()
	if own := f.planned(t, obj{"repeat": "interval", "every": 60, "at": at, "minute": 0}); own.Next <= f.now().UnixMilli() || (own.Next-at)%3_600_000 != 0 {
		t.Errorf("with a first run: %+v", own)
	}
}

// The session of the work so far stays with a schedule whatever becomes of its
// next run, and a run that is left out names the session it was left out for.
func TestAScheduleKeepsItsLastSession(t *testing.T) {
	f := newAssignFixture(t)
	const first = "native~ses_new1"
	task := f.task(t, tasks.Draft{Title: "작업"})
	sc := f.planned(t, obj{"repeat": "interval", "every": 30, "minute": 0, "task": task.ID, "text": ""})
	shown := func(status scheduleStatus, detail, session string) {
		t.Helper()
		got := decoded[scheduleList](t, f.call(t, "GET", "/api/schedules", nil), http.StatusOK).Schedules[0]
		if got.LastStatus != status || !strings.Contains(got.LastDetail, detail) || got.LastSession != session {
			t.Fatalf("%q %q of %q, want %q %q of %q", got.LastStatus, got.LastDetail, got.LastSession, status, detail, session)
		}
	}
	waits := func(key string, on bool) {
		t.Helper()
		_, native, _ := strings.Cut(key, "~")
		var asked []AttentionRequest
		if on {
			asked = []AttentionRequest{{ID: "per_1", Native: native, Kind: "permission", Title: "shell", Resources: []string{"make"}}}
		}
		f.s.syncAttention(f.p.inWorkspace("home", f.home.Workspaces[0]), asked, true, nil)
	}
	ends := func(key string) {
		t.Helper()
		_, native, _ := strings.Cut(key, "~")
		f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.execution.succeeded", "data": obj{"sessionID": native}, "created": float64(time.Now().Add(-time.Minute).UnixMilli())})
	}
	shown("", "", "")
	f.due(t, sc.ID)
	shown(runQueued, "", first)
	f.ended(t)
	f.begins(t, first)
	f.due(t, sc.ID)
	shown(runPassed, "아직 실행 중", first)

	// Another session has the task as well, and that one waits for the user.
	decoded[assignedTask](t, f.assign(t, task, obj{"requestId": managedRequestID(1), "session": f.chat.Key}), http.StatusOK)
	f.ended(t)
	f.begins(t, f.chat.Key)
	waits(f.chat.Key, true)
	f.due(t, sc.ID)
	shown(runPassed, "응답을 기다리고 있어", f.chat.Key)
	waits(f.chat.Key, false)
	ends(f.chat.Key)
	waits(first, true)
	f.due(t, sc.ID)
	shown(runPassed, "응답을 기다리고 있어", first)
	waits(first, false)
	ends(first)

	// Nobody is in the way any more, but the run does not come about.
	f.lifecycle("starting")
	f.due(t, sc.ID)
	shown(runDeferred, "준비되기를", first)
	if got := f.row(t, sc.ID); got.LastSession != "" {
		t.Errorf("the run that waits is said to have opened %q", got.LastSession)
	}
	f.lifecycle("stopped")
	f.step(t)
	shown(runFailed, "실행 중이 아니라", first)
	f.lifecycle("running")
	f.at(time.UnixMilli(f.row(t, sc.ID).Next).Add(25 * time.Hour))
	f.step(t)
	shown(runMissed, "", first)
	if got := decoded[schedule](t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"title": "이름"}), http.StatusOK); got.LastSession != first {
		t.Errorf("the answer to an edit names %q", got.LastSession)
	}
	f.due(t, sc.ID)
	shown(runQueued, "", "native~ses_new2")

	// The Provider keeps its sessions somewhere else now: none of them is it.
	if _, err := f.db.Exec("UPDATE prompt_schedules SET last_session='',ran=? WHERE id=?", storedKey("elsewhere", first), sc.ID); err != nil {
		t.Fatal(err)
	}
	shown(runQueued, "", "")
}

func TestScheduleEndsByItself(t *testing.T) {
	f := newAssignFixture(t)
	sc := f.planned(t, obj{"maxRuns": 2})
	if got := f.due(t, sc.ID); got.Runs != 1 || !got.Enabled {
		t.Fatalf("after one of two: %+v", got)
	}
	last := f.due(t, sc.ID)
	if last.Runs != 2 || last.Enabled || last.Next != 0 || last.LastStatus != "queued" {
		t.Fatalf("after both: %+v", last)
	}
	patch := func(id string, in obj, code int, sentence string) (out schedule) {
		t.Helper()
		w := f.call(t, "PATCH", "/api/schedules/"+id, in)
		if code != http.StatusOK {
			refusedSaying(t, w, code, sentence)
			return out
		}
		return decoded[schedule](t, w, code)
	}
	// Turned on again, it begins again; a run by hand does not count.
	if again := patch(sc.ID, obj{"enabled": true}, http.StatusOK, ""); again.Runs != 0 || again.Next == 0 {
		t.Errorf("again: %+v", again)
	}
	f.ended(t)
	if w := f.call(t, "POST", "/api/schedules/"+sc.ID+"/run", obj{}); w.Code != http.StatusOK || f.row(t, sc.ID).Runs != 0 {
		t.Errorf("by hand: %d %s", w.Code, w.Body)
	}
	if got := f.due(t, sc.ID); got.Runs != 1 {
		t.Fatalf("%+v", got)
	}
	patch(sc.ID, obj{"maxRuns": 1}, 400, "이미 1번 실행했습니다.")
	patch(sc.ID, obj{"maxRuns": 1001}, 400, "1000번까지")

	// The last day counts, by the Daemon's clock.
	today := f.now().Format(time.DateOnly)
	until := f.planned(t, obj{"until": f.now().AddDate(0, 0, 1).Format(time.DateOnly)})
	if got := f.due(t, until.ID); got.LastStatus != "queued" || got.Enabled || got.Next != 0 {
		t.Errorf("the last day: %+v", got)
	}
	patch(until.ID, obj{"enabled": true}, 400, "종료일까지")
	patch(until.ID, obj{"until": "2026-13-01"}, 400, "종료일을 확인")
	refusedSaying(t, f.call(t, "POST", "/api/schedules", plan(obj{"workspace": f.home.Workspaces[0].ID, "until": today})), 400, "종료일까지")
	// Neither is for a single run.
	once := f.planned(t, obj{"repeat": "once", "at": f.now().Add(time.Hour).UnixMilli(), "maxRuns": 5, "until": today, "every": 30})
	if once.MaxRuns != 0 || once.Until != "" || once.Every != 0 {
		t.Errorf("once: %+v", once)
	}
	for _, every := range []int{0, 4, 10081} {
		refusedSaying(t, f.call(t, "POST", "/api/schedules", plan(obj{"workspace": f.home.Workspaces[0].ID, "repeat": "interval", "every": every})), 400, "5분부터 7일까지")
	}
}

func TestScheduledTask(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "로그인 고치기", Criteria: []string{"시험이 통과한다"}})
	status := func(s string) tasks.Task {
		t.Helper()
		return decoded[tasks.Task](t, f.call(t, "PATCH", "/api/projects/home/tasks/"+task.ID, obj{"status": s}), http.StatusOK)
	}
	refusedSaying(t, f.call(t, "POST", "/api/schedules", plan(obj{"workspace": f.home.Workspaces[0].ID, "task": "tsk_none"})), 400, "맡길 작업을 찾을 수 없습니다.")
	sc := f.planned(t, obj{"task": "1", "text": "서버부터", "variant": "high"})
	if sc.Task != task.ID || sc.Text != "서버부터" {
		t.Fatalf("made: %+v", sc)
	}
	got := f.due(t, sc.ID)
	queued, opened := f.queueRows(t), f.opened()
	if got.LastStatus != "queued" || len(queued) != 1 || !strings.Contains(queued[0].Text, "`ez_task_update`") || !strings.Contains(queued[0].Text, "서버부터") || opened[0]["title"] != "#1 로그인 고치기" || len(f.selected) != 1 {
		t.Fatalf("ran: %+v, queued %+v, opened %+v", got, queued, opened)
	}
	given := f.read(t, task)
	if given.Status != tasks.Doing || assignedKey(given) != got.LastSession || given.History[len(given.History)-1].Actor != tasks.App {
		t.Fatalf("the task: %+v", given)
	}
	// A session the user gave it to works on it.
	f.ended(t)
	decoded[assignedTask](t, f.assign(t, task, obj{"requestId": managedRequestID(1), "session": f.chat.Key}), http.StatusOK)
	f.s.showQueue(t.Context())
	if got = f.due(t, sc.ID); got.LastStatus != "passed" || len(f.opened()) != 1 {
		t.Fatalf("while another works on it: %+v", got)
	}
	f.ended(t)
	status(tasks.Held)
	if got = f.due(t, sc.ID); got.LastStatus != "passed" || !strings.Contains(got.LastDetail, "보류") || !got.Enabled {
		t.Fatalf("on hold: %+v", got)
	}
	// What the user asks for at a certain time is done then.
	once := f.planned(t, obj{"task": task.ID, "text": "", "repeat": "once", "at": f.now().Add(time.Hour).UnixMilli()})
	if once = f.due(t, once.ID); once.LastStatus != "queued" || once.Enabled || f.read(t, task).Status != tasks.Doing {
		t.Fatalf("once: %+v", once)
	}
	f.ended(t)
	status(tasks.Done)
	refusedSaying(t, f.call(t, "POST", "/api/schedules/"+sc.ID+"/run", obj{}), 409, "완료한 작업은")
	if got = f.row(t, sc.ID); !got.Enabled {
		t.Fatalf("a run by hand turned it off: %+v", got)
	}
	if got = f.due(t, sc.ID); got.LastStatus != "ended" || got.Enabled || got.Next != 0 || len(f.opened()) != 2 {
		t.Fatalf("done: %+v", got)
	}
	refusedSaying(t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"enabled": true}), 409, "완료한 작업은")
	status(tasks.Todo)
	decoded[schedule](t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"enabled": true}), http.StatusOK)

	// The task goes: the user hears of it at once, and at the latest when the
	// next run is due.
	select {
	case <-f.c.again: // asked for by what came before
	default:
	}
	if w := f.call(t, "DELETE", "/api/projects/home/tasks/"+task.ID, nil); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	select {
	case <-f.c.again:
	default:
		t.Error("the notices are not looked at again")
	}
	f.c.review(t.Context())
	if notice := f.listedNotice(t, sc.ID); notice == nil || notice.Code != goneTask {
		t.Errorf("notice: %+v", notice)
	}
	if got = f.due(t, sc.ID); got.LastStatus != "failed" || got.Enabled || !strings.Contains(got.LastDetail, "삭제되어") {
		t.Errorf("deleted: %+v", got)
	}
	decoded[schedule](t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"title": "이름"}), http.StatusOK)
	refusedSaying(t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"enabled": true}), 400, "찾을 수 없습니다")
}

// Every run gets a Worktree of its own. One whose session does not come about
// is taken back, so that failures do not use up the places.
func TestScheduleWithAWorktreeForEachRun(t *testing.T) {
	f := newAssignFixture(t)
	task := f.task(t, tasks.Draft{Title: "작업"})
	trees := func() []managedWorkspace {
		t.Helper()
		list, err := f.s.managedTrees.records(t.Context(), f.home.Workspaces[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	refusedSaying(t, f.call(t, "POST", "/api/schedules", obj{"project": "home", "workspace": f.home.Workspaces[0].ID, "session": f.chat.Key, "worktree": true, "text": "x", "repeat": "daily"}), 400, "함께 지정할 수 없습니다")
	sc := f.planned(t, obj{"task": task.ID, "text": "", "worktree": true})
	f.createStatus = http.StatusInternalServerError
	if got := f.due(t, sc.ID); got.LastStatus != "failed" || len(trees()) != 0 {
		t.Fatalf("Native opens no session: %+v, Worktrees %+v", got, trees())
	}
	if branches, err := managedGit(t.Context(), f.repo, "", 1024, "for-each-ref", "--format=%(refname:short)", "refs/heads"); err != nil || string(branches) != "main\n" {
		t.Errorf("branches: %q %v", branches, err)
	}
	f.s.mu.Lock()
	places := len(f.s.projects["home"].Workspaces)
	f.s.mu.Unlock()
	if places != 1 {
		t.Errorf("%d Workspaces", places)
	}
	f.createStatus = 0
	for n := 1; n <= 2; n++ {
		due := f.row(t, sc.ID).Next
		got := f.due(t, sc.ID)
		list := trees()
		branch := "refs/heads/task-1"
		if n > 1 {
			branch = fmt.Sprintf("%s-%d", branch, n)
		}
		if got.LastStatus != "queued" || len(list) != n || list[0].ID != scheduleRunID(sc.ID, due) || list[0].CreatedBranch != branch {
			t.Fatalf("run %d: %+v, Worktrees %+v", n, got, list)
		}
		if row := f.s.sessions[got.LastSession]; row.Workspace != list[0].Workspace {
			t.Errorf("run %d works in %s", n, row.Workspace)
		}
		given := f.read(t, task)
		if link := given.Links[len(given.Links)-1]; link.Kind != tasks.LinkWorkspace && given.Links[len(given.Links)-2].Kind != tasks.LinkWorkspace {
			t.Errorf("links: %+v", given.Links)
		}
		f.ended(t)
	}
}

func TestScheduleCalendar(t *testing.T) {
	f := newAssignFixture(t) // Friday 2026-12-11 08:00 in Seoul
	daily := f.planned(t, obj{"maxRuns": 3})
	weekly := f.planned(t, obj{"repeat": "weekly", "days": 1 << time.Monday, "until": "2026-12-15"})
	often := f.planned(t, obj{"repeat": "interval", "every": 360, "minute": 0})
	f.planned(t, obj{"enabled": false})
	got := decoded[scheduleCalendar](t, f.call(t, "GET", "/api/calendar?from=2026-12-10&to=2026-12-20", nil), http.StatusOK)
	if got.Timezone != "Asia/Seoul" || got.Offset != 540 || got.Now != f.now().UnixMilli() {
		t.Errorf("%+v", got)
	}
	shown := map[string][]string{}
	for _, day := range got.Days {
		shown[day.Schedule] = append(shown[day.Schedule], fmt.Sprintf("%s %s x%d", day.Date, time.UnixMilli(day.At).In(f.loc).Format("15:04"), day.Count))
	}
	if list := strings.Join(shown[daily.ID], ", "); list != "2026-12-11 09:00 x1, 2026-12-12 09:00 x1, 2026-12-13 09:00 x1" {
		t.Errorf("daily: %s", list)
	}
	if list := strings.Join(shown[weekly.ID], ", "); list != "2026-12-14 09:00 x1" {
		t.Errorf("weekly: %s", list)
	}
	if list := shown[often.ID]; len(list) != 10 || list[0] != "2026-12-11 14:00 x2" || list[1] != "2026-12-12 02:00 x4" {
		t.Errorf("every six hours: %v", list)
	}
	if len(shown) != 3 {
		t.Errorf("shown: %v", shown)
	}
	// The month after shows only what is left by then.
	got = decoded[scheduleCalendar](t, f.call(t, "GET", "/api/calendar?from=2027-01-01&to=2027-02-28", nil), http.StatusOK)
	if len(got.Days) != 59 || got.Days[0].Schedule != often.ID || got.Days[0].Count != 4 {
		t.Errorf("%d days, %+v", len(got.Days), got.Days[0])
	}
	// Runs are counted two years ahead; a day after that is no error, it has none.
	got = decoded[scheduleCalendar](t, f.call(t, "GET", "/api/calendar?from=2028-12-01&to=2028-12-31", nil), http.StatusOK)
	if n := len(got.Days); n != 12 || got.Days[n-1].Date != "2028-12-12" {
		t.Errorf("at the end of the two years: %d days, %+v", n, got.Days)
	}
	got = decoded[scheduleCalendar](t, f.call(t, "GET", "/api/calendar?from=2030-01-01&to=2030-01-31", nil), http.StatusOK)
	if len(got.Days) != 0 {
		t.Errorf("after the two years: %+v", got.Days)
	}
	for _, query := range []string{"", "?from=2026-12-01", "?from=2026-12-02&to=2026-12-01", "?from=2026-12-01&to=2027-02-01", "?from=x&to=y"} {
		refusedSaying(t, f.call(t, "GET", "/api/calendar"+query, nil), 400, "달력의 기간")
	}
}
