package ade

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// timesFixture has three sessions of Project A, last used one, two and three
// days ago, and checks what the Daemon says about when.
type timesFixture struct {
	*scopeFixture
	was map[string]int64 // when each was last used, by Native ID
}

func newTimesFixture(t *testing.T) *timesFixture {
	t.Helper()
	f := &timesFixture{newScopeFixture(t), map[string]int64{}}
	f.inDatabase()
	f.p.refreshRequests = make(chan *Provider, 64)
	for i, id := range []string{"ses_3", "ses_2", "ses_1"} {
		f.was[id] = time.Now().Add(-time.Duration(i+1) * 24 * time.Hour).UnixMilli()
		f.native.put(id, obj{"id": id, "title": id, "location": obj{"directory": f.w1}, "permissions": []any{}, "metadata": obj{"other": "kept"},
			"time": obj{"created": f.was[id], "updated": f.was[id]}})
	}
	f.refresh()
	f.unmoved("before anything")
	return f
}

// at is the time of change of a session as Native tells it.
func (f *timesFixture) at(id string) int64 {
	at, _ := object(f.native.session(id)["time"])["updated"].(float64)
	return int64(at)
}

// work is what a run leaves behind: a later time in Native.
func (f *timesFixture) work(id string) {
	time.Sleep(2 * time.Millisecond) // times are of milliseconds
	f.native.mu.Lock()
	touch(f.native.sessions[id])
	f.native.mu.Unlock()
	f.was[id] = f.at(id)
}

// unmoved checks that every session has the time it was last used, and that
// they are in that order.
func (f *timesFixture) unmoved(what string) {
	f.t.Helper()
	f.s.mu.Lock()
	listed := f.s.summaries()
	f.s.mu.Unlock()
	if len(listed) != len(f.was) {
		f.t.Fatalf("%s: %d sessions", what, len(listed))
	}
	last := int64(0)
	for _, row := range slices.Backward(listed) {
		if row.Updated != f.was[row.Native] {
			f.t.Fatalf("%s: %s was last used %v ago, shown as %v", what, row.Native, time.Since(time.UnixMilli(f.was[row.Native])).Round(time.Second), time.Since(time.UnixMilli(row.Updated)).Round(time.Second))
		}
		if row.Updated < last {
			f.t.Fatalf("%s: %s is not where its time puts it", what, row.Native)
		}
		last = row.Updated
	}
}

// rewritten has the Daemon write the rules it wants to and list the sessions,
// and checks that Native took that for a change of every session.
func (f *timesFixture) rewritten(what string) {
	f.t.Helper()
	before := map[string]int64{}
	for id := range f.was {
		before[id] = f.at(id)
	}
	f.told("session")
	f.recheckAll()
	for id, at := range before {
		if f.at(id) <= at {
			f.t.Fatalf("%s: the rules of %s were not written", what, id)
		}
	}
	f.refresh()
	f.unmoved(what)
	if told := f.told("session"); len(told) != 0 {
		f.t.Fatalf("%s: the pages were told of a change:\n%s", what, strings.Join(told, "\n"))
	}
}

// register adds a Project, as one that the user registers.
func (f *timesFixture) register(id string) {
	f.t.Helper()
	directory := filepath.Join(filepath.Dir(f.b1), id)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		f.t.Fatal(err)
	}
	f.s.mu.Lock()
	f.s.projects[id] = Project{ID: id, Name: id, Directory: directory, Workspaces: []Workspace{{ID: id + "1", Directory: directory}}}
	f.s.projectsChanged()
	f.s.mu.Unlock()
}

func (f *timesFixture) kept(id string) (rows int) {
	f.t.Helper()
	if err := f.s.registry.db.QueryRow("SELECT count(*) FROM session_own_writes WHERE session=?", f.p.ID+"~"+id).Scan(&rows); err != nil {
		f.t.Fatal(err)
	}
	return rows
}

