package ade

import (
	"context"
	"log"
	"math"
	"sync"
	"time"
)

// When a session last changed is Native's word, and every list is sorted by
// it. Native means any write by that, the boundary rules too that the Daemon
// keeps in its sessions (project_scope.go): with a Project registered or
// allowed, sessions nobody used would read "just now" and stand above the ones
// at work. OpenCode has no write that leaves the time alone. So the Daemon
// remembers when it was the one that wrote, and shows the time from before.

// ownWrite is a stretch of time in which only the Daemon changed a session.
// Only a time inside of it is the Daemon's own. An earlier one is not: it comes
// from a clock that was set back since, and tells what the user does now.
type ownWrite struct {
	since, until int64 // in Native's time, both included
	shown        int64 // when the session was last used
}

func (w ownWrite) covers(native int64) bool { return w.since <= native && native <= w.until }

// ownWrites has the last such stretch of each session, by its stored key. It
// stays when the rows go, with a stopped Provider or an unregistered Project,
// and over a restart, and ends with the session (purgeSession). Its lock is
// taken last.
type ownWrites struct {
	mu   sync.Mutex
	last map[string]ownWrite
	open map[string]*openWrite
}

// openWrite is a write that is not over: what Native calls its time is not
// known yet.
type openWrite struct {
	ownWrite
	before  int64 // Native's time when it began
	ended   int64 // the latest time after one of the writers
	writers int
}

func newOwnWrites() *ownWrites {
	return &ownWrites{last: map[string]ownWrite{}, open: map[string]*openWrite{}}
}

// shown is when the session was last used, by the time Native tells for it.
func (o *ownWrites) shown(session string, native int64) int64 {
	if o == nil { // a State built by hand in a test
		return native
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if w := o.open[session]; w != nil && w.covers(native) {
		return w.shown
	}
	if w, ok := o.last[session]; ok && w.covers(native) {
		return w.shown
	}
	return native
}

// begin is called right before a write, with the time Native told just now, or
// 0 when it tells none. Two writes at once, one for a turn and one in the
// background, are one stretch.
func (o *ownWrites) begin(session string, native int64) {
	if native == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if w := o.open[session]; w != nil {
		w.writers++
		return
	}
	w := &openWrite{ownWrite{time.Now().UnixMilli(), math.MaxInt64, native}, native, 0, 1}
	if last, ok := o.last[session]; ok && last.covers(native) {
		w.since, w.shown = last.since, last.shown // nothing happened in between
	}
	o.open[session] = w
}

// ownWriteLate is how long Native may still take over a write whose answer
// the Daemon did not wait for.
const ownWriteLate = time.Second

// end is called when the write is over, with the time Native tells now, or 0
// when it did not answer. In that case the write, if there is one, is of about
// this moment: Native runs on this computer and has its clock. It returns the
// stretch to store, if there is a new one.
func (o *ownWrites) end(session string, native int64) (ownWrite, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	w := o.open[session]
	if w == nil {
		return ownWrite{}, false
	}
	if native == 0 {
		native = time.Now().Add(ownWriteLate).UnixMilli()
	}
	w.ended = max(w.ended, native)
	if w.writers--; w.writers > 0 {
		return ownWrite{}, false
	}
	delete(o.open, session)
	if w.ended == w.before {
		return ownWrite{}, false // a Provider for which this is no change
	}
	w.since, w.until = min(w.since, w.ended), w.ended
	o.last[session] = w.ownWrite
	return w.ownWrite, true
}

func (o *ownWrites) forget(session string) {
	o.mu.Lock()
	delete(o.last, session)
	o.mu.Unlock()
}

// ownWrite runs a write of the Daemon's own to the session. before is the time
// Native tells for it now; write returns the one after it.
func (s *State) ownWrite(ctx context.Context, session string, before int64, write func() (after int64, err error)) error {
	s.ownWrites.begin(session, before)
	after := int64(0)
	defer func() {
		w, ok := s.ownWrites.end(session, after)
		if !ok {
			return
		}
		// Also when the caller has gone, as it does when the Daemon ends.
		if _, err := s.registry.db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO session_own_writes(session,since,until,shown) VALUES(?,?,?,?)
			ON CONFLICT(session) DO UPDATE SET since=excluded.since, until=excluded.until, shown=excluded.shown`, session, w.since, w.until, w.shown); err != nil {
			log.Printf("the time of %s is known until the Daemon ends: %v", session, err)
		}
	}()
	var err error
	after, err = write()
	if nativeStatus(err) != 0 {
		after = time.Now().UnixMilli() // it answered, so what it did is done
	}
	return err
}

// loadOwnWrites reads them when the Daemon starts, before it lists a session.
func (s *State) loadOwnWrites(ctx context.Context) error {
	rows, err := s.registry.db.QueryContext(ctx, "SELECT session,since,until,shown FROM session_own_writes")
	if err != nil {
		return err
	}
	defer rows.Close()
	last := map[string]ownWrite{}
	for rows.Next() {
		var session string
		var w ownWrite
		if err := rows.Scan(&session, &w.since, &w.until, &w.shown); err != nil {
			return err
		}
		last[session] = w
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.ownWrites.mu.Lock()
	s.ownWrites.last = last
	s.ownWrites.mu.Unlock()
	return nil
}
