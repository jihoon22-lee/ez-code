package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// scheduleFixture is the queue fixture (one idle session native~s1 whose
// Native records what it is sent) with a running Provider control, a Native
// that also opens sessions, a release admission, and the schedule routes on
// the fixture's mux. The scheduler's clock is the fixture's, in Asia/Seoul.
type scheduleFixture struct {
	*queueFixture
	c    *scheduler
	gate *releaseAdmission
	loc  *time.Location

	mu    sync.Mutex
	clock time.Time

	// What POST /api/session was sent, and what it answers (0 opens one).
	created      []obj
	createStatus int
	// The models sessions were set to after they were opened.
	selected []obj
	// When set, POST /api/session waits for it to close (or a value) before
	// it answers, after telling opening that it arrived.
	hold    chan struct{}
	opening chan struct{}
}

const scheduleText = "매일 아침 빌드 상태를 확인해 줘 sched-marker-7f3a"

func newScheduleFixture(t *testing.T) *scheduleFixture {
	t.Helper()
	q := newQueueFixture(t)
	f := &scheduleFixture{queueFixture: q}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/session" {
			f.openNative(w, r)
			return
		}
		if id, ok := strings.CutSuffix(r.URL.Path, "/model"); ok && r.Method == http.MethodPost {
			var body obj
			_ = json.NewDecoder(r.Body).Decode(&body)
			q.native.mu.Lock()
			defer q.native.mu.Unlock()
			f.selected = append(f.selected, obj{"session": strings.TrimPrefix(id, "/api/session/"), "model": body["model"]})
			w.WriteHeader(http.StatusNoContent)
			return
		}
		q.native.serve(w, r)
	}))
	t.Cleanup(srv.Close)
	q.p.address, q.p.client = srv.URL, srv.Client()
	q.s.controls = map[string]*providerControl{q.p.ID: {config: q.p.Config, lifecycle: "running"}}
	gate, err := openReleaseAdmission(q.db)
	if err != nil {
		t.Fatal(err)
	}
	f.loc, err = time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	f.clock = time.Date(2026, 12, 11, 8, 0, 0, 0, f.loc)
	f.gate = gate
	f.c = f.scheduler(f.clock)
	q.s.schedules = f.c
	f.c.routes(q.mux)
	return f
}

// scheduler is a scheduler on the fixture's registry, as a Daemon started at
// started would have it.
func (f *scheduleFixture) scheduler(started time.Time) *scheduler {
	c := newScheduler(f.s, f.db, f.gate)
	c.loc, c.zone, c.now, c.started = f.loc, "Asia/Seoul", f.now, started
	return c
}

func (f *scheduleFixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *scheduleFixture) at(t time.Time) {
	f.mu.Lock()
	f.clock = t
	f.mu.Unlock()
}

func (f *scheduleFixture) openNative(w http.ResponseWriter, r *http.Request) {
	var body obj
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.native.mu.Lock()
	hold, opening := f.hold, f.opening
	f.native.mu.Unlock()
	if hold != nil {
		select {
		case opening <- struct{}{}:
		default:
		}
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	if f.createStatus != 0 {
		w.WriteHeader(f.createStatus)
		return
	}
	f.created = append(f.created, body)
	id := str(body["id"]) // a review brings its own
	if id == "" {
		id = fmt.Sprintf("ses_new%d", len(f.created))
	}
	f.native.sessions[id] = true
	body["id"] = id
	if f.native.opened == nil {
		f.native.opened = map[string]obj{}
	}
	f.native.opened[id] = body
	_ = json.NewEncoder(w).Encode(obj{"data": body})
}

// holdOpening makes POST /api/session wait until the returned function is
// called; arrived receives once for each request that waits.
func (f *scheduleFixture) holdOpening() (arrived <-chan struct{}, release func()) {
	hold, opening := make(chan struct{}), make(chan struct{}, 8)
	f.native.mu.Lock()
	f.hold, f.opening = hold, opening
	f.native.mu.Unlock()
	var once sync.Once
	return opening, func() {
		once.Do(func() {
			f.native.mu.Lock()
			f.hold = nil
			f.native.mu.Unlock()
			close(hold)
		})
	}
}

// step is one step of the loop, with the runs it started carried to their
// end; it returns the wait the loop would take.
func (f *scheduleFixture) step(t *testing.T) time.Duration {
	t.Helper()
	wait := f.c.step(t.Context())
	f.c.settleRuns()
	return wait
}

// deletedSessions is what Native was asked to delete.
func (f *scheduleFixture) deletedSessions() []string {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	return append([]string(nil), f.native.deleted...)
}

func (f *scheduleFixture) listed(key string) bool {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	_, ok := f.s.sessions[key]
	return ok
}

func (f *scheduleFixture) opened() []obj {
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	return append([]obj(nil), f.created...)
}

func (f *scheduleFixture) call(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(method, path, reader))
	return w
}

func (f *scheduleFixture) create(t *testing.T, body obj) schedule {
	t.Helper()
	w := f.call(t, http.MethodPost, "/api/schedules", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", w.Code, w.Body)
	}
	var sc schedule
	if err := json.Unmarshal(w.Body.Bytes(), &sc); err != nil {
		t.Fatal(err)
	}
	return sc
}

func (f *scheduleFixture) row(t *testing.T, id string) schedule {
	t.Helper()
	sc, err := f.c.get(context.Background(), id)
	if err != nil {
		t.Fatalf("schedule %s: %v", id, err)
	}
	return sc
}

func (f *scheduleFixture) queueRows(t *testing.T) []queueItem {
	t.Helper()
	rows, err := f.db.Query("SELECT " + queueColumns + " FROM prompt_queue ORDER BY position,session,id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []queueItem
	for rows.Next() {
		q, err := scanQueue(rows)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, q)
	}
	return out
}

func (f *scheduleFixture) events(code string) []diagEvent {
	var out []diagEvent
	for _, e := range f.s.diag.recent(diagEventLimit) {
		if e.Code == code {
			out = append(out, e)
		}
	}
	return out
}

func (f *scheduleFixture) watermark() int64 { return f.gate.watermark.Load() }

func (f *scheduleFixture) freeze(t *testing.T) {
	t.Helper()
	f.gate.gate.Lock()
	f.gate.holder = strings.Repeat("ab", 32)
	f.gate.gate.Unlock()
}

func (f *scheduleFixture) thaw(t *testing.T) {
	t.Helper()
	f.gate.gate.Lock()
	f.gate.holder = ""
	f.gate.gate.Unlock()
}

func (f *scheduleFixture) lifecycle(phase string) {
	f.s.mu.Lock()
	f.s.controls[f.p.ID].lifecycle = phase
	f.s.mu.Unlock()
}

// sessionSchedule is a daily 09:00 schedule for native~s1, with extra fields.
func sessionSchedule(extra obj) obj {
	body := obj{"project": "proj", "workspace": "ws", "session": "native~s1", "text": scheduleText, "repeat": "daily", "minute": 9 * 60}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

// newSessionSchedule opens a session of its own on every run.
func newSessionSchedule(extra obj) obj {
	body := obj{"project": "proj", "workspace": "ws", "provider": "native", "agent": "build", "model": "demo/demo", "title": "야간 점검", "text": scheduleText, "repeat": "daily", "minute": 9 * 60}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func seoul(t *testing.T, f *scheduleFixture, day, hour, minute, second int) time.Time {
	t.Helper()
	return time.Date(2026, 12, day, hour, minute, second, 0, f.loc)
}

// ---- next run ----

func TestScheduleNextRunFollowsTheRepeat(t *testing.T) {
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-11 is a Friday.
	friday := func(hour, minute int) time.Time { return time.Date(2026, 12, 11, hour, minute, 0, 0, seoul) }
	day := func(d, hour, minute int) time.Time { return time.Date(2026, 12, d, hour, minute, 0, 0, seoul) }
	const mon, wed, sun = 1 << time.Monday, 1 << time.Wednesday, 1 << time.Sunday
	for _, tc := range []struct {
		name          string
		repeat        scheduleRepeat
		days, minute  int
		after, expect time.Time
	}{
		{"daily, later today", repeatDaily, 0, 9 * 60, friday(8, 0), day(11, 9, 0)},
		{"daily, the time itself is not after", repeatDaily, 0, 9 * 60, friday(9, 0), day(12, 9, 0)},
		{"daily at midnight", repeatDaily, 0, 0, friday(23, 59), day(12, 0, 0)},
		{"daily at the last minute", repeatDaily, 0, 23*60 + 59, friday(23, 59), day(12, 23, 59)},
		{"weekdays from Friday evening skip the weekend", repeatWeekdays, 0, 18*60 + 30, friday(18, 30), day(14, 18, 30)},
		{"weekdays on a weekday morning", repeatWeekdays, 0, 18*60 + 30, friday(7, 0), day(11, 18, 30)},
		{"weekly Monday and Wednesday from Friday", repeatWeekly, mon | wed, 7 * 60, friday(12, 0), day(14, 7, 0)},
		{"weekly Monday and Wednesday from Monday after the time", repeatWeekly, mon | wed, 7 * 60, day(14, 8, 0), day(16, 7, 0)},
		{"weekly Sunday from Sunday after the time is a week away", repeatWeekly, sun, 9 * 60, day(13, 9, 30), day(20, 9, 0)},
		{"weekly Friday from Friday after the time is a week away", repeatWeekly, 1 << time.Friday, 9 * 60, friday(9, 0), day(18, 9, 0)},
		{"weekly every day is daily", repeatWeekly, 1<<7 - 1, 9 * 60, friday(10, 0), day(12, 9, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextRun(tc.repeat, tc.days, tc.minute, tc.after, seoul); !got.Equal(tc.expect) {
				t.Fatalf("nextRun = %s, want %s", got, tc.expect)
			}
		})
	}
	if got := nextRun("hourly", 0, 0, friday(8, 0), seoul); !got.IsZero() {
		t.Fatalf("an unknown repeat ran at %s", got)
	}
	c := &scheduler{loc: seoul}
	if next, on := c.following(schedule{Repeat: repeatOnce, At: friday(9, 0).UnixMilli()}, friday(9, 1)); next != 0 || on {
		t.Fatalf("a once schedule after its run = %d %v, want done", next, on)
	}
}

// Every calendar day has one candidate time, so DST neither skips nor
// doubles a day: the clocks skip 02:30 on 2026-03-08 and repeat 01:30 on
// 2026-11-01 in New York.
func TestScheduleNextRunKeepsOneRunPerLocalDayAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		repeat scheduleRepeat
		days   int
		minute int
		from   time.Time
		dates  []string
	}{
		{"spring forward, a skipped time", repeatDaily, 0, 2*60 + 30, time.Date(2026, 3, 6, 12, 0, 0, 0, ny),
			[]string{"2026-03-07", "2026-03-08", "2026-03-09", "2026-03-10"}},
		{"spring forward, an ordinary time", repeatDaily, 0, 9 * 60, time.Date(2026, 3, 6, 12, 0, 0, 0, ny),
			[]string{"2026-03-07", "2026-03-08", "2026-03-09"}},
		{"fall back, a repeated time", repeatDaily, 0, 60 + 30, time.Date(2026, 10, 30, 12, 0, 0, 0, ny),
			[]string{"2026-10-31", "2026-11-01", "2026-11-02", "2026-11-03"}},
		{"weekly Sunday over both changes", repeatWeekly, 1 << time.Sunday, 2*60 + 30, time.Date(2026, 3, 2, 12, 0, 0, 0, ny),
			[]string{"2026-03-08", "2026-03-15"}},
		{"weekdays over the spring change", repeatWeekdays, 0, 2*60 + 30, time.Date(2026, 3, 6, 12, 0, 0, 0, ny),
			[]string{"2026-03-09", "2026-03-10"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := tc.from
			for _, want := range tc.dates {
				next := nextRun(tc.repeat, tc.days, tc.minute, after, ny)
				if !next.After(after) {
					t.Fatalf("nextRun(%s) = %s, not after", after, next)
				}
				if got := next.In(ny).Format(time.DateOnly); got != want {
					t.Fatalf("after %s the run is on %s (%s), want %s", after.In(ny), got, next.In(ny), want)
				}
				t.Logf("%s -> %s", after.In(ny).Format(time.DateTime+" MST"), next.In(ny).Format(time.DateTime+" MST"))
				after = next
			}
		})
	}
	// The pinned instants: time.Date puts the skipped 02:30 on its EST side
	// (01:30 EST, 06:30Z) and the repeated 01:30 on its first, EDT side.
	if got := nextRun(repeatDaily, 0, 2*60+30, time.Date(2026, 3, 7, 12, 0, 0, 0, ny), ny); !got.Equal(time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC)) {
		t.Fatalf("the skipped 02:30 ran at %s", got.UTC())
	}
	first := nextRun(repeatDaily, 0, 60+30, time.Date(2026, 10, 31, 12, 0, 0, 0, ny), ny)
	if !first.Equal(time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)) {
		t.Fatalf("the repeated 01:30 ran at %s", first.UTC())
	}
	// Between the two 01:30s (a schedule made at 01:45 EDT) the next run is
	// the next day's, never the second 01:30 of the same day.
	between := time.Date(2026, 11, 1, 5, 45, 0, 0, time.UTC)
	if got := nextRun(repeatDaily, 0, 60+30, between, ny); got.In(ny).Format(time.DateOnly) != "2026-11-02" {
		t.Fatalf("from between the two 01:30s the run is at %s", got.In(ny))
	}
}