// The boundary rules are written into every session of a Project, and Native
// counts that as a change of each. For the user nothing happened in them.
func TestTheRulesOfTheDaemonDoNotMoveTheSessions(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	if w := f.request(http.MethodDelete, "/api/projects/a/access/use/b"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body.String())
	}
	f.rewritten("the consent taken back")
	f.register("c")
	f.rewritten("a Project registered")
	// The precise check takes over, and the rules leave the sessions.
	f.p.scopeHook = &workspaceHooks{}
	f.native.scopePlugin = filepath.Join(f.p.Profile, boundaryPluginDir)
	f.s.mu.Lock()
	f.s.projectScopeChangedLocked()
	f.s.mu.Unlock()
	f.rewritten("the precise check took over")
	// From then on nothing is written, and nothing is told apart.
	before := f.at("ses_1")
	f.register("d")
	f.recheckAll()
	f.refresh()
	f.unmoved("a Project registered with the precise check")
	if f.at("ses_1") != before {
		t.Fatal("rules were written although the precise check holds")
	}
}

func TestWhatReallyHappensInASessionStillMovesIt(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	f.work("ses_1")
	f.refresh()
	f.unmoved("work in the oldest")
	f.register("c")
	f.rewritten("a Project registered after the work")
	// An event of Native tells of it before the next list does.
	f.work("ses_2")
	f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.renamed", "data": obj{"sessionID": "ses_2", "title": "ses_2",
		"info": obj{"id": "ses_2", "time": obj{"updated": float64(f.was["ses_2"])}}}})
	f.unmoved("an event")
	// One that is late tells of the Daemon's own write.
	f.register("d")
	f.recheckAll()
	f.s.nativeEvent(t.Context(), f.p, obj{"type": "session.renamed", "data": obj{"sessionID": "ses_3", "title": "ses_3",
		"info": obj{"id": "ses_3", "time": obj{"updated": float64(f.at("ses_3"))}}}})
	f.unmoved("an event of the Daemon's own write")
}

// Rows are read from Native when the Daemon starts, and a list may lose one
// for a while. Neither says that something happened in the session.
func TestTheTimesOutliveTheDaemonAndTheRows(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	f.s.mu.Lock()
	for id := range f.was {
		f.s.removeSession(f.p.ID + "~" + id)
	}
	f.s.mu.Unlock()
	f.refresh()
	f.unmoved("the rows came back")

	before := f.s
	f.s = newState()
	f.s.registry, f.s.lifetime = before.registry, before.lifetime
	f.s.projects, f.s.providers, f.s.health, f.s.controls = before.projects, before.providers, before.health, before.controls
	if err := f.s.loadScopeState(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.refresh()
	f.unmoved("the Daemon started again")
	// And it goes on from there.
	f.register("c")
	f.rewritten("a Project registered after the start")
	f.work("ses_1")
	f.refresh()
	f.unmoved("work after the start")
}

func TestAnOldListDoesNotMoveASession(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	// Still on its way while the rules are written once more.
	old := f.native.session("ses_1")
	f.register("c")
	f.recheckAll()
	f.s.save(f.p.inWorkspace("a", Workspace{ID: "w1", Directory: f.w1}), old, "idle", nil)
	f.unmoved("an old list")
	f.refresh()
	f.unmoved("the next one")
}

// A turn's check and the one in the background may write the same session at
// the same time.
func TestTwoWritesOfASessionAtOnceCountAsOne(t *testing.T) {
	for _, order := range []string{"together", "one inside of the other"} {
		t.Run(order, func(t *testing.T) {
			f := newTimesFixture(t)
			f.allow("a", accessUse, "b")
			f.rewritten("another Project allowed")
			f.register("c")
			f.s.projectScope.take(1000)
			var mu sync.Mutex
			both, first, other := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(other) })
			defer release() // a check that fails must not leave the first write waiting
			reads, writes := 0, 0
			f.native.before = func(line string) {
				mu.Lock()
				var wait chan struct{}
				switch line {
				case "GET /api/session/ses_1":
					// Both have read before one writes.
					if reads++; reads == 2 {
						close(both)
					} else if reads == 1 {
						wait = both
					}
				case "PATCH /api/session/ses_1":
					// The first write waits until the other is over.
					if writes++; writes == 1 && order != "together" {
						wait = other
						close(first)
					}
				}
				mu.Unlock()
				if wait != nil {
					<-wait
				}
			}
			var checks sync.WaitGroup
			ended := make(chan struct{}, 2)
			for range 2 {
				checks.Go(func() {
					f.s.recheckProjectScope(t.Context(), f.row.Key, nil)
					ended <- struct{}{}
				})
			}
			if order != "together" {
				for _, wait := range []<-chan struct{}{first, ended} {
					select {
					case <-wait:
					case <-time.After(10 * time.Second):
						t.Fatal("not one write inside of the other")
					}
				}
				f.refresh()
				f.unmoved("while the other write waits")
				release()
			}
			checks.Wait()
			f.native.before = nil
			if writes != 2 {
				t.Fatalf("%d writes", writes)
			}
			f.refresh()
			f.unmoved("after both")
			f.work("ses_1")
			f.refresh()
			f.unmoved("work after both")
		})
	}
}

