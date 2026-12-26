package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"time"
)

// Automatic restart of a Provider whose process ended while it was running.
// The timings are variables so tests can shorten them.
var (
	// The wait before the first automatic restart, doubled for each later
	// one in the window up to providerRestartMaxDelay.
	providerRestartDelay    = time.Second
	providerRestartMaxDelay = 60 * time.Second
	// A Provider that keeps ending is left failed for the user once it has
	// been restarted this many times within the window. A quiet window, or
	// any Start, Restart or Stop by the user, clears the count.
	providerRestartLimit  = 5
	providerRestartWindow = 10 * time.Minute
	// The health check runs every providerHealthEvery and waits up to
	// providerHealthTimeout for an answer, as Native calls always have. A
	// process counts as hung after providerHangChecks failed checks in a row
	// that also span providerHangAfter without any answer: a single slow
	// answer, a long pause or a burst of load is not enough, and 30 s is the
	// time a fresh process gets to answer its first check. An event received
	// from the process's stream is an answer too: a process that still sends
	// events is working, however long its health check takes.
	providerHealthEvery   = 5 * time.Second
	providerHealthTimeout = 20 * time.Second
	providerHangAfter     = 30 * time.Second
	providerHangChecks    = 3
	// Ending the process also ends the responses running on it, and a busy
	// process answers late. While a session of the Provider is responding,
	// give it this long with no answer, plus a bounded allowance for
	// measured host stalls (providerStalls.busyLimit).
	providerHangBusyAfter = 3 * time.Minute
)

// testHangBusyLimit is the variable through which a suite on an isolated
// instance with the test model shortens providerHangBusyAfter, so that it can
// watch a Provider that stops answering during a response be ended without
// waiting three minutes. It must stay above providerHangAfter, or a responding
// Provider could not be told from an idle one.
const testHangBusyLimit = "EZ_CODE_TEST_PROVIDER_HANG_BUSY_SECONDS"

// applyTestHangBusyLimit reads testHangBusyLimit. The Daemon calls it only
// with the test model on, before any Provider starts.
func applyTestHangBusyLimit() error {
	raw := os.Getenv(testHangBusyLimit)
	if raw == "" {
		return nil
	}
	seconds, err := strconv.Atoi(raw)
	limit := time.Duration(seconds) * time.Second
	if err != nil || limit <= providerHangAfter || limit > 10*time.Minute {
		return fmt.Errorf("%s=%q: give whole seconds above %d and at most 600", testHangBusyLimit, raw, int(providerHangAfter.Seconds()))
	}
	providerHangBusyAfter = limit
	log.Printf("test model: a Provider whose session is responding is ended after %s without an answer", limit)
	return nil
}

// restartDelay is the wait before an automatic restart that follows n
// others in the window.
func restartDelay(n int) time.Duration {
	d := providerRestartDelay
	for range n {
		if d >= providerRestartMaxDelay {
			break
		}
		d *= 2
	}
	return min(d, providerRestartMaxDelay)
}

// recentRestarts counts the automatic restarts within the window and forgets
// older ones. Callers hold State.mu.
func (c *providerControl) recentRestarts(now time.Time) int {
	c.restartTimes = slices.DeleteFunc(c.restartTimes, func(at time.Time) bool { return now.Sub(at) >= providerRestartWindow })
	return len(c.restartTimes)
}

// cancelRestart drops a planned automatic restart and the count, because the
// user has now decided what the Provider should do. Callers hold State.mu.
func (c *providerControl) cancelRestart() {
	c.restartGen++
	c.autoRestart = false
	c.nextRestart = time.Time{}
	c.restartTimes = nil
	if c.restartStop != nil {
		close(c.restartStop)
		c.restartStop = nil
	}
}

// restartAllowed reports whether a Provider may be started again without the
// user. The persisted intent is checked separately, outside State.mu.
// Callers hold State.mu.
func (s *State) restartAllowed(ctx context.Context, c *providerControl) bool {
	return ctx.Err() == nil && !s.providersClosing && s.controls[c.config.ID] == c && c.invalid == "" && !c.signedOut && c.config.StartupPolicy != "manual"
}

// settledRunning reports whether p is the running process of its Provider
// and no start or stop is under way, so that it may be ended for not
// answering.
func (s *State) settledRunning(p *Provider) bool {
	c := s.control(p.ID)
	if c == nil || !c.admission.TryRLock() {
		return false
	}
	defer c.admission.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providers[p.ID] == p && c.lifecycle == "running"
}

// responding reports whether a session of p's Provider has a response or a
// compaction running, as far as the Daemon has been told.
func (s *State) responding(p *Provider) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		if session.Provider == p.ID && (executing(session.Status) || session.Compaction.State == "running") {
			return true
		}
	}
	return false
}