func TestScheduleRunIDsAreStableQueueIDs(t *testing.T) {
	a := scheduleRunID("sch_0123456789abcdef", 1_765_000_000_000)
	if !validPromptID(a) || a != scheduleRunID("sch_0123456789abcdef", 1_765_000_000_000) {
		t.Fatalf("run ID %q is not a stable queue ID", a)
	}
	if a == scheduleRunID("sch_0123456789abcdef", 1_765_000_060_000) || a == scheduleRunID("sch_0123456789abcdee", 1_765_000_000_000) {
		t.Fatal("two runs share an ID")
	}
}

func TestScheduleZoneNameIsTheHostZoneWhenItMatches(t *testing.T) {
	// The zone Go reads from the host is called "Local"; only the host can
	// say its name.
	local := time.FixedZone("Local", 9*3600)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	t.Setenv("TZ", "Asia/Seoul")
	if got := zoneName(local, now); got != "Asia/Seoul" {
		t.Fatalf("zone name = %q", got)
	}
	t.Setenv("TZ", ":/usr/share/zoneinfo/Asia/Seoul")
	if got := zoneName(local, now); got != "Asia/Seoul" {
		t.Fatalf("zone name from a path = %q", got)
	}
	// A name whose offsets differ from the zone in use is not given.
	t.Setenv("TZ", "America/New_York")
	if got := zoneName(local, now); got != "" {
		t.Fatalf("a mismatching zone was named %q", got)
	}
	t.Setenv("TZ", "../../etc/passwd")
	if got := zoneName(local, now); got != "" {
		t.Fatalf("a malformed TZ was named %q", got)
	}
	t.Setenv("TZ", "")
	if got := zoneName(time.UTC, now); got != "UTC" {
		t.Fatalf("an empty TZ named %q", got)
	}
	// A zone that has a name of its own keeps it.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "Asia/Seoul")
	if got := zoneName(ny, now); got != "America/New_York" {
		t.Fatalf("a named zone = %q", got)
	}
}

// ---- API ----