func TestAWriteThatNativeDoesNotConfirmDoesNotMoveASession(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	// Written, and then not read.
	f.register("c")
	f.native.before = func(line string) {
		if strings.HasPrefix(line, http.MethodPatch) {
			f.native.mu.Lock()
			f.native.unread++
			f.native.mu.Unlock()
		}
	}
	for _, id := range []string{"ses_1", "ses_2", "ses_3"} {
		before := f.at(id)
		f.s.recheckProjectScope(t.Context(), f.p.ID+"~"+id, nil)
		if !f.s.projectScope.sessionFailed(f.p.ID+"~"+id) || f.at(id) == before {
			t.Fatal("the write was confirmed, or never done")
		}
	}
	f.native.before = nil
	f.refresh()
	f.unmoved("not confirmed")
	// The next check finds the rules in place and writes nothing.
	writes := f.native.count("PATCH /api/session/ses_1")
	f.recheckAll()
	f.refresh()
	f.unmoved("checked again")
	if f.native.count("PATCH /api/session/ses_1") != writes {
		t.Fatal("written again")
	}
	f.work("ses_3")
	f.refresh()
	f.unmoved("work after that")
	// Refused: nothing changed, and nothing keeps a later change from showing.
	f.register("d")
	f.native.set(false, true)
	f.recheckAll()
	f.refresh()
	f.unmoved("refused")
	f.native.set(false, false)
	f.work("ses_2")
	f.refresh()
	f.unmoved("work after a refused write")
}

// The Daemon may end in the middle of a write that Native carries out all the
// same.
func TestAWriteCutByTheEndOfTheDaemonDoesNotMoveASession(t *testing.T) {
	f := newTimesFixture(t)
	f.register("c")
	before := f.at("ses_1")
	ctx, end := context.WithCancel(t.Context())
	f.native.before = func(line string) {
		if line == "PATCH /api/session/ses_1" {
			end()
		}
	}
	f.s.recheckProjectScope(ctx, f.row.Key, nil)
	eventually(t, "Native did not write", func() bool { return f.at("ses_1") != before })
	f.native.before = nil
	if err := f.s.loadScopeState(t.Context()); err != nil || f.kept("ses_1") != 1 {
		t.Fatal("not stored", err)
	}
	f.refresh()
	f.unmoved("the write that was cut")
}

// A computer whose clock was wrong and is set back tells earlier times than
// before. They are about what the user does now.
func TestAClockThatIsSetBackHidesNothing(t *testing.T) {
	now := time.Now().UnixMilli()
	o := newOwnWrites()
	o.begin("s", now-1000)
	if got := o.shown("s", now+5); got != now-1000 {
		t.Fatalf("during the write: %d", got-now)
	}
	if _, ok := o.end("s", now+5); !ok {
		t.Fatal("nothing to keep")
	}
	for native, want := range map[int64]int64{now + 5: now - 1000, now + 6: now + 6, now - 1000: now - 1000, now - 9*3600_000: now - 9*3600_000} {
		if got := o.shown("s", native); got != want {
			t.Errorf("%d is shown as %d, want %d", native-now, got-now, want-now)
		}
	}
	// One that tells whole seconds may put the write before its beginning.
	o.begin("r", now-7000)
	if _, ok := o.end("r", now-900); !ok || o.shown("r", now-900) != now-7000 {
		t.Fatal("a time of whole seconds")
	}
	// A Provider whose time did not move wrote nothing down.
	o.begin("s", now+6)
	if _, ok := o.end("s", now+6); ok || o.shown("s", now+5) != now-1000 || o.shown("s", now+6) != now+6 {
		t.Fatal("a write that moved nothing was kept")
	}
	// One that tells no time is left alone.
	o.begin("t", 0)
	if _, ok := o.end("t", 0); ok || o.shown("t", now) != now {
		t.Fatal("kept without a time")
	}
	var none *ownWrites // a State built by hand
	if none.shown("s", 7) != 7 {
		t.Fatal("no record at all")
	}
}