func (s *State) stoppedIntent(control *providerControl) (bool, error) {
	s.mu.Lock()
	c, unsaved := control.config, control.unsavedIntent
	s.mu.Unlock()
	if unsaved != nil {
		return *unsaved, nil
	}
	var stopped bool
	err := s.registry.db.QueryRow("SELECT stopped FROM provider_intent WHERE id=? AND profile=?", c.ID, c.Profile).Scan(&stopped)
	if errors.Is(err, sql.ErrNoRows) {
		// Never stopped or started by the user: it runs by its startup policy.
		return false, nil
	}
	return stopped, err
}

// planRestart decides what follows an unexpected end, or a failed automatic
// restart: another attempt after a back-off, or "failed" for the user. gen is
// the control's restart generation when the end was seen; a user action since
// then has decided already.
func (s *State) planRestart(ctx context.Context, c *providerControl, gen uint64, cause, workspace, model string) {
	s.mu.Lock()
	cfg := c.config
	s.mu.Unlock()
	stopped, err := s.stoppedIntent(c)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.restartGen != gen {
		return
	}
	now := time.Now()
	n := c.recentRestarts(now)
	c.nextRestart = time.Time{}
	switch {
	case err != nil || stopped || !s.restartAllowed(ctx, c):
		c.autoRestart = false
		c.lifecycle, c.problem = "failed", cause
		reason := "자동 재시작 대상이 아니어서 다시 시작하지 않습니다."
		if stopped {
			reason = "사용자가 중지한 Provider라 다시 시작하지 않습니다."
		}
		s.note("info", "provider.restart.off", diagEvent{Provider: cfg.ID, Message: reason})
	case n >= providerRestartLimit:
		c.autoRestart = false
		c.lifecycle = "failed"
		c.problem = fmt.Sprintf("%d분 안에 자동 재시작을 %d회 시도해 더 이상 다시 시작하지 않습니다. 로그를 확인한 뒤 시작하세요. (%s)", int(providerRestartWindow.Minutes()), n, cause)
		s.note("error", "provider.restart.limit", diagEvent{Provider: cfg.ID, Message: fmt.Sprintf("%d분 안에 자동 재시작을 %d회 시도해 더 이상 다시 시작하지 않습니다.", int(providerRestartWindow.Minutes()), n)})
		// Once per give-up: only a Start, Restart or Stop by the user clears
		// the count, and post never blocks under State.mu.
		s.push.post(providerPush(cfg, n))
	default:
		delay := restartDelay(n)
		s.note("info", "provider.restart", diagEvent{Provider: cfg.ID, Message: fmt.Sprintf("%s 뒤 다시 시작합니다 (%d분 안 %d번째).", delay.Round(time.Millisecond), int(providerRestartWindow.Minutes()), n+1)})
		c.autoRestart = true
		c.lifecycle, c.problem = "restarting", cause
		c.nextRestart = now.Add(delay)
		stop := make(chan struct{})
		c.restartStop = stop
		// Under State.mu and before closeProviders marks the Daemon closing,
		// so its Wait covers this goroutine.
		s.background.Add(1)
		go s.autoRestart(ctx, c, gen, stop, delay, workspace, model)
	}
	s.emit("", "providers", s.providerViews())
}

// autoRestart waits out the back-off, then starts the Provider the way boot
// does, holding its control and admission locks.
func (s *State) autoRestart(ctx context.Context, c *providerControl, gen uint64, stop <-chan struct{}, delay time.Duration, workspace, model string) {
	defer s.background.Done()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-stop:
		return
	case <-timer.C:
	}
	c.op.Lock()
	defer c.op.Unlock()
	c.admission.Lock()
	defer c.admission.Unlock()
	s.mu.Lock()
	cfg := c.config
	s.mu.Unlock()
	stopped, err := s.stoppedIntent(c)
	s.mu.Lock()
	if c.restartGen != gen || !c.autoRestart {
		s.mu.Unlock()
		return
	}
	if err != nil || stopped || !s.restartAllowed(ctx, c) {
		c.autoRestart = false
		c.nextRestart = time.Time{}
		c.lifecycle = "failed"
		s.emit("", "providers", s.providerViews())
		s.mu.Unlock()
		return
	}
	c.restartStop = nil
	c.nextRestart = time.Time{}
	c.restartTimes = append(c.restartTimes, time.Now())
	p := s.providers[cfg.ID]
	s.emit("", "providers", s.providerViews())
	s.mu.Unlock()
	// The ended process left its control's cancel and done behind.
	s.halt(c, p)
	if err := s.launch(ctx, c, workspace, model); err == nil {
		return
	}
	s.mu.Lock()
	cause := c.problem
	s.mu.Unlock()
	s.planRestart(ctx, c, gen, cause, workspace, model)
}
