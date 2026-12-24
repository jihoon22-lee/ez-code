package ade

import (
	"context"
	"errors"
	"log"
	"time"

	"ez-code/internal/progress"
	"ez-code/internal/tasks"
)

const (
	// The sessions are looked at when one of them begins or ends its work, and
	// this often for what was missed.
	followEvery = time.Minute
	// A run that ended this short a time ago may be followed by the next: the
	// queue sends its prompt when the session is free.
	followSettle = 3 * time.Second
)

// run keeps the tasks up to date with the sessions they were given to.
func (t *taskService) run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	// The Native lists may still be loading at boot.
	recovering := true
	var check time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.again:
		case <-timer.C:
		}
		if recovering && time.Now().After(check) {
			recovering = t.recoverOpenings(ctx)
			check = time.Now().Add(followEvery)
		}
		timer.Reset(t.follow(ctx))
	}
}

// look has run look at the sessions. It never blocks: State calls it with
// State.mu held.
func (t *taskService) look() {
	if t == nil {
		return
	}
	select {
	case t.again <- struct{}{}:
	default:
	}
}

// follow tells the tasks what their sessions did, and returns when to look
// again.
func (t *taskService) follow(ctx context.Context) time.Duration {
	now := t.now().UnixMilli()
	next, err := t.reviewed(ctx, now)
	if err != nil {
		roundsFailed(ctx, err)
	}
	rounds, err := t.rounds(ctx, now)
	if err != nil {
		roundsFailed(ctx, err)
		return next
	}
	err = t.store.Follow(ctx, func(stored string) (tasks.Run, bool) {
		run, wait, ok := t.s.runOf(stored, now)
		if wait > 0 {
			next = min(next, wait)
		}
		if round, checks := rounds[stored]; checks {
			run = round.as(run)
		}
		return run, ok
	}, func() (func(), error) { return t.admission.enter(ctx) })
	if err != nil && !errors.Is(err, errUpdateHeld) && ctx.Err() == nil {
		log.Printf("could not bring the tasks up to date with their sessions: %v", err)
	}
	return next
}

// runOf says what a session does or did last. A session that waits for an
// answer, or has a prompt in its queue, is at work. wait is when to look again
// at one whose run has only just ended.
func (s *State) runOf(stored string, now int64) (_ tasks.Run, wait time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, active := s.activeKey(stored)
	row, listed := s.sessions[key]
	r := s.progress[key]
	if !active || !listed || row.storedKey() != stored {
		return tasks.Run{}, 0, false
	}
	busy := s.submitting[key] || s.queued[stored] > 0
	if r == nil {
		return tasks.Run{Working: busy}, 0, true
	}
	sum := s.summary(row, r, now)
	switch {
	case sum.Chore:
		return tasks.Run{Working: busy}, 0, true
	case busy || sum.Busy || sum.State == progress.Reply:
		return tasks.Run{Working: true, Started: sum.Started}, 0, true
	case sum.Ended == 0:
		return tasks.Run{}, 0, true
	}
	if left := sum.Ended + followSettle.Milliseconds() - now; left > 0 {
		return tasks.Run{Working: true, Started: sum.Started}, time.Duration(left) * time.Millisecond, true
	}
	run := tasks.Run{Started: sum.Started, Ended: sum.Ended, Outcome: sum.Outcome}
	if sum.Outcome == "failed" && sum.Note != nil {
		run.Text = sum.Note.Text
	}
	return run, 0, true
}