func TestScheduleAPICreatesListsEditsAndDeletes(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(obj{"title": "  아침 빌드 확인  "}))
	if !scheduleIDPattern.MatchString(sc.ID) || sc.Title != "아침 빌드 확인" || !sc.Enabled || sc.Repeat != repeatDaily || sc.Provider != "" {
		t.Fatalf("created %+v", sc)
	}
	if want := seoul(t, f, 11, 9, 0, 0).UnixMilli(); sc.Next != want {
		t.Fatalf("next = %d, want %d", sc.Next, want)
	}
	w := f.call(t, http.MethodGet, "/api/schedules", nil)
	var list struct {
		Timezone  string     `json:"timezone"`
		Offset    int        `json:"offset"`
		Now       int64      `json:"now"`
		Schedules []schedule `json:"schedules"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != 200 {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	if list.Timezone != "Asia/Seoul" || list.Offset != 540 || list.Now != f.now().UnixMilli() || len(list.Schedules) != 1 || list.Schedules[0] != sc {
		t.Fatalf("list = %+v", list)
	}

	// Editing the text keeps the due time; the time of day moves it.
	w = f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"text": "바뀐 메시지"})
	if w.Code != 200 || f.row(t, sc.ID).Next != sc.Next || f.row(t, sc.ID).Text != "바뀐 메시지" {
		t.Fatalf("text edit = %d %s", w.Code, w.Body)
	}
	if w = f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"minute": 7 * 60}); w.Code != 200 {
		t.Fatalf("time edit = %d %s", w.Code, w.Body)
	}
	if got, want := f.row(t, sc.ID).Next, seoul(t, f, 12, 7, 0, 0).UnixMilli(); got != want {
		t.Fatalf("after the time edit next = %d, want %d", got, want)
	}
	// Off has no due time; on again counts from now.
	if w = f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"enabled": false}); w.Code != 200 || f.row(t, sc.ID).Next != 0 || f.row(t, sc.ID).Enabled {
		t.Fatalf("turning off = %d %s", w.Code, w.Body)
	}
	f.at(seoul(t, f, 12, 7, 30, 0))
	if w = f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"enabled": true}); w.Code != 200 || f.row(t, sc.ID).Next != seoul(t, f, 13, 7, 0, 0).UnixMilli() {
		t.Fatalf("turning on = %d %s", w.Code, w.Body)
	}
	// Weekly with days, then a once schedule.
	if w = f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"repeat": "weekly", "days": 1 << time.Wednesday}); w.Code != 200 || f.row(t, sc.ID).Next != seoul(t, f, 16, 7, 0, 0).UnixMilli() {
		t.Fatalf("weekly = %d %s %+v", w.Code, w.Body, f.row(t, sc.ID))
	}
	at := seoul(t, f, 24, 9, 0, 0).UnixMilli()
	if w = f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"repeat": "once", "at": at}); w.Code != 200 {
		t.Fatalf("once = %d %s", w.Code, w.Body)
	}
	if got := f.row(t, sc.ID); got.Next != at || got.Days != 0 || got.Minute != 0 {
		t.Fatalf("once = %+v", got)
	}
	if w = f.call(t, http.MethodDelete, "/api/schedules/"+sc.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body)
	}
	for _, method := range []string{http.MethodDelete, http.MethodPatch} {
		if w = f.call(t, method, "/api/schedules/"+sc.ID, obj{"text": "x"}); w.Code != 404 || !strings.Contains(w.Body.String(), "예약을 찾을 수 없습니다.") {
			t.Fatalf("%s of a deleted schedule = %d %s", method, w.Code, w.Body)
		}
	}
	if w = f.call(t, http.MethodPost, "/api/schedules/../run", nil); w.Code == 200 {
		t.Fatal("a malformed ID ran")
	}
}

func TestScheduleAPIValidation(t *testing.T) {
	f := newScheduleFixture(t)
	past := seoul(t, f, 11, 7, 0, 0).UnixMilli()
	for _, tc := range []struct {
		name    string
		body    obj
		status  int
		message string
	}{
		{"unknown field", sessionSchedule(obj{"cron": "* * * * *"}), 400, "요청 형식을 확인하세요."},
		{"blank text", sessionSchedule(obj{"text": " \n "}), 400, "예약할 메시지 길이를 확인하세요."},
		{"text too long", sessionSchedule(obj{"text": strings.Repeat("a", scheduleTextBytes+1)}), 400, "예약할 메시지 길이를 확인하세요."},
		{"title too long", sessionSchedule(obj{"title": strings.Repeat("a", scheduleTitleBytes+1)}), 400, scheduleTitleTooLong},
		// 81 syllables are 243 bytes: more than a session's name holds.
		{"title too long in Korean", newSessionSchedule(obj{"title": strings.Repeat("가", scheduleTitleBytes/3+1)}), 400, scheduleTitleTooLong},
		{"title with a line break", sessionSchedule(obj{"title": "첫 줄\n둘째 줄"}), 400, "예약 이름은 한 줄로 입력하세요."},
		{"unknown repeat", sessionSchedule(obj{"repeat": "hourly"}), 400, "반복 방식을 확인하세요."},
		{"minute out of the day", sessionSchedule(obj{"minute": 24 * 60}), 400, "실행 시각을 확인하세요."},
		{"negative minute", sessionSchedule(obj{"minute": -1}), 400, "실행 시각을 확인하세요."},
		{"weekly without days", sessionSchedule(obj{"repeat": "weekly", "days": 0}), 400, "요일을 하나 이상 고르세요."},
		{"weekly with a day past Saturday", sessionSchedule(obj{"repeat": "weekly", "days": 1 << 7}), 400, "요일을 하나 이상 고르세요."},
		{"once in the past", sessionSchedule(obj{"repeat": "once", "at": past}), 400, "실행 시각이 이미 지났습니다. 앞으로의 시각을 고르세요."},
		{"once without a time", sessionSchedule(obj{"repeat": "once"}), 400, "실행 시각을 확인하세요."},
		{"once far away", sessionSchedule(obj{"repeat": "once", "at": f.now().AddDate(11, 0, 0).UnixMilli()}), 400, "실행 시각을 확인하세요."},
		{"unknown project", sessionSchedule(obj{"project": "other"}), 400, "등록된 프로젝트와 작업 경로를 선택하세요."},
		{"unknown workspace", sessionSchedule(obj{"workspace": "other"}), 400, "등록된 프로젝트와 작업 경로를 선택하세요."},
		{"unknown session", sessionSchedule(obj{"session": "native~gone"}), 400, "예약할 세션을 찾을 수 없습니다."},
		{"session and new-session settings", sessionSchedule(obj{"model": "demo/demo"}), 400, "대상 세션과 새 세션 설정을 함께 지정할 수 없습니다."},
		{"unknown provider", newSessionSchedule(obj{"provider": "other"}), 400, "등록된 Provider를 선택하세요."},
		{"model not offered", newSessionSchedule(obj{"model": "demo/other"}), 400, "사용 가능한 모델과 Agent 모드를 다시 선택하세요."},
		{"agent not offered", newSessionSchedule(obj{"agent": "plan"}), 400, "사용 가능한 모델과 Agent 모드를 다시 선택하세요."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := f.call(t, http.MethodPost, "/api/schedules", tc.body)
			if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.message {
				t.Fatalf("= %d %q, want %d %q", w.Code, w.Body, tc.status, tc.message)
			}
		})
	}
	// The session's own project and workspace.
	f.s.mu.Lock()
	f.s.projects["proj"] = Project{ID: "proj", Directory: f.dir, Workspaces: []Workspace{{ID: "ws", Directory: f.dir}, {ID: "ws2", Directory: f.dir}}}
	f.s.mu.Unlock()
	if w := f.call(t, http.MethodPost, "/api/schedules", sessionSchedule(obj{"workspace": "ws2"})); w.Code != 400 || !strings.Contains(w.Body.String(), "세션의 프로젝트와 작업 경로를 확인하세요.") {
		t.Fatalf("a session of another workspace = %d %s", w.Code, w.Body)
	}
	// A read-only review session takes no prompts of its own.
	f.s.mu.Lock()
	review := f.s.sessions["native~s1"]
	review.ReadOnlyReview = true
	f.s.sessions[review.Key] = review
	f.s.mu.Unlock()
	if w := f.call(t, http.MethodPost, "/api/schedules", sessionSchedule(nil)); w.Code != 400 || strings.TrimSpace(w.Body.String()) != "읽기 전용 리뷰 세션에는 예약할 수 없습니다." {
		t.Fatalf("a read-only review session = %d %s", w.Code, w.Body)
	}
	review.ReadOnlyReview = false
	f.s.mu.Lock()
	f.s.sessions[review.Key] = review
	f.s.mu.Unlock()
	// Nor an archived session or a sub-agent's: the screen leaves them out
	// of its choices, and the Daemon refuses them as well.
	for _, tc := range []struct {
		name    string
		change  func(*Session)
		message string
	}{
		{"an archived session", func(row *Session) { row.Archived = true }, "보관된 세션에는 예약할 수 없습니다. 먼저 복원하세요."},
		{"a sub-agent session", func(row *Session) { row.ParentNative = "ses_parent" }, "하위 에이전트 세션에는 예약할 수 없습니다."},
	} {
		f.s.mu.Lock()
		row := f.s.sessions["native~s1"]
		saved := row
		tc.change(&row)
		f.s.sessions[row.Key] = row
		f.s.mu.Unlock()
		if w := f.call(t, http.MethodPost, "/api/schedules", sessionSchedule(nil)); w.Code != 400 || strings.TrimSpace(w.Body.String()) != tc.message {
			t.Fatalf("%s = %d %s", tc.name, w.Code, w.Body)
		}
		// An existing schedule cannot be pointed at it or turned on there.
		off := func() schedule {
			f.s.mu.Lock()
			f.s.sessions[row.Key] = saved
			f.s.mu.Unlock()
			sc := f.create(t, sessionSchedule(obj{"enabled": false}))
			f.s.mu.Lock()
			f.s.sessions[row.Key] = row
			f.s.mu.Unlock()
			return sc
		}()
		if w := f.call(t, http.MethodPatch, "/api/schedules/"+off.ID, obj{"enabled": true}); w.Code != 400 || strings.TrimSpace(w.Body.String()) != tc.message {
			t.Fatalf("turning on a schedule for %s = %d %s", tc.name, w.Code, w.Body)
		}
		f.s.mu.Lock()
		f.s.sessions[row.Key] = saved
		f.s.mu.Unlock()
		f.call(t, http.MethodDelete, "/api/schedules/"+off.ID, nil)
	}
	// Without a catalog there is nothing to check a model against.
	f.p.catalog.Store(&nativeCatalog{})
	if w := f.call(t, http.MethodPost, "/api/schedules", newSessionSchedule(nil)); w.Code != 409 || !strings.Contains(w.Body.String(), "Provider가 실행 중이어야") {
		t.Fatalf("without a catalog = %d %s", w.Code, w.Body)
	}
	// But a schedule whose target is unchanged can still be edited.
	f.p.catalog.Store(&nativeCatalog{agents: []string{"build"}, listedAgents: []string{"build"}, models: []string{"demo/demo"}})
	sc := f.create(t, newSessionSchedule(nil))
	f.p.catalog.Store(&nativeCatalog{})
	if w := f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"minute": 10 * 60}); w.Code != 200 {
		t.Fatalf("a time edit while the Provider is away = %d %s", w.Code, w.Body)
	}
	// The edit dialog sends every field. With the target as it is stored the
	// edit is taken while the Provider is stopped, and once the Provider no
	// longer lists the stored model or agent; the stored target stays.
	before := f.row(t, sc.ID)
	f.lifecycle("stopped")
	if w := f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, newSessionSchedule(obj{"minute": 11 * 60, "text": "고친 메시지"})); w.Code != 200 {
		t.Fatalf("a full edit with the stored target while the Provider is stopped = %d %s", w.Code, w.Body)
	}
	f.lifecycle("running")
	f.p.catalog.Store(&nativeCatalog{agents: []string{"plan"}, listedAgents: []string{"plan"}, models: []string{"demo/other"}})
	if w := f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, newSessionSchedule(obj{"minute": 12 * 60, "text": "고친 메시지"})); w.Code != 200 {
		t.Fatalf("a full edit with the stored target the Provider no longer lists = %d %s", w.Code, w.Body)
	}
	if got := f.row(t, sc.ID); got.Provider != before.Provider || got.Model != before.Model || got.Agent != before.Agent || got.Minute != 12*60 || got.Text != "고친 메시지" {
		t.Fatalf("after the edits %+v, target before %+v", got, before)
	}
	// A target that does change is checked against what the Provider lists.
	if w := f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, newSessionSchedule(obj{"model": "demo/gone"})); w.Code == 200 {
		t.Fatalf("a model the Provider does not list was taken: %s", w.Body)
	}
	f.p.catalog.Store(&nativeCatalog{})
	// Turning a once schedule back on needs a time ahead.
	once := f.create(t, sessionSchedule(obj{"repeat": "once", "at": seoul(t, f, 11, 9, 0, 0).UnixMilli()}))
	f.call(t, http.MethodPatch, "/api/schedules/"+once.ID, obj{"enabled": false})
	f.at(seoul(t, f, 11, 10, 0, 0))
	if w := f.call(t, http.MethodPatch, "/api/schedules/"+once.ID, obj{"enabled": true}); w.Code != 400 || !strings.Contains(w.Body.String(), "이미 지났습니다") {
		t.Fatalf("turning on a past once schedule = %d %s", w.Code, w.Body)
	}
}

func TestScheduleLimits(t *testing.T) {
	f := newScheduleFixture(t)
	if sc := f.create(t, sessionSchedule(obj{"title": strings.Repeat("a", scheduleTitleBytes), "text": strings.Repeat("a", scheduleTextBytes)})); sc.Title == "" {
		t.Fatal("the longest title and text were refused")
	}
	// The longest Korean name is a new session's name as it is, not cut.
	korean := strings.Repeat("가", scheduleTitleBytes/3)
	named := f.create(t, newSessionSchedule(obj{"title": korean, "minute": 8*60 + 30}))
	f.at(seoul(t, f, 11, 8, 30, 1))
	f.step(t)
	if opened := f.opened(); len(opened) != 1 || opened[0]["title"] != korean {
		t.Fatalf("the run of %q opened %+v", named.Title, opened)
	}
	f.call(t, http.MethodDelete, "/api/schedules/"+named.ID, nil)
	for range scheduleLimit - 1 {
		f.create(t, sessionSchedule(nil))
	}
	w := f.call(t, http.MethodPost, "/api/schedules", sessionSchedule(nil))
	if w.Code != 409 || strings.TrimSpace(w.Body.String()) != "예약은 64개까지 만들 수 있습니다." {
		t.Fatalf("the 65th schedule = %d %s", w.Code, w.Body)
	}
}

// ---- runs ----

// The plain path: a due schedule's text goes into the session's queue once,
// and the queue sends it once.
func TestScheduledPromptGoesThroughTheQueueOnce(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(nil))
	if wait := f.step(t); wait != time.Hour && wait > scheduleTimerCap {
		t.Fatalf("wait = %s", wait)
	}
	if rows := f.queueRows(t); len(rows) != 0 {
		t.Fatalf("queued before it was due: %+v", rows)
	}
	f.at(seoul(t, f, 11, 8, 59, 30))
	if wait := f.step(t); wait != 30*time.Second {
		t.Fatalf("wait before the due time = %s, want 30s", wait)
	}
	before := f.watermark()
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	rows := f.queueRows(t)
	id := scheduleRunID(sc.ID, sc.Next)
	if len(rows) != 1 || rows[0].ID != id || rows[0].Session != "native~s1" || rows[0].Text != scheduleText || rows[0].State != "waiting" || rows[0].Epoch != "ep" || rows[0].Generation != "gen" {
		t.Fatalf("queue = %+v", rows)
	}
	if f.watermark() != before+1 {
		t.Fatalf("a run did not record activity: watermark %d -> %d", before, f.watermark())
	}
	got := f.row(t, sc.ID)
	if got.LastStatus != "queued" || got.LastAt != sc.Next || got.LastSession != "native~s1" || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() || !got.Enabled {
		t.Fatalf("after the run %+v", got)
	}
	if events := f.events("schedule.fired"); len(events) != 1 || events[0].Session != "native~s1" || strings.Contains(events[0].Message, "sched-marker") {
		t.Fatalf("fired events %+v", events)
	}
	f.step(t)
	if rows := f.queueRows(t); len(rows) != 1 {
		t.Fatalf("a second step queued again: %+v", rows)
	}
	// The queue sends it, records the receipt and lets it go.
	f.drain(t, id)
	f.drain(t, id)
	if f.native.sent() != 1 || f.receipts(t) != 1 || len(f.queueRows(t)) != 0 {
		t.Fatalf("Native writes %d, receipts %d, queue %+v", f.native.sent(), f.receipts(t), f.queueRows(t))
	}
}

// The row and the schedule's next due time commit together, and the run's ID
// is fixed by its due time: a Daemon that comes back to a due time it already
// queued, or already delivered, queues nothing.
func TestScheduledRunIsQueuedOnceAcrossRestarts(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(nil))
	id := scheduleRunID(sc.ID, sc.Next)
	// A Daemon restarted before the due time runs it after the restart, once.
	f.at(seoul(t, f, 11, 8, 59, 50))
	restarted := f.scheduler(f.now())
	f.at(seoul(t, f, 11, 9, 0, 5))
	restarted.step(t.Context())
	restarted.settleRuns()
	restarted.step(t.Context())
	restarted.settleRuns()
	if rows := f.queueRows(t); len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("after the restart the queue holds %+v", rows)
	}
	again := func(step *scheduler) {
		t.Helper()
		if _, err := f.db.Exec("UPDATE prompt_schedules SET next=?,enabled=1 WHERE id=?", sc.Next, sc.ID); err != nil {
			t.Fatal(err)
		}
		step.step(t.Context())
		step.settleRuns()
	}
	// The due time once more, while the row waits.
	again(f.scheduler(f.now()))
	if rows := f.queueRows(t); len(rows) != 1 {
		t.Fatalf("a due time already queued was queued again: %+v", rows)
	}
	// And after the queue delivered it: the row is gone, its receipt stays.
	f.drain(t, id)
	f.drain(t, id)
	again(f.scheduler(f.now()))
	f.drain(t, id)
	if rows := f.queueRows(t); len(rows) != 0 || f.native.sent() != 1 {
		t.Fatalf("a delivered due time ran again: queue %+v, Native writes %d", rows, f.native.sent())
	}
	if got := f.row(t, sc.ID); got.LastStatus != "queued" || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() {
		t.Fatalf("the schedule after the repeat %+v", got)
	}
}

func TestScheduleMissedWhileTheDaemonWasDown(t *testing.T) {
	f := newScheduleFixture(t)
	daily := f.create(t, sessionSchedule(nil))
	once := f.create(t, sessionSchedule(obj{"repeat": "once", "at": seoul(t, f, 11, 9, 30, 0).UnixMilli()}))
	recent := f.create(t, sessionSchedule(obj{"minute": 10*60 + 58}))
	// The Daemon comes back at 11:00: 09:00 and 09:30 passed long before,
	// 10:58 only two minutes before.
	f.at(seoul(t, f, 11, 11, 0, 0))
	f.c = f.scheduler(f.now())
	// A release starts the Daemon held: nothing is recorded until the thaw.
	f.freeze(t)
	f.step(t)
	if got := f.row(t, daily.ID); got.LastStatus != "deferred" || got.Next != daily.Next {
		t.Fatalf("while held %+v", got)
	}
	f.thaw(t)
	f.at(seoul(t, f, 11, 11, 5, 0))
	f.step(t)
	if got := f.row(t, daily.ID); got.LastStatus != "missed" || got.LastDetail != "Daemon이 꺼져 있던 동안 실행 시각이 지났습니다." ||
		got.LastAt != daily.Next || !got.Enabled || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() {
		t.Fatalf("daily %+v", got)
	}
	if got := f.row(t, once.ID); got.LastStatus != "missed" || got.Enabled || got.Next != 0 {
		t.Fatalf("once %+v", got)
	}
	rows := f.queueRows(t)
	if len(rows) != 1 || rows[0].ID != scheduleRunID(recent.ID, recent.Next) {
		t.Fatalf("queue %+v", rows)
	}
	events := f.events("schedule.missed")
	if len(events) != 2 {
		t.Fatalf("missed events %+v", events)
	}
	for _, e := range events {
		if e.Level != "warn" || strings.Contains(e.Message, "sched-marker") || !strings.Contains(e.Message, "Daemon이 꺼져 있던 동안") {
			t.Fatalf("missed event %+v", e)
		}
	}
}

// An update holding the Daemon leaves a due run due, however long it takes,
// without recording activity; the run follows the thaw.
func TestScheduleWaitsForAnUpdateAndThenRuns(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(nil))
	before := f.watermark()
	f.freeze(t)
	f.at(seoul(t, f, 11, 9, 0, 1))
	if wait := f.step(t); wait != scheduleRetry {
		t.Fatalf("wait while held = %s", wait)
	}
	got := f.row(t, sc.ID)
	if got.LastStatus != "deferred" || got.LastDetail != scheduleUpdateWait || got.Next != sc.Next || len(f.queueRows(t)) != 0 || f.watermark() != before {
		t.Fatalf("while held: %+v, queue %+v, watermark %d -> %d", got, f.queueRows(t), before, f.watermark())
	}
	// Longer than a run waits for anything else.
	f.at(seoul(t, f, 11, 9, 20, 0))
	f.step(t)
	if got := f.row(t, sc.ID); got.LastStatus != "deferred" || len(f.queueRows(t)) != 0 || f.watermark() != before {
		t.Fatalf("a long hold: %+v", got)
	}
	// A request holding the gate (a freeze in progress) holds it back too.
	f.thaw(t)
	f.gate.gate.Lock()
	f.step(t)
	f.gate.gate.Unlock()
	if len(f.queueRows(t)) != 0 {
		t.Fatal("ran while the gate was taken")
	}
	f.step(t)
	if rows := f.queueRows(t); len(rows) != 1 || rows[0].ID != scheduleRunID(sc.ID, sc.Next) {
		t.Fatalf("after the thaw the queue holds %+v", rows)
	}
	if got := f.row(t, sc.ID); got.LastStatus != "queued" || got.LastDetail != "" || f.watermark() != before+1 {
		t.Fatalf("after the thaw: %+v, watermark %d -> %d", got, before, f.watermark())
	}
}

func TestScheduleThatIsOffOrDeletedDoesNotRun(t *testing.T) {
	f := newScheduleFixture(t)
	off := f.create(t, sessionSchedule(obj{"enabled": false}))
	deleted := f.create(t, sessionSchedule(nil))
	if off.Next != 0 {
		t.Fatalf("an off schedule has a due time: %+v", off)
	}
	if w := f.call(t, http.MethodDelete, "/api/schedules/"+deleted.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", w.Code)
	}
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	f.at(seoul(t, f, 12, 9, 0, 1))
	f.step(t)
	if rows := f.queueRows(t); len(rows) != 0 {
		t.Fatalf("queued %+v", rows)
	}
	if got := f.row(t, off.ID); got.LastStatus != "" || got.LastAt != 0 {
		t.Fatalf("an off schedule recorded %+v", got)
	}
	// Turned off while a run waits: the run does not happen after all.
	waiting := f.create(t, sessionSchedule(obj{"minute": 9*60 + 10}))
	f.lifecycle("starting")
	f.at(seoul(t, f, 12, 9, 10, 1))
	f.step(t)
	f.call(t, http.MethodPatch, "/api/schedules/"+waiting.ID, obj{"enabled": false})
	f.lifecycle("running")
	f.step(t)
	if rows := f.queueRows(t); len(rows) != 0 {
		t.Fatalf("a schedule turned off while it waited ran: %+v", rows)
	}
}

func TestScheduleWithAGoneTargetTurnsItselfOff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(f *scheduleFixture)
		detail string
	}{
		{"the session is deleted", func(f *scheduleFixture) {
			f.s.mu.Lock()
			delete(f.s.sessions, "native~s1")
			f.s.mu.Unlock()
			f.native.mu.Lock()
			delete(f.native.sessions, "s1")
			f.native.mu.Unlock()
		}, "대상 세션이 삭제되어 예약을 껐습니다."},
		{"the workspace is no longer registered", func(f *scheduleFixture) {
			f.s.mu.Lock()
			delete(f.s.projects, "proj")
			f.s.mu.Unlock()
		}, "프로젝트 또는 작업 경로의 등록이 해제되어 예약을 껐습니다."},
		{"the Provider is no longer registered", func(f *scheduleFixture) {
			f.s.mu.Lock()
			delete(f.s.controls, "native")
			f.s.mu.Unlock()
		}, "Provider가 더 이상 등록되어 있지 않아 예약을 껐습니다."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduleFixture(t)
			sc := f.create(t, sessionSchedule(nil))
			tc.damage(f)
			f.at(seoul(t, f, 11, 9, 0, 1))
			f.step(t)
			got := f.row(t, sc.ID)
			if got.Enabled || got.Next != 0 || got.LastStatus != "failed" || got.LastDetail != tc.detail || len(f.queueRows(t)) != 0 {
				t.Fatalf("after the run %+v, queue %+v", got, f.queueRows(t))
			}
			events := f.events("schedule.failed")
			if len(events) != 1 || !strings.Contains(events[0].Message, tc.detail) || strings.Contains(events[0].Message, "sched-marker") {
				t.Fatalf("failed events %+v", events)
			}
		})
	}
	// A session that is only missing from the Daemon's list is waited for.
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(nil))
	f.s.mu.Lock()
	delete(f.s.sessions, "native~s1")
	f.s.mu.Unlock()
	f.at(seoul(t, f, 11, 9, 0, 1))
	if wait := f.step(t); wait != scheduleRetry {
		t.Fatalf("wait = %s", wait)
	}
	if got := f.row(t, sc.ID); !got.Enabled || got.LastStatus != "deferred" || got.LastDetail != "세션 목록을 기다리고 있습니다." {
		t.Fatalf("an unlisted session %+v", got)
	}
}

func TestScheduleWaitsForAProviderThatStartsAndSkipsOneThatIsStopped(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(nil))
	f.lifecycle("starting")
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	if got := f.row(t, sc.ID); got.LastStatus != "deferred" || got.LastDetail != "Provider가 준비되기를 기다리고 있습니다." || got.Next != sc.Next {
		t.Fatalf("while starting %+v", got)
	}
	before := f.watermark()
	f.step(t)
	if f.watermark() != before {
		t.Fatal("waiting for the Provider recorded activity")
	}
	f.lifecycle("running")
	f.at(seoul(t, f, 11, 9, 1, 0))
	f.step(t)
	if rows := f.queueRows(t); len(rows) != 1 {
		t.Fatalf("after the start: %+v", rows)
	}
	// Ten minutes of waiting is the limit.
	late := f.create(t, sessionSchedule(obj{"minute": 9*60 + 30}))
	f.lifecycle("restarting")
	f.at(seoul(t, f, 11, 9, 30, 1))
	f.step(t)
	f.at(seoul(t, f, 11, 9, 40, 2))
	f.step(t)
	if got := f.row(t, late.ID); got.LastStatus != "missed" || got.LastDetail != "10분 동안 실행하지 못했습니다. Provider가 준비되기를 기다리고 있습니다." || got.Next != seoul(t, f, 12, 9, 30, 0).UnixMilli() {
		t.Fatalf("after ten minutes %+v", got)
	}
	// A stopped Provider fails this run; the schedule stays on.
	stopped := f.create(t, sessionSchedule(obj{"minute": 10 * 60}))
	f.lifecycle("stopped")
	f.at(seoul(t, f, 11, 10, 0, 1))
	f.step(t)
	if got := f.row(t, stopped.ID); got.LastStatus != "failed" || got.LastDetail != "Provider가 실행 중이 아니라 실행하지 못했습니다." || !got.Enabled || got.Next != seoul(t, f, 12, 10, 0, 0).UnixMilli() {
		t.Fatalf("with the Provider stopped %+v", got)
	}
	if rows := f.queueRows(t); len(rows) != 1 {
		t.Fatalf("queue %+v", rows)
	}
}

func TestScheduleFailsARunWhenTheQueueIsFull(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(nil))
	for i := range 32 {
		f.insert(t, fmt.Sprintf("%032x", i+1), "waiting")
	}
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	got := f.row(t, sc.ID)
	if got.LastStatus != "failed" || got.LastDetail != "대기열 한도에 도달했습니다." || !got.Enabled || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() {
		t.Fatalf("with a full queue %+v", got)
	}
	if rows := f.queueRows(t); len(rows) != 32 {
		t.Fatalf("queue holds %d rows", len(rows))
	}
}

// A schedule without a session opens one of its own on each run, through the
// same checks as POST /api/sessions, and opens it once per due time.
func TestScheduleOpensANewSessionForEachRun(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	untitled := f.create(t, newSessionSchedule(obj{"title": "", "minute": 9*60 + 1}))
	if sc.Provider != "native" || sc.Agent != "build" || sc.Model != "demo/demo" || sc.Session != "" {
		t.Fatalf("created %+v", sc)
	}
	f.at(seoul(t, f, 11, 9, 1, 1))
	f.step(t)
	// The two runs go side by side: which asked Native first is open, so
	// each session is found by the name it was opened with.
	opened := f.opened()
	named := map[string]string{}
	for _, body := range opened {
		named[str(body["title"])] = "native~" + str(body["id"])
	}
	// Without a title the start of the text names it, as a first prompt does.
	titled, plain := named["야간 점검"], named[firstPromptTitle(scheduleText)]
	if len(opened) != 2 || titled == "" || plain == "" {
		t.Fatalf("opened %+v", opened)
	}
	for _, body := range opened {
		if body["agent"] != "build" || fmt.Sprint(body["model"]) != fmt.Sprint(map[string]any{"id": "demo", "providerID": "demo"}) ||
			fmt.Sprint(body["location"]) != fmt.Sprint(map[string]any{"directory": f.dir}) {
			t.Fatalf("opened %+v", opened)
		}
	}
	rows := f.queueRows(t)
	sessions := map[string]string{}
	for _, row := range rows {
		sessions[row.ID] = row.Session
	}
	if len(rows) != 2 || sessions[scheduleRunID(sc.ID, sc.Next)] != titled || sessions[scheduleRunID(untitled.ID, untitled.Next)] != plain {
		t.Fatalf("queue %+v", rows)
	}
	f.s.mu.Lock()
	_, listed := f.s.sessions[titled]
	f.s.mu.Unlock()
	if got := f.row(t, sc.ID); got.LastSession != titled || !listed {
		t.Fatalf("the run's session %+v (listed %v)", got, listed)
	}
	if got := f.row(t, untitled.ID); got.LastSession != plain {
		t.Fatalf("the untitled run's session %+v", got)
	}
	// The due time once more: no second session for a run that happened.
	if _, err := f.db.Exec("UPDATE prompt_schedules SET next=?,enabled=1 WHERE id=?", sc.Next, sc.ID); err != nil {
		t.Fatal(err)
	}
	f.step(t)
	if len(f.opened()) != 2 || len(f.queueRows(t)) != 2 {
		t.Fatalf("the repeat opened %d sessions, queue %+v", len(f.opened()), f.queueRows(t))
	}
	// The next day, a new session again.
	f.at(seoul(t, f, 12, 9, 0, 1))
	f.step(t)
	if len(f.opened()) != 3 {
		t.Fatalf("the next day opened %d sessions in all", len(f.opened()))
	}
	// The queue sends it once the new session's requests are known.
	id := scheduleRunID(sc.ID, seoul(t, f, 12, 9, 0, 0).UnixMilli())
	f.drain(t, id)
	if f.native.sent() != 0 {
		t.Fatal("sent to a session whose requests are not known yet")
	}
	f.s.mu.Lock()
	row := f.s.sessions["native~ses_new3"]
	row.Attention.Known = true
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	f.drain(t, id)
	if f.native.sent() != 1 {
		t.Fatalf("Native writes %d", f.native.sent())
	}
}

// A run whose queue row could not be written is tried again; the session it
// opened the first time is used, not one more for every attempt.
func TestScheduleRetryUsesTheSessionItOpened(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	if _, err := f.db.Exec("CREATE TRIGGER refuse_queue BEFORE INSERT ON prompt_queue BEGIN SELECT RAISE(ABORT,'refused'); END"); err != nil {
		t.Fatal(err)
	}
	f.at(seoul(t, f, 11, 9, 0, 1))
	for range 3 {
		f.step(t)
	}
	if got := f.row(t, sc.ID); got.Next != sc.Next || got.LastStatus != "deferred" {
		t.Fatalf("a run whose row was refused: %+v", got)
	}
	if n := len(f.opened()); n != 1 {
		t.Fatalf("three attempts opened %d sessions", n)
	}
	if _, err := f.db.Exec("DROP TRIGGER refuse_queue"); err != nil {
		t.Fatal(err)
	}
	f.step(t)
	rows := f.queueRows(t)
	if len(rows) != 1 || rows[0].Session != "native~ses_new1" || len(f.opened()) != 1 {
		t.Fatalf("queue %+v, opened %d", rows, len(f.opened()))
	}
	if len(f.c.opened) != 0 {
		t.Fatalf("kept after the run was queued: %v", f.c.opened)
	}
}

// A new-session run that stays due for ten minutes (its queue row refused
// each time) is given up as missed, and the session its first attempt opened
// goes with it: nothing was queued there. The next due time opens its own.
func TestScheduleGivenUpAfterTenMinutesRemovesTheSessionItOpened(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	if _, err := f.db.Exec("CREATE TRIGGER refuse_queue BEFORE INSERT ON prompt_queue BEGIN SELECT RAISE(ABORT,'refused'); END"); err != nil {
		t.Fatal(err)
	}
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	f.at(seoul(t, f, 11, 9, 5, 0))
	f.step(t)
	got := f.row(t, sc.ID)
	if got.LastStatus != "deferred" || got.LastSession != "native~ses_new1" || got.Next != sc.Next || len(f.opened()) != 1 {
		t.Fatalf("while the row is refused %+v, opened %d", got, len(f.opened()))
	}
	f.at(seoul(t, f, 11, 9, 10, 2))
	f.step(t)
	got = f.row(t, sc.ID)
	if got.LastStatus != "missed" || got.LastDetail != "10분 동안 실행하지 못했습니다. 실행 기록을 남기지 못해 다시 시도합니다." ||
		got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() || !got.Enabled {
		t.Fatalf("after ten minutes %+v", got)
	}
	if deleted := f.deletedSessions(); len(deleted) != 1 || deleted[0] != "ses_new1" || f.listed("native~ses_new1") {
		t.Fatalf("the session the run opened: deleted %v, still listed %v", deleted, f.listed("native~ses_new1"))
	}
	f.c.runMu.Lock()
	kept := len(f.c.opened)
	f.c.runMu.Unlock()
	if kept != 0 || len(f.queueRows(t)) != 0 {
		t.Fatalf("kept %d, queue %+v", kept, f.queueRows(t))
	}
	if _, err := f.db.Exec("DROP TRIGGER refuse_queue"); err != nil {
		t.Fatal(err)
	}
	f.at(seoul(t, f, 12, 9, 0, 1))
	f.step(t)
	if rows := f.queueRows(t); len(f.opened()) != 2 || len(rows) != 1 || rows[0].Session != "native~ses_new2" {
		t.Fatalf("the next day opened %d sessions, queue %+v", len(f.opened()), rows)
	}
}

func TestScheduleRecordsASessionThatCouldNotBeOpened(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	f.native.mu.Lock()
	f.createStatus = http.StatusInternalServerError
	f.native.mu.Unlock()
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	got := f.row(t, sc.ID)
	if got.LastStatus != "failed" || got.LastDetail != "Provider가 새 세션을 만들지 못했습니다 (HTTP 500)." || !got.Enabled || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() || len(f.queueRows(t)) != 0 {
		t.Fatalf("%+v", got)
	}
	// A model the Provider stopped offering is refused by the session checks.
	f.native.mu.Lock()
	f.createStatus = 0
	f.native.mu.Unlock()
	f.p.catalog.Store(&nativeCatalog{agents: []string{"build"}, models: []string{"demo/other"}})
	f.at(seoul(t, f, 12, 9, 0, 1))
	f.step(t)
	if got := f.row(t, sc.ID); got.LastDetail != "새 세션을 만들지 못했습니다. 사용 가능한 모델과 Agent 모드를 다시 선택하세요." || len(f.opened()) != 0 {
		t.Fatalf("%+v, opened %d", got, len(f.opened()))
	}
	for _, e := range f.events("schedule.failed") {
		if strings.Contains(e.Message, "sched-marker") || strings.Contains(e.Message, "야간 점검") {
			t.Fatalf("an event carries the schedule's text: %+v", e)
		}
	}
}

func TestScheduleRunNowQueuesWithoutMovingTheDueTime(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, sessionSchedule(obj{"enabled": false}))
	for range 2 {
		w := f.call(t, http.MethodPost, "/api/schedules/"+sc.ID+"/run", nil)
		var out struct {
			Schedule schedule `json:"schedule"`
			Session  string   `json:"session"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out.Session != "native~s1" || out.Schedule.LastStatus != "queued" {
			t.Fatalf("run = %d %s", w.Code, w.Body)
		}
	}
	rows := f.queueRows(t)
	if len(rows) != 2 || rows[0].ID == rows[1].ID || !validPromptID(rows[0].ID) || !validPromptID(rows[1].ID) {
		t.Fatalf("queue %+v", rows)
	}
	if got := f.row(t, sc.ID); got.Enabled || got.Next != 0 || got.LastAt != f.now().UnixMilli() {
		t.Fatalf("after two runs %+v", got)
	}
	// A Provider that is starting: nothing is recorded, the answer says why.
	f.lifecycle("starting")
	w := f.call(t, http.MethodPost, "/api/schedules/"+sc.ID+"/run", nil)
	if w.Code != 409 || strings.TrimSpace(w.Body.String()) != "Provider가 준비되기를 기다리고 있습니다." || f.row(t, sc.ID).LastStatus != "queued" {
		t.Fatalf("run while starting = %d %s", w.Code, w.Body)
	}
	// A stopped one: the failure is recorded as well.
	f.lifecycle("stopped")
	w = f.call(t, http.MethodPost, "/api/schedules/"+sc.ID+"/run", nil)
	if w.Code != 409 || f.row(t, sc.ID).LastStatus != "failed" {
		t.Fatalf("run while stopped = %d %s", w.Code, w.Body)
	}
	if w = f.call(t, http.MethodPost, "/api/schedules/sch_0000000000000000/run", nil); w.Code != 404 {
		t.Fatalf("run of an unknown schedule = %d", w.Code)
	}
}