func TestADeletedSessionTakesItsTimeAlong(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	if f.kept("ses_1") != 1 || f.kept("ses_2") != 1 {
		t.Fatal("not stored")
	}
	f.s.mu.Lock()
	row := f.s.sessions[f.row.Key]
	f.s.mu.Unlock()
	if err := f.s.purgeSession(t.Context(), row, ""); err != nil {
		t.Fatal(err)
	}
	if f.kept("ses_1") != 0 || f.kept("ses_2") != 1 || f.s.ownWrites.shown(row.storedKey(), f.at("ses_1")) != f.at("ses_1") {
		t.Fatal("still known")
	}
}

// Sessions that were connected before are offered again with the time they
// were last used.
func TestTheImportListShowsWhenASessionWasLastUsed(t *testing.T) {
	f := newTimesFixture(t)
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	items := []importCandidate{{Native: "ses_1", Directory: f.w1, Updated: f.at("ses_1")}, {Native: "ses_9", Directory: f.w1, Updated: f.at("ses_1")}, {Directory: f.w1}}
	f.s.decorateImportCandidates(f.p, items, nil)
	if items[0].Updated != f.was["ses_1"] || items[1].Updated != f.at("ses_1") || items[2].Updated != 0 {
		t.Fatalf("listed %+v", items)
	}
}

// The search index and the usage ledger read a session again when its time
// moved. The Daemon's own rules have nothing new for either.
func TestTheHistoryIsNotReadAgainForTheRulesOfTheDaemon(t *testing.T) {
	f := newTimesFixture(t)
	db := f.s.registry.db
	index, err := initMessageSearchIndex(db)
	if err != nil {
		t.Fatal(err)
	}
	f.s.searchIndex = index
	if f.s.usage, err = initUsageLedger(db); err != nil {
		t.Fatal(err)
	}
	f.s.usage.ctx = t.Context()
	f.native.messages = map[string][]obj{}
	say := func(n int) {
		f.native.mu.Lock()
		f.native.messages["ses_1"] = append([]obj{{"id": fmt.Sprintf("msg_%d", n), "type": "user", "text": fmt.Sprintf("marker%d", n)}}, f.native.messages["ses_1"]...)
		f.native.mu.Unlock()
	}
	visits := map[string]indexVisit{}
	read := func() (searched, counted bool) {
		t.Helper()
		progress, err := index.loadProgress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		usage, err := f.s.usage.loadProgress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		searched = f.s.indexSessionPage(t.Context(), f.row.Key, progress[f.row.Key], visits)
		counted, err = f.s.ingestUsagePage(t.Context(), f.row.Key, usage[f.row.Key])
		if err != nil {
			t.Fatal(err)
		}
		return searched, counted
	}
	say(1)
	if searched, counted := read(); !searched || !counted {
		t.Fatal("not read at first", searched, counted)
	}
	if searched, counted := read(); searched || counted {
		t.Fatal("read again for nothing", searched, counted)
	}
	f.allow("a", accessUse, "b")
	f.rewritten("another Project allowed")
	if searched, counted := read(); searched || counted {
		t.Fatal("read again for the rules", searched, counted)
	}
	say(2)
	f.work("ses_1")
	f.refresh()
	if searched, counted := read(); !searched || !counted {
		t.Fatal("not read after work", searched, counted)
	}
}