// ---- around the scheduler ----

// The new table leaves the registry readable by v0.7.1: no other table and
// no user_version changes, and adding it again changes nothing.
func TestScheduleTableIsAdditive(t *testing.T) {
	registry, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	db := registry.db
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec("DROP TABLE prompt_schedules"); err != nil {
		t.Fatal(err)
	}
	schema := func() (string, int) {
		t.Helper()
		var version int
		if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query("SELECT type||' '||name||' '||coalesce(sql,'') FROM sqlite_master WHERE tbl_name<>'prompt_schedules' ORDER BY name")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			out = append(out, line)
		}
		return strings.Join(out, "\n"), version
	}
	beforeSchema, beforeVersion := schema()
	for range 2 {
		if err = applyStoreSchema(db, ""); err != nil {
			t.Fatal(err)
		}
	}
	afterSchema, afterVersion := schema()
	if afterSchema != beforeSchema || afterVersion != beforeVersion || afterVersion != 6 {
		t.Fatalf("existing schema changed (user_version %d -> %d):\n%s\n---\n%s", beforeVersion, afterVersion, beforeSchema, afterSchema)
	}
	var columns int
	if err = db.QueryRow("SELECT count(*) FROM pragma_table_info('prompt_schedules')").Scan(&columns); err != nil || columns != 33 {
		t.Fatalf("prompt_schedules has %d columns: %v", columns, err)
	}
}

// The pages of v0.14.2 and before take a Project off without a list of what
// goes with it, so for them nothing may.
func TestAnOlderPageUnregistersOnlyWithoutSchedules(t *testing.T) {
	root := t.TempDir()
	demo := lifecycleDirectory(t, filepath.Join(root, "demo"))
	reg, initial, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	state := newState()
	state.registry = reg
	project := initial[0]
	other := Workspace{ID: "other", Directory: lifecycleDirectory(t, filepath.Join(root, "other"))}
	project.Workspaces = append(project.Workspaces, other)
	state.projects[project.ID] = project
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/projects/{project}", state.unregister)
	mux.HandleFunc("DELETE /api/projects/{project}/workspaces/{workspace}", state.unregister)
	add := func(id, workspace string, enabled int) {
		t.Helper()
		if _, err := reg.db.Exec("INSERT INTO prompt_schedules(id,project,workspace,text,repeat,enabled,created,updated) VALUES(?,?,?,'x','daily',?,1,1)", id, project.ID, workspace, enabled); err != nil {
			t.Fatal(err)
		}
	}
	add("sch_0000000000000001", project.Workspaces[0].ID, 1)
	add("sch_0000000000000002", project.Workspaces[0].ID, 0)
	call := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, path, nil))
		return w
	}
	// Both, the one that is off included.
	if w := call("/api/projects/" + project.ID); w.Code != 409 || strings.TrimSpace(w.Body.String()) != "등록을 해제하려면 먼저 끝내거나 지우세요: 예약 2개" {
		t.Fatalf("unregister = %d %s", w.Code, w.Body)
	}
	if w := call("/api/projects/" + project.ID + "/workspaces/" + project.Workspaces[0].ID); w.Code != 409 || strings.TrimSpace(w.Body.String()) != "등록을 해제하려면 먼저 끝내거나 지우세요: 예약 2개" {
		t.Fatalf("workspace unregister = %d %s", w.Code, w.Body)
	}
	// The other workspace has none of them.
	if w := call("/api/projects/" + project.ID + "/workspaces/other"); strings.Contains(w.Body.String(), "예약") {
		t.Fatalf("a workspace without schedules was held by them: %d %s", w.Code, w.Body)
	}
	if _, err := reg.db.Exec("DELETE FROM prompt_schedules"); err != nil {
		t.Fatal(err)
	}
	state.projects[project.ID] = initial[0]
	if w := call("/api/projects/" + project.ID); w.Code != http.StatusNoContent {
		t.Fatalf("unregister after deleting the schedules = %d %s", w.Code, w.Body)
	}
}

// POST /api/sessions answers as it did before its checks moved into
// createSession, which schedules share.
func TestSessionRouteKeepsItsAnswers(t *testing.T) {
	f := newScheduleFixture(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sessions", f.s.createSessionRoute(context.Background()))
	call := func(body obj) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(string(raw))))
		return w
	}
	ok := obj{"provider": "native", "project": "proj", "workspace": "ws", "agent": "build", "model": "demo/demo", "title": "새 작업"}
	with := func(extra obj) obj {
		body := obj{}
		for k, v := range ok {
			body[k] = v
		}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}
	for _, tc := range []struct {
		name    string
		body    obj
		status  int
		message string
	}{
		{"unknown field", with(obj{"effort": "high"}), 400, "요청 형식을 확인하세요."},
		{"variant not offered", with(obj{"variant": "high"}), 400, "선택한 모델에서 쓸 수 있는 Variant를 다시 선택하세요."},
		{"unknown project", with(obj{"project": "other"}), 400, "등록된 프로젝트를 선택하세요."},
		{"unknown provider", with(obj{"provider": "other"}), 400, "등록된 Provider를 선택하세요."},
		{"model not offered", with(obj{"model": "demo/other"}), 400, "사용 가능한 모델과 Agent 모드를 다시 선택하세요."},
		{"title too long", with(obj{"title": strings.Repeat("a", 241)}), 400, "세션 이름을 줄여 주세요."},
		{"unknown workspace", with(obj{"workspace": "other"}), 400, "프로젝트에 속한 작업 경로를 선택하세요."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := call(tc.body); w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.message {
				t.Fatalf("= %d %q, want %d %q", w.Code, w.Body, tc.status, tc.message)
			}
		})
	}
	w := call(with(obj{"title": "  "}))
	var created struct {
		Key            string `json:"key"`
		ReadOnlyReview bool   `json:"readOnlyReview"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != 200 || created.Key != "native~ses_new1" || created.ReadOnlyReview {
		t.Fatalf("create = %d %s", w.Code, w.Body)
	}
	if opened := f.opened(); len(opened) != 1 || opened[0]["title"] != defaultSessionTitle {
		t.Fatalf("opened %+v", opened)
	}
	f.native.mu.Lock()
	f.createStatus = http.StatusInternalServerError
	f.native.mu.Unlock()
	if w = call(ok); w.Code != http.StatusBadGateway {
		t.Fatalf("a Native failure = %d %s", w.Code, w.Body)
	}
	f.lifecycle("stopped")
	if w = call(ok); w.Code != 409 || strings.TrimSpace(w.Body.String()) != "Provider가 오프라인입니다. 설정에서 시작하세요." {
		t.Fatalf("an offline Provider = %d %s", w.Code, w.Body)
	}
	if err := os.Remove(f.dir); err != nil {
		t.Fatal(err)
	}
	f.lifecycle("running")
	if w = call(ok); w.Code != 409 || strings.TrimSpace(w.Body.String()) != "프로젝트 폴더를 찾을 수 없습니다." {
		t.Fatalf("a missing folder = %d %s", w.Code, w.Body)
	}
}

// The queue sends to a session only once its requests are known; the moment
// they become known wakes it, so a session a schedule just opened does not
// wait for the queue's slow sweep.
func TestSessionWhoseRequestsBecomeKnownWakesTheQueue(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "p"}, projectID: "proj", workspaceID: "ws"}
	drain := func() bool {
		select {
		case <-s.wakeQueue:
			return true
		default:
			return false
		}
	}
	s.mu.Lock()
	s.saveSession(p, "p~ses_1", obj{"id": "ses_1", "title": "t"}, "idle", nil)
	s.mu.Unlock()
	drain()
	s.mu.Lock()
	s.saveSession(p, "p~ses_1", obj{"id": "ses_1", "title": "t"}, "idle", &Attention{Known: true})
	s.mu.Unlock()
	if !drain() {
		t.Fatal("the queue was not woken when the session's requests became known")
	}
	s.mu.Lock()
	s.saveSession(p, "p~ses_1", obj{"id": "ses_1", "title": "t"}, "idle", &Attention{Known: true})
	s.mu.Unlock()
	if drain() {
		t.Fatal("the queue was woken again with nothing new")
	}
}

func TestReleaseAdmissionEnterRecordsActivityAndHonoursTheHold(t *testing.T) {
	registry, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.db.Close() })
	a, err := openReleaseAdmission(registry.db)
	if err != nil {
		t.Fatal(err)
	}
	stored := func() int64 {
		var n int64
		if err := registry.db.QueryRow("SELECT watermark FROM release_activity WHERE id=1").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	release, err := a.enter(context.Background())
	if err != nil || stored() != 1 || a.held() {
		t.Fatalf("enter = %v, watermark %d", err, stored())
	}
	// A freeze waits for what was admitted.
	if a.gate.TryLock() {
		t.Fatal("the gate was free while a run was admitted")
	}
	release()
	a.holder = strings.Repeat("cd", 32)
	if _, err := a.enter(context.Background()); err != errUpdateHeld || stored() != 1 || !a.held() {
		t.Fatalf("enter while held = %v, watermark %d", err, stored())
	}
}

// gitWorkspace makes the fixture's workspace a Git repository with one commit,
// as a checkpoint needs.
func (f *scheduleFixture) gitWorkspace(t *testing.T) {
	t.Helper()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	if err := os.WriteFile(filepath.Join(f.dir, "app.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@local", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@local"}
	for _, args := range [][]string{{"init", "-b", "main"}, {"add", "-A"}, {"commit", "-m", "initial"}} {
		if _, err := gitCommand(t.Context(), f.dir, 64<<10, env, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
}

// checkpointsOf is what the session has stored for the turn of one message.
func (f *scheduleFixture) checkpointsOf(t *testing.T, message string) []SessionCheckpoint {
	t.Helper()
	rows, err := f.db.Query("SELECT id,session,project,workspace,message_id,label,tree_oid FROM session_checkpoints WHERE message_id=?", message)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []SessionCheckpoint
	for rows.Next() {
		var cp SessionCheckpoint
		if err := rows.Scan(&cp.ID, &cp.Session, &cp.Project, &cp.Workspace, &cp.MessageID, &cp.Label, &cp.TreeOID); err != nil {
			t.Fatal(err)
		}
		out = append(out, cp)
	}
	return out
}

// receiptMessage is the message a request's receipt names.
func (f *scheduleFixture) receiptMessage(t *testing.T, id string) string {
	t.Helper()
	var message string
	if err := f.db.QueryRow("SELECT message_id FROM prompt_receipts WHERE request_id=?", id).Scan(&message); err != nil || message == "" {
		t.Fatalf("receipt of %s: %q, %v", id, message, err)
	}
	return message
}

// A scheduled prompt is sent through the same path as one typed by hand, so
// its turn is checkpointed the same way: one row for the message the receipt
// names, in the session's workspace, labelled with the prompt.
func TestScheduledPromptRecordsOneTurnCheckpointLikeAManualPrompt(t *testing.T) {
	f := newScheduleFixture(t)
	f.gitWorkspace(t)
	f.s.checkpointRoutes(f.mux)

	// The manual prompt first, as the yardstick.
	manual := queueID(0)
	f.insert(t, manual, "waiting")
	f.drain(t, manual)
	f.drain(t, manual)
	f.turnEnds()
	manualMessage := f.receiptMessage(t, manual)
	want := f.checkpointsOf(t, manualMessage)
	if len(want) != 1 || want[0].Label != "다음 단계를 진행해" || len(want[0].TreeOID) != 40 {
		t.Fatalf("the manual prompt's checkpoint: %+v", want)
	}

	sc := f.create(t, sessionSchedule(nil))
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	id := scheduleRunID(sc.ID, sc.Next)
	if rows := f.queueRows(t); len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("queue = %+v", rows)
	}
	f.drain(t, id)
	f.drain(t, id)
	if f.native.sent() != 2 || len(f.queueRows(t)) != 0 {
		t.Fatalf("Native writes %d, queue %+v", f.native.sent(), f.queueRows(t))
	}
	message := f.receiptMessage(t, id)
	got := f.checkpointsOf(t, message)
	if len(got) != 1 {
		t.Fatalf("the scheduled turn has %d checkpoints, want 1: %+v", len(got), got)
	}
	cp := got[0]
	if cp.Session != want[0].Session || cp.Project != want[0].Project || cp.Workspace != want[0].Workspace ||
		cp.Label != scheduleText || len(cp.TreeOID) != 40 || cp.MessageID != message || cp.MessageID == manualMessage {
		t.Fatalf("scheduled checkpoint %+v, manual %+v", cp, want[0])
	}

	// The API a client reads lists both turns for the session.
	w := f.call(t, http.MethodGet, "/api/sessions/"+f.queueFixture.row.Key+"/checkpoints", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkpoints = %d: %s", w.Code, w.Body)
	}
	var answer struct {
		Checkpoints []SessionCheckpoint `json:"checkpoints"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	listed := answer.Checkpoints
	var found bool
	for _, l := range listed {
		found = found || (l.ID == cp.ID && l.MessageID == message && l.Unavailable == "")
	}
	if len(listed) != 2 || !found {
		t.Fatalf("listed %+v, want both turns including %s", listed, cp.ID)
	}
}

// The update check counts a scheduled prompt waiting in the queue like one
// typed by hand: same reason, naming the session and its rows. Once the queue
// has sent it, it is not a reason any more.
func TestUpdateReadinessBlocksOnAScheduledPromptInTheQueueLikeAManualOne(t *testing.T) {
	f := newScheduleFixture(t)
	manual := queueID(0)
	f.insert(t, manual, "waiting")
	manualLines := queueBlockerLines(readinessBlockers(t, f.s))
	if _, err := f.db.Exec("DELETE FROM prompt_queue WHERE id=?", manual); err != nil {
		t.Fatal(err)
	}
	if len(manualLines) != 1 || !strings.Contains(manualLines[0], "대기 프롬프트 1개") {
		t.Fatalf("a manual prompt: %v", manualLines)
	}

	sc := f.create(t, sessionSchedule(nil))
	if lines := queueBlockerLines(readinessBlockers(t, f.s)); len(lines) != 0 {
		t.Fatalf("a schedule not yet due blocks: %v", lines)
	}
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	id := scheduleRunID(sc.ID, sc.Next)
	if rows := f.queueRows(t); len(rows) != 1 || rows[0].ID != id || rows[0].State != "waiting" {
		t.Fatalf("queue = %+v", rows)
	}
	lines := queueBlockerLines(readinessBlockers(t, f.s))
	if len(lines) != 1 || lines[0] != manualLines[0] {
		t.Fatalf("a scheduled prompt: %v, a manual one: %v", lines, manualLines)
	}

	f.drain(t, id)
	f.drain(t, id)
	if len(f.queueRows(t)) != 0 {
		t.Fatalf("queue = %+v", f.queueRows(t))
	}
	if lines := queueBlockerLines(readinessBlockers(t, f.s)); len(lines) != 0 {
		t.Fatalf("after it was sent: %v", lines)
	}
}

// ---- runs side by side, and the release gate ----

// stepAside starts a step of the loop on its own goroutine, as the loop does,
// and returns a wait for its end.
func (f *scheduleFixture) stepAside(t *testing.T) (done func()) {
	t.Helper()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		f.c.step(context.WithoutCancel(t.Context()))
	}()
	return func() {
		t.Helper()
		select {
		case <-finished:
		case <-time.After(30 * time.Second):
			t.Fatal("the step did not end")
		}
		f.c.settleRuns()
	}
}

// A new session's run does not hold the release gate while Native opens the
// session (up to scheduleCallLimit): a release that freezes the Daemon then
// is not refused for it. The activity is on record before the session opens,
// so a rollback cannot restore the registry over it.
func TestScheduleOpensANewSessionWithoutHoldingTheReleaseGate(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	arrived, release := f.holdOpening()
	defer release()
	before := f.watermark()
	f.at(seoul(t, f, 11, 9, 0, 1))
	done := f.stepAside(t)
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not ask Native for a session")
	}
	if f.watermark() != before+1 {
		t.Fatalf("the session was opened before its activity was on record: watermark %d -> %d", before, f.watermark())
	}
	if !f.gate.gate.TryLock() {
		release()
		done()
		t.Fatal("a release could not freeze the Daemon while Native opened a scheduled session")
	}
	f.gate.gate.Unlock()
	release()
	done()
	rows := f.queueRows(t)
	if len(rows) != 1 || rows[0].Session != "native~ses_new1" || rows[0].ID != scheduleRunID(sc.ID, sc.Next) {
		t.Fatalf("queue %+v", rows)
	}
}

// A release that freezes the Daemon while Native opens the session holds the
// run back; the session it opened is kept, in the schedule's record as well,
// and the run goes into it once the Daemon is let go, by this Daemon or the
// one that starts after it.
func TestScheduleFrozenWhileItsSessionOpensKeepsThatSession(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "the same Daemon", true: "after a restart"}[restart], func(t *testing.T) {
			f := newScheduleFixture(t)
			sc := f.create(t, newSessionSchedule(nil))
			arrived, release := f.holdOpening()
			defer release()
			f.at(seoul(t, f, 11, 9, 0, 1))
			done := f.stepAside(t)
			<-arrived
			f.freeze(t)
			release()
			done()
			got := f.row(t, sc.ID)
			if len(f.queueRows(t)) != 0 || got.LastStatus != "deferred" || got.LastDetail != scheduleUpdateWait || got.LastSession != "native~ses_new1" || got.Next != sc.Next {
				t.Fatalf("frozen after the session opened: %+v, queue %+v", got, f.queueRows(t))
			}
			if restart {
				f.c = f.scheduler(f.now())
			}
			f.thaw(t)
			f.at(seoul(t, f, 11, 9, 0, 30))
			f.step(t)
			rows := f.queueRows(t)
			if len(rows) != 1 || rows[0].Session != "native~ses_new1" || len(f.opened()) != 1 {
				t.Fatalf("after the thaw: queue %+v, %d sessions opened", rows, len(f.opened()))
			}
			if got := f.row(t, sc.ID); got.LastStatus != "queued" || got.LastSession != "native~ses_new1" {
				t.Fatalf("after the thaw %+v", got)
			}
		})
	}
}

// Runs go side by side: a run that waits for Native to open a session does
// not keep another schedule due meanwhile from reaching its queue.
func TestScheduleSlowRunDoesNotHoldBackTheOthers(t *testing.T) {
	f := newScheduleFixture(t)
	slow := f.create(t, newSessionSchedule(nil))
	quick := f.create(t, sessionSchedule(obj{"minute": 9*60 + 1}))
	arrived, release := f.holdOpening()
	defer release()
	f.at(seoul(t, f, 11, 9, 1, 1))
	done := f.stepAside(t)
	<-arrived
	waitFor(t, func() bool {
		for _, row := range f.queueRows(t) {
			if row.ID == scheduleRunID(quick.ID, quick.Next) {
				return true
			}
		}
		return false
	})
	// One run per schedule: the loop looking again while the slow run is
	// out does not start it a second time.
	f.c.step(t.Context())
	release()
	done()
	f.c.settleRuns()
	if n := len(f.opened()); n != 1 {
		t.Fatalf("the slow schedule opened %d sessions", n)
	}
	if rows := f.queueRows(t); len(rows) != 2 {
		t.Fatalf("queue %+v", rows)
	}
	if got := f.row(t, slow.ID); got.LastStatus != "queued" || got.LastSession != "native~ses_new1" {
		t.Fatalf("the slow run %+v", got)
	}
}

// More runs wait at once than there are slots (an update holds the Daemon
// while many are due): each step gives the slots to the runs tried least
// recently, so every one of them is tried and says why it waits, and each
// runs once after the thaw. The ones due first do not take every step.
func TestScheduleRunsThatWaitTakeTheSlotsInTurn(t *testing.T) {
	f := newScheduleFixture(t)
	var all []schedule
	for i := range scheduleRunLimit + 2 {
		all = append(all, f.create(t, sessionSchedule(obj{"title": fmt.Sprintf("대기 %d", i)})))
	}
	f.freeze(t)
	f.at(seoul(t, f, 11, 9, 0, 1))
	for range 2 {
		f.step(t)
	}
	for _, sc := range all {
		if got := f.row(t, sc.ID); got.LastStatus != "deferred" || got.LastDetail != scheduleUpdateWait {
			t.Errorf("after two steps while held, %q: %q %q", sc.Title, got.LastStatus, got.LastDetail)
		}
	}
	f.thaw(t)
	for range 2 {
		f.step(t)
	}
	if rows := f.queueRows(t); len(rows) != len(all) {
		t.Fatalf("after the thaw the queue holds %d runs, want %d", len(rows), len(all))
	}
}

// A schedule edited or deleted after its run opened a session, before the
// run was recorded, records nothing (the edit wins) and leaves no empty
// session behind: the run deletes the session it opened. An edit of the text
// alone is not one: the run goes on with the text as it is now.
func TestScheduleChangedWhileItsSessionOpensRemovesThatSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(f *scheduleFixture, sc schedule) *httptest.ResponseRecorder
		queued bool
	}{
		{"deleted", func(f *scheduleFixture, sc schedule) *httptest.ResponseRecorder {
			return f.call(t, http.MethodDelete, "/api/schedules/"+sc.ID, nil)
		}, false},
		{"turned off", func(f *scheduleFixture, sc schedule) *httptest.ResponseRecorder {
			return f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"enabled": false})
		}, false},
		{"moved to another time", func(f *scheduleFixture, sc schedule) *httptest.ResponseRecorder {
			return f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"minute": 10 * 60})
		}, false},
		{"pointed at an existing session", func(f *scheduleFixture, sc schedule) *httptest.ResponseRecorder {
			return f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"session": "native~s1", "provider": "", "agent": "", "model": ""})
		}, true},
		{"given another text", func(f *scheduleFixture, sc schedule) *httptest.ResponseRecorder {
			return f.call(t, http.MethodPatch, "/api/schedules/"+sc.ID, obj{"text": "고친 메시지"})
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduleFixture(t)
			sc := f.create(t, newSessionSchedule(nil))
			arrived, release := f.holdOpening()
			defer release()
			f.at(seoul(t, f, 11, 9, 0, 1))
			done := f.stepAside(t)
			<-arrived
			if w := tc.change(f, sc); w.Code >= 300 {
				t.Fatalf("change = %d %s", w.Code, w.Body)
			}
			release()
			done()
			// What the edit leaves due runs now, with the schedule as it is.
			f.step(t)
			rows := f.queueRows(t)
			switch tc.name {
			case "given another text":
				if len(rows) != 1 || rows[0].Session != "native~ses_new1" || rows[0].Text != "고친 메시지" || len(f.deletedSessions()) != 0 {
					t.Fatalf("queue %+v, deleted %v", rows, f.deletedSessions())
				}
				return
			case "pointed at an existing session":
				if len(rows) != 1 || rows[0].Session != "native~s1" {
					t.Fatalf("queue %+v", rows)
				}
			default:
				if len(rows) != 0 {
					t.Fatalf("queued %+v", rows)
				}
			}
			if got := f.deletedSessions(); len(got) != 1 || got[0] != "ses_new1" || f.listed("native~ses_new1") {
				t.Fatalf("the session the run opened: deleted %v, still listed %v", got, f.listed("native~ses_new1"))
			}
		})
	}
}

// The session a run opened is deleted only while nothing was sent to it.
func TestScheduleKeepsAnOpenedSessionThatWasUsedMeanwhile(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	arrived, release := f.holdOpening()
	defer release()
	f.at(seoul(t, f, 11, 9, 0, 1))
	done := f.stepAside(t)
	<-arrived
	f.call(t, http.MethodDelete, "/api/schedules/"+sc.ID, nil)
	f.native.mu.Lock()
	f.native.stored["msg_typed"] = obj{"id": "msg_typed", "sessionID": "ses_new1", "type": "user", "text": "직접 보낸 메시지"}
	f.native.mu.Unlock()
	release()
	done()
	if got := f.deletedSessions(); len(got) != 0 || !f.listed("native~ses_new1") {
		t.Fatalf("a session with a message was removed: deleted %v", got)
	}
}

// A step reads the due rows before it starts their runs; a run of the same
// schedule that ended in between has moved it on. The row the step read is
// not run again: no second session is opened for a due time that failed, and
// the failure is noted once.
func TestScheduleRunStartedFromAnOlderRowDoesNotRunAgain(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	f.native.mu.Lock()
	f.createStatus = http.StatusInternalServerError
	f.native.mu.Unlock()
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	if got := f.row(t, sc.ID); got.LastStatus != "failed" || got.Next == sc.Next {
		t.Fatalf("the first run %+v", got)
	}
	f.native.mu.Lock()
	f.createStatus = 0
	f.native.mu.Unlock()
	// What a step that read the row before that run ended would start.
	f.c.start(t.Context(), sc, f.now())
	f.c.settleRuns()
	if n, deleted := len(f.opened()), f.deletedSessions(); n != 0 || len(deleted) != 0 {
		t.Fatalf("the older row opened %d sessions, deleted %v", n, deleted)
	}
	if events := f.events("schedule.failed"); len(events) != 1 {
		t.Fatalf("failed events %+v", events)
	}
}

// ---- notices: a target that is gone ----

// listedNotice is the notice GET /api/schedules shows for schedule id.
func (f *scheduleFixture) listedNotice(t *testing.T, id string) *scheduleNotice {
	t.Helper()
	w := f.call(t, http.MethodGet, "/api/schedules", nil)
	var out struct {
		Schedules []schedule `json:"schedules"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, sc := range out.Schedules {
		if sc.ID == id {
			return sc.Attention
		}
	}
	t.Fatalf("schedule %s is not listed: %s", id, w.Body)
	return nil
}

// scheduleEvents counts the "schedules" events State sent.
func (f *scheduleFixture) scheduleEvents() int {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	n := 0
	for _, e := range f.s.history {
		if e.Kind == "schedules" {
			n++
		}
	}
	return n
}

// deleteSession removes a session the way a deletion arrives: Native has
// dropped it before the Daemon hears, so the look the removal asks for finds
// the proof.
func (f *scheduleFixture) deleteSession(key string) {
	f.native.mu.Lock()
	delete(f.native.sessions, strings.TrimPrefix(key, "native~"))
	f.native.mu.Unlock()
	f.s.mu.Lock()
	if _, ok := f.s.sessions[key]; ok {
		f.s.removeSession(key)
	}
	f.s.mu.Unlock()
}

// A schedule whose target is gone says so as soon as the Daemon can prove it,
// before its due time, whether it is on or off; it is not run or turned off
// for that. The notice goes when the target comes back.
func TestScheduleNoticeSaysThatItsTargetIsGone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		target  obj
		damage  func(t *testing.T, f *scheduleFixture)
		repair  func(t *testing.T, f *scheduleFixture)
		code    string
		message string
	}{
		{"the session is deleted", sessionSchedule(nil), func(t *testing.T, f *scheduleFixture) {
			f.deleteSession("native~s1")
		}, nil, "deleted", "대상 세션이 삭제되었습니다."},
		{"the session moved to another workspace", sessionSchedule(nil), func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			project := f.s.projects["proj"]
			project.Workspaces = append(project.Workspaces, Workspace{ID: "ws2", Directory: t.TempDir()})
			f.s.projects["proj"] = project
			row := f.s.sessions["native~s1"]
			row.Workspace = "ws2"
			f.s.sessions[row.Key] = row
			f.s.mu.Unlock()
		}, func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			row := f.s.sessions["native~s1"]
			row.Workspace = "ws"
			f.s.sessions[row.Key] = row
			f.s.mu.Unlock()
		}, "moved", "대상 세션의 작업 경로가 바뀌었습니다."},
		{"the workspace is no longer registered", newSessionSchedule(nil), func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			delete(f.s.projects, "proj")
			f.s.mu.Unlock()
		}, func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			f.s.projects["proj"] = Project{ID: "proj", Directory: f.dir, Workspaces: []Workspace{{ID: "ws", Directory: f.dir}}}
			f.s.mu.Unlock()
		}, "unregistered", "작업 경로의 등록이 해제되었습니다."},
		{"the workspace folder is gone", sessionSchedule(nil), func(t *testing.T, f *scheduleFixture) {
			if err := os.Remove(f.dir); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, f *scheduleFixture) {
			if err := os.Mkdir(f.dir, 0700); err != nil {
				t.Fatal(err)
			}
		}, "missing", "작업 경로 폴더를 찾을 수 없습니다."},
		{"the Provider of a new session is deleted", newSessionSchedule(nil), func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			delete(f.s.controls, "native")
			f.s.mu.Unlock()
		}, func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			f.s.controls["native"] = &providerControl{config: f.p.Config, lifecycle: "running"}
			f.s.mu.Unlock()
		}, "provider", "Provider가 삭제되었습니다."},
		{"the Provider of the session is deleted", sessionSchedule(nil), func(t *testing.T, f *scheduleFixture) {
			// As DELETE /api/providers/{id} does: its sessions go with it.
			f.s.mu.Lock()
			delete(f.s.controls, "native")
			delete(f.s.providers, "native")
			f.s.removeSession("native~s1")
			f.s.mu.Unlock()
		}, nil, "provider", "Provider가 삭제되었습니다."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, enabled := range []bool{true, false} {
				f := newScheduleFixture(t)
				sc := f.create(t, func() obj { tc.target["enabled"] = enabled; return tc.target }())
				f.c.review(t.Context())
				if got := f.listedNotice(t, sc.ID); got != nil || f.scheduleEvents() != 0 {
					t.Fatalf("before the damage: notice %+v, %d events", got, f.scheduleEvents())
				}
				tc.damage(t, f)
				f.c.review(t.Context())
				got := f.listedNotice(t, sc.ID)
				if got == nil || got.Code != tc.code || got.Message != tc.message {
					t.Fatalf("enabled %v: notice %+v", enabled, got)
				}
				if f.scheduleEvents() != 1 {
					t.Fatalf("enabled %v: %d schedules events", enabled, f.scheduleEvents())
				}
				// Looking again finds the same: nothing more is sent.
				f.c.review(t.Context())
				if f.scheduleEvents() != 1 {
					t.Fatalf("an unchanged notice was sent again: %d events", f.scheduleEvents())
				}
				if row := f.row(t, sc.ID); row.Enabled != enabled || row.Next != sc.Next || row.LastStatus != "" || len(f.queueRows(t)) != 0 {
					t.Fatalf("the notice changed the schedule: %+v", row)
				}
				if tc.repair == nil {
					continue
				}
				tc.repair(t, f)
				f.c.review(t.Context())
				if got := f.listedNotice(t, sc.ID); got != nil || f.scheduleEvents() != 2 {
					t.Fatalf("after the repair: notice %+v, %d events", got, f.scheduleEvents())
				}
			}
		})
	}
}

// A session or workspace the Daemon only does not list yet, or cannot ask
// about, is not taken for gone: no notice without proof.
func TestScheduleNoticeWaitsForProof(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, f *scheduleFixture)
	}{
		{"the session list has not loaded", func(t *testing.T, f *scheduleFixture) {
			f.s.mu.Lock()
			delete(f.s.sessions, "native~s1")
			f.s.mu.Unlock()
		}},
		{"the Provider is stopped", func(t *testing.T, f *scheduleFixture) {
			f.deleteSession("native~s1")
			f.lifecycle("stopped")
			f.s.mu.Lock()
			f.s.health["native"] = Health{}
			f.s.mu.Unlock()
		}},
		{"the Provider restarts", func(t *testing.T, f *scheduleFixture) {
			f.deleteSession("native~s1")
			f.lifecycle("restarting")
		}},
		{"State has not caught up with the registry", func(t *testing.T, f *scheduleFixture) {
			if _, err := f.db.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES('ws','proj',?,'')", f.dir); err != nil {
				t.Fatal(err)
			}
			f.s.mu.Lock()
			delete(f.s.projects, "proj")
			f.s.mu.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduleFixture(t)
			sc := f.create(t, sessionSchedule(nil))
			tc.damage(t, f)
			f.c.review(t.Context())
			if got := f.listedNotice(t, sc.ID); got != nil || f.scheduleEvents() != 0 {
				t.Fatalf("notice %+v, %d events", got, f.scheduleEvents())
			}
		})
	}
}

// The Daemon looks as soon as a session, a project or a Provider changes, not
// at the next due time or the next timer: a deleted session's schedule has
// its notice at once. An edit that points the schedule at a session that is
// there, or deleting the schedule, clears it at once too.
func TestScheduleNoticeFollowsChangesAtOnce(t *testing.T) {
	f := newScheduleFixture(t)
	edited := f.create(t, sessionSchedule(nil))
	deleted := f.create(t, sessionSchedule(obj{"minute": 10 * 60}))
	// What the two saves asked for is done by the first look.
	select {
	case <-f.c.again:
	default:
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		f.c.watch(ctx)
	}()
	defer func() {
		cancel()
		<-stopped
	}()
	// The first look is over before anything changes.
	waitFor(t, func() bool {
		f.c.runMu.Lock()
		defer f.c.runMu.Unlock()
		return f.c.notices != nil
	})
	f.native.mu.Lock()
	f.native.sessions["s2"] = true
	f.native.mu.Unlock()
	f.s.mu.Lock()
	other := f.queueFixture.row
	other.Key, other.Native, other.Title = "native~s2", "s2", "다른 세션"
	f.s.sessions[other.Key] = other
	f.s.mu.Unlock()
	f.deleteSession("native~s1")
	noticed := func(id string) func() bool {
		return func() bool {
			f.c.runMu.Lock()
			defer f.c.runMu.Unlock()
			_, ok := f.c.notices[id]
			return ok
		}
	}
	waitFor(t, noticed(edited.ID))
	waitFor(t, noticed(deleted.ID))
	w := f.call(t, http.MethodPatch, "/api/schedules/"+edited.ID, obj{"session": "native~s2"})
	var answer schedule
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != http.StatusOK || answer.Attention != nil {
		t.Fatalf("edit = %d %s", w.Code, w.Body)
	}
	if got := f.listedNotice(t, edited.ID); got != nil {
		t.Fatalf("after the edit %+v", got)
	}
	if w := f.call(t, http.MethodDelete, "/api/schedules/"+deleted.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", w.Code)
	}
	waitFor(t, func() bool {
		f.c.runMu.Lock()
		defer f.c.runMu.Unlock()
		return len(f.c.notices) == 0
	})
	// An edit of the text alone leaves a notice that still holds.
	kept := f.create(t, sessionSchedule(obj{"session": "native~s2", "minute": 11 * 60}))
	f.deleteSession("native~s2")
	waitFor(t, noticed(kept.ID))
	w = f.call(t, http.MethodPatch, "/api/schedules/"+kept.ID, obj{"text": "고친 메시지"})
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.Attention == nil || answer.Attention.Code != "deleted" {
		t.Fatalf("a text edit = %d %s", w.Code, w.Body)
	}
}

// A run whose workspace folder is gone fails without turning the schedule
// off: the folder can come back.
func TestScheduleRunFailsWhileItsFolderIsGone(t *testing.T) {
	f := newScheduleFixture(t)
	sc := f.create(t, newSessionSchedule(nil))
	if err := os.Remove(f.dir); err != nil {
		t.Fatal(err)
	}
	f.at(seoul(t, f, 11, 9, 0, 1))
	f.step(t)
	got := f.row(t, sc.ID)
	if got.LastStatus != "failed" || got.LastDetail != "작업 경로 폴더를 찾을 수 없어 실행하지 못했습니다." || !got.Enabled || got.Next != seoul(t, f, 12, 9, 0, 0).UnixMilli() {
		t.Fatalf("%+v", got)
	}
	if len(f.opened()) != 0 || len(f.queueRows(t)) != 0 {
		t.Fatalf("opened %d, queue %+v", len(f.opened()), f.queueRows(t))
	}
}

func TestScheduleNoticesAreAnnouncedToTheBrowserOnly(t *testing.T) {
	if !slices.Contains(daemonFeatures, "schedule-attention-v1") {
		t.Fatal("schedule-attention-v1 is not announced")
	}
	if slices.Contains(gatewayFeatures, "schedule-attention-v1") {
		t.Fatal("the Gateway requires schedule-attention-v1 of its Daemon")
	}
}

// A due time just before the previous turn ends. Only automatic interval
// messages skip it. One-off, calendar and manual sends wait in the queue.
func TestScheduleBusySessionPolicyAndDelivery(t *testing.T) {
	for _, mode := range []string{"once", "daily", "interval", "manual"} {
		t.Run(mode, func(t *testing.T) {
			f := newScheduleFixture(t)
			opts := obj{}
			switch mode {
			case "once":
				opts = obj{"repeat": "once", "at": f.now().Add(time.Hour).UnixMilli(), "minute": 0}
			case "interval", "manual":
				opts = obj{"repeat": "interval", "every": 30, "minute": 0}
			}
			sc := f.create(t, sessionSchedule(opts))
			f.s.mu.Lock()
			f.s.submitting[f.queueFixture.row.Key] = true
			f.s.mu.Unlock()
			if mode == "manual" {
				w := f.call(t, http.MethodPost, "/api/schedules/"+sc.ID+"/run", nil)
				if w.Code != http.StatusOK {
					t.Fatalf("run: %d %s", w.Code, w.Body)
				}
			} else {
				f.at(time.UnixMilli(sc.Next))
				f.step(t)
			}
			got := f.row(t, sc.ID)
			rows := f.queueRows(t)
			if mode == "interval" {
				if got.LastStatus != "passed" || !strings.Contains(got.LastDetail, "아직 실행 중") || len(rows) > 0 {
					t.Fatalf("wanted a skipped run: %+v queue %+v", got, rows)
				}
				f.turnEnds()
				f.step(t)
				if len(f.queueRows(t)) > 0 || f.native.sent() != 0 {
					t.Fatal("a skipped message was sent late")
				}
				f.at(time.UnixMilli(got.Next))
				f.step(t)
				got, rows = f.row(t, sc.ID), f.queueRows(t)
			}
			if got.LastStatus != "queued" || len(rows) != 1 {
				t.Fatalf("wanted one queued message: %+v queue %+v", got, rows)
			}
			id := rows[0].ID
			if mode != "interval" {
				f.drain(t, id)
				if f.native.sent() != 0 || f.state(t, id) != "waiting" {
					t.Fatal("sent before the session became free")
				}
				f.turnEnds()
			}
			f.drain(t, id)
			f.drain(t, id)
			if f.native.sent() != 1 || f.receipts(t) != 1 || len(f.queueRows(t)) != 0 {
				t.Fatalf("writes %d, receipts %d, queue %+v", f.native.sent(), f.receipts(t), f.queueRows(t))
			}
		})
	}
}
