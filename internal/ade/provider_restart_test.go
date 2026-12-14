//go:build linux

package ade

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// restartHarness boots one Provider through initProviders, backed by a
// fixture process that is this test binary serving a minimal Native API.
type restartHarness struct {
	t      *testing.T
	s      *State
	dir    string
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
}

// shortenRestartTimings replaces the package timings for one test and puts
// them back after the harness has shut down (cleanups run last-in first-out).
func shortenRestartTimings(t *testing.T, change func()) {
	saved := []any{providerRestartDelay, providerRestartMaxDelay, providerRestartLimit, providerRestartWindow, providerHealthEvery, providerHealthTimeout, providerHangAfter, providerHangChecks, providerHangBusyAfter}
	t.Cleanup(func() {
		providerRestartDelay, providerRestartMaxDelay = saved[0].(time.Duration), saved[1].(time.Duration)
		providerRestartLimit, providerRestartWindow = saved[2].(int), saved[3].(time.Duration)
		providerHealthEvery, providerHealthTimeout = saved[4].(time.Duration), saved[5].(time.Duration)
		providerHangAfter, providerHangChecks = saved[6].(time.Duration), saved[7].(int)
		providerHangBusyAfter = saved[8].(time.Duration)
	})
	change()
}

func newRestartHarness(t *testing.T, edit func(*Config), before func(*State, Config)) *restartHarness {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile")
	if err := os.MkdirAll(filepath.Join(profile, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(binary, filepath.Join(dir, "fixture")); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "serve")
	if err = os.WriteFile(launcher, []byte("#!/bin/sh\nexec ./fixture -test.run '^TestProviderRestartFixture$' -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ID: "native", Name: "Native", Protocol: "v2", Executable: launcher, Profile: profile, PluginPolicy: "disabled"}
	if edit != nil {
		edit(&cfg)
	}
	data, err := json.Marshal([]Config{cfg})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "providers.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	s := newState()
	registry, _, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.registry = registry
	if before != nil {
		before(s, cfg)
	}
	h := &restartHarness{t: t, s: s, dir: dir, cfg: cfg}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	t.Cleanup(func() {
		h.shutdown()
		registry.db.Close()
		h.reapFixtures()
	})
	if err = s.initProviders(h.ctx, []Config{cfg}, dir, ""); err != nil {
		t.Fatal(err)
	}
	return h
}

// capturePushes gives the harness's State a push service nobody sends from,
// so a test sees each message the Daemon would send.
func (h *restartHarness) capturePushes() chan pushMessage {
	inbox := make(chan pushMessage, 64)
	h.s.mu.Lock()
	h.s.push = &pushService{inbox: inbox, now: time.Now}
	h.s.mu.Unlock()
	return inbox
}

// takePushes returns what was posted so far.
func takePushes(inbox chan pushMessage) []pushMessage {
	var out []pushMessage
	for {
		select {
		case msg := <-inbox:
			out = append(out, msg)
		default:
			return out
		}
	}
}

func (h *restartHarness) shutdown() {
	if h.closed {
		return
	}
	h.closed = true
	h.cancel()
	h.s.closeProviders()
}

// reapFixtures kills only fixture processes this test started that are
// still alive, each identified by its command line before the signal.
func (h *restartHarness) reapFixtures() {
	for _, pid := range h.starts() {
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			continue
		}
		cmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if strings.Contains(string(cmdline), "TestProviderRestartFixture") {
			h.t.Errorf("fixture %d outlived the Daemon", pid)
			_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
		}
		_ = unix.Close(fd)
	}
}

// starts lists the PID of every fixture start, including those that crashed.
func (h *restartHarness) starts() []int {
	data, _ := os.ReadFile(filepath.Join(h.dir, "starts"))
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if field, _, _ := strings.Cut(line, " "); field != "" {
			if pid, err := strconv.Atoi(field); err == nil {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}

// startTimes lists when each fixture start happened.
func (h *restartHarness) startTimes() []time.Time {
	data, _ := os.ReadFile(filepath.Join(h.dir, "starts"))
	var times []time.Time
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if _, field, ok := strings.Cut(line, " "); ok {
			if n, err := strconv.ParseInt(field, 10, 64); err == nil {
				times = append(times, time.Unix(0, n))
			}
		}
	}
	return times
}

func (h *restartHarness) mark(name string, on bool) {
	h.t.Helper()
	path := filepath.Join(h.dir, name)
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			h.t.Fatal(err)
		}
		return
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		h.t.Fatal(err)
	}
}

// hang makes only the fixture with this PID stop answering its health check.
func (h *restartHarness) hang(pid int) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, "hang"), []byte(strconv.Itoa(pid)), 0600); err != nil {
		h.t.Fatal(err)
	}
}

// noRestartPending fails when an automatic restart goroutine is still there.
func noRestartPending(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, "autoRestart") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("an automatic restart is still pending:\n%s", stacks)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *restartHarness) view() obj {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.providerViews()[0]
}

func (h *restartHarness) waitFor(what string, timeout time.Duration, ok func(obj) bool) obj {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		v := h.view()
		if ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%s: lifecycle=%v pid=%v error=%q restarts=%v nextRestartAt=%v", what, v["lifecycle"], v["pid"], v["error"], v["restarts"], v["nextRestartAt"])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *restartHarness) running() (int, string) {
	h.t.Helper()
	v := h.waitFor("provider did not become ready", 15*time.Second, func(v obj) bool { return v["lifecycle"] == "running" && v["pid"].(int) != 0 })
	return v["pid"].(int), v["epoch"].(string)
}

// kill ends the Native leader as a crash would. The PID still names our
// child: it is reaped only after the Provider observes the exit.
func (h *restartHarness) kill(pid int) {
	h.t.Helper()
	fd := testPIDFD(h.t, pid)
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil {
		h.t.Fatal(err)
	}
}

func (h *restartHarness) action(name, epoch string) *httptest.ResponseRecorder {
	h.t.Helper()
	body := strings.NewReader(`{"epoch":"` + epoch + `"}`)
	req := httptest.NewRequest("POST", "/api/providers/native/"+name, body)
	req.SetPathValue("id", "native")
	req.SetPathValue("action", name)
	w := httptest.NewRecorder()
	h.s.providerAction(h.ctx, h.dir, "")(w, req)
	return w
}

// quiet asserts that no further fixture starts happen for a while.
func (h *restartHarness) quiet(d time.Duration) {
	h.t.Helper()
	n := len(h.starts())
	time.Sleep(d)
	if after := len(h.starts()); after != n {
		h.t.Fatalf("a Provider process started %d more time(s): %v", after-n, h.view()["lifecycle"])
	}
}

func TestRestartDelayDoublesUpToTheCap(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, 60 * time.Second, 60 * time.Second}
	for n, d := range want {
		if got := restartDelay(n); got != d {
			t.Errorf("restartDelay(%d) = %v, want %v", n, got, d)
		}
	}
	if got := restartDelay(200); got != 60*time.Second {
		t.Errorf("a large attempt count overflowed: %v", got)
	}
}

func TestProviderRestartsAfterUnexpectedExit(t *testing.T) {
	shortenRestartTimings(t, func() { providerRestartDelay = 20 * time.Millisecond })
	h := newRestartHarness(t, nil, nil)
	pid, epoch := h.running()
	key := "native~s1"
	h.s.mu.Lock()
	h.s.sessions[key] = Session{Key: key, Native: "s1", Provider: "native"}
	h.s.submitting[key] = true
	h.s.live[key] = &textPreview{}
	h.s.mu.Unlock()

	h.kill(pid)
	v := h.waitFor("the Provider was not restarted", 15*time.Second, func(v obj) bool {
		return v["lifecycle"] == "running" && v["pid"].(int) != 0 && v["pid"] != pid
	})
	if v["epoch"] == epoch {
		t.Fatal("the restarted Provider kept the old epoch")
	}
	if v["restarts"] != 1 {
		t.Fatalf("restarts = %v, want 1", v["restarts"])
	}
	if _, ok := v["nextRestartAt"]; ok {
		t.Fatalf("a running Provider advertises a pending restart: %v", v["nextRestartAt"])
	}
	h.s.mu.Lock()
	submitting, live := h.s.submitting[key], h.s.live[key]
	h.s.mu.Unlock()
	if submitting || live != nil {
		t.Fatalf("state of the ended process survived: submitting=%v live=%v", submitting, live)
	}
	if n := len(h.starts()); n != 2 {
		t.Fatalf("%d fixture starts, want 2", n)
	}
}

func TestProviderAutoRestartBacksOffAndStopsAtTheLimit(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerRestartDelay = 40 * time.Millisecond
		providerRestartMaxDelay = 150 * time.Millisecond
	})
	h := newRestartHarness(t, nil, nil)
	pushes := h.capturePushes()
	pid, _ := h.running()
	// Every automatic attempt now exits before it is ready.
	h.mark("crash", true)
	h.kill(pid)
	v := h.waitFor("the limit was not reached", 20*time.Second, func(v obj) bool { return v["lifecycle"] == "failed" })
	// One push when the restarts give up, none for the attempts before.
	if got := takePushes(pushes); len(got) != 1 || got[0].Kind != "provider" || got[0].Tag != "ez-provider-native" ||
		!strings.HasPrefix(got[0].Body, "Native · ") || !strings.Contains(got[0].Body, "5회") {
		t.Fatalf("pushes at the limit: %+v", got)
	}
	problem, _ := v["error"].(string)
	if !strings.Contains(problem, "자동 재시작") || !strings.Contains(problem, "5회") {
		t.Fatalf("limit problem = %q", problem)
	}
	if v["restarts"] != 5 {
		t.Fatalf("restarts = %v, want 5", v["restarts"])
	}
	if _, ok := v["nextRestartAt"]; ok {
		t.Fatal("a Provider at the limit advertises another attempt")
	}
	times := h.startTimes()
	if len(times) != 6 {
		t.Fatalf("%d fixture starts, want the first and 5 automatic ones", len(times))
	}
	for i := 2; i < len(times); i++ {
		// The gap before attempt i also holds attempt i-1's failed start.
		want := restartDelay(i - 1)
		if gap := times[i].Sub(times[i-1]); gap < want {
			t.Errorf("attempt %d came %v after the previous one, want at least %v", i, gap, want)
		}
	}
	h.quiet(500 * time.Millisecond)

	// A manual start clears the count: the next crash is restarted again.
	h.mark("crash", false)
	if w := h.action("start", v["epoch"].(string)); w.Code != 200 {
		t.Fatalf("manual start: %d %s", w.Code, w.Body)
	}
	pid, _ = h.running()
	if v := h.view(); v["restarts"] != nil || v["error"] != "" {
		t.Fatalf("a manual start kept the count: restarts=%v error=%q", v["restarts"], v["error"])
	}
	h.kill(pid)
	h.waitFor("a crash after a manual start was not restarted", 15*time.Second, func(v obj) bool {
		return v["lifecycle"] == "running" && v["pid"].(int) != 0 && v["pid"] != pid
	})
	if got := takePushes(pushes); len(got) != 0 {
		t.Fatalf("a restart that worked was announced: %+v", got)
	}
	// Giving up again after the user's start is announced again.
	pid, _ = h.running()
	h.mark("crash", true)
	h.kill(pid)
	h.waitFor("the limit was not reached again", 20*time.Second, func(v obj) bool { return v["lifecycle"] == "failed" })
	h.quiet(300 * time.Millisecond)
	if got := takePushes(pushes); len(got) != 1 || got[0].Kind != "provider" {
		t.Fatalf("pushes at the second limit: %+v", got)
	}
}

func TestProviderAutoRestartWindowForgetsOldAttempts(t *testing.T) {
	c := &providerControl{}
	now := time.Now()
	for i := range 5 {
		c.restartTimes = append(c.restartTimes, now.Add(-providerRestartWindow-time.Duration(5-i)*time.Second))
	}
	if n := c.recentRestarts(now); n != 0 {
		t.Fatalf("%d restarts counted after a quiet window", n)
	}
	c.restartTimes = append(c.restartTimes, now.Add(-time.Minute))
	if n := c.recentRestarts(now); n != 1 {
		t.Fatalf("%d restarts counted, want 1", n)
	}
}

func TestProviderIsNotRestartedWhenItShouldStayDown(t *testing.T) {
	t.Run("manual startup policy", func(t *testing.T) {
		shortenRestartTimings(t, func() { providerRestartDelay = 10 * time.Millisecond })
		h := newRestartHarness(t, func(c *Config) { c.StartupPolicy = "manual" }, nil)
		pushes := h.capturePushes()
		t.Cleanup(func() { noPushes(t, pushes) })
		v := h.view()
		if w := h.action("start", v["epoch"].(string)); w.Code != 200 {
			t.Fatalf("manual start: %d %s", w.Code, w.Body)
		}
		pid, _ := h.running()
		h.kill(pid)
		h.waitFor("the Provider did not fail", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "failed" })
		h.quiet(400 * time.Millisecond)
	})
	t.Run("stopped intent", func(t *testing.T) {
		// A back-off longer than the test: the decision has to come when
		// the end is seen, not when the restart is due.
		shortenRestartTimings(t, func() { providerRestartDelay = time.Hour })
		h := newRestartHarness(t, nil, nil)
		pushes := h.capturePushes()
		t.Cleanup(func() { noPushes(t, pushes) })
		pid, _ := h.running()
		// Another writer (for example an older Daemon) recorded a stop.
		if err := h.s.setStopped(h.cfg, true); err != nil {
			t.Fatal(err)
		}
		h.kill(pid)
		h.waitFor("the Provider did not fail", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "failed" })
		h.quiet(400 * time.Millisecond)
		// No restart was ever counted or announced.
		if v := h.view(); v["restarts"] != nil || v["nextRestartAt"] != nil {
			t.Fatalf("a restart was planned for a stopped Provider: restarts=%v next=%v", v["restarts"], v["nextRestartAt"])
		}
	})
	t.Run("Daemon shutdown", func(t *testing.T) {
		shortenRestartTimings(t, func() { providerRestartDelay = time.Hour })
		h := newRestartHarness(t, nil, nil)
		pushes := h.capturePushes()
		pid, _ := h.running()
		h.kill(pid)
		h.waitFor("no restart was planned", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "restarting" && v["nextRestartAt"] != nil })
		closed := make(chan struct{})
		go func() { h.shutdown(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("shutdown waited for the pending restart")
		}
		noRestartPending(t)
		if n := len(h.starts()); n != 1 {
			t.Fatalf("%d fixture starts, want 1", n)
		}
		noPushes(t, pushes)
	})
}

// noPushes fails when anything was posted: a Provider that stays down by
// decision, or one still being restarted, is not announced.
func noPushes(t *testing.T, inbox chan pushMessage) {
	t.Helper()
	if got := takePushes(inbox); len(got) != 0 {
		t.Fatalf("announced: %+v", got)
	}
}

func TestStopDuringBackOffCancelsTheRestart(t *testing.T) {
	// The stopped intent alone would also keep the process away once the
	// back-off ends; the long delay shows the pending restart itself ends.
	shortenRestartTimings(t, func() { providerRestartDelay = time.Hour })
	h := newRestartHarness(t, nil, nil)
	pid, _ := h.running()
	h.kill(pid)
	v := h.waitFor("no restart was planned", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "restarting" && v["nextRestartAt"] != nil })
	if w := h.action("stop", v["epoch"].(string)); w.Code != 200 {
		t.Fatalf("stop during back-off: %d %s", w.Code, w.Body)
	}
	noRestartPending(t)
	if v := h.view(); v["lifecycle"] != "stopped" || v["nextRestartAt"] != nil || v["restarts"] != nil {
		t.Fatalf("after stop: lifecycle=%v nextRestartAt=%v restarts=%v", v["lifecycle"], v["nextRestartAt"], v["restarts"])
	}
	if n := len(h.starts()); n != 1 {
		t.Fatalf("%d fixture starts, want 1", n)
	}
}

func TestStartDuringBackOffReplacesTheRestart(t *testing.T) {
	shortenRestartTimings(t, func() { providerRestartDelay = time.Hour })
	h := newRestartHarness(t, nil, nil)
	pid, _ := h.running()
	h.kill(pid)
	v := h.waitFor("no restart was planned", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "restarting" && v["nextRestartAt"] != nil })
	if w := h.action("start", v["epoch"].(string)); w.Code != 200 {
		t.Fatalf("start during back-off: %d %s", w.Code, w.Body)
	}
	noRestartPending(t)
	v = h.view()
	if v["lifecycle"] != "running" || v["pid"] == pid || v["restarts"] != nil || v["nextRestartAt"] != nil {
		t.Fatalf("after start: lifecycle=%v pid=%v restarts=%v nextRestartAt=%v", v["lifecycle"], v["pid"], v["restarts"], v["nextRestartAt"])
	}
	if n := len(h.starts()); n != 2 {
		t.Fatalf("%d fixture starts, want 2", n)
	}
}

// markBeforeBoot writes the fixture's marker files before initProviders starts
// the Provider.
func markBeforeBoot(t *testing.T, names ...string) func(*State, Config) {
	return func(_ *State, cfg Config) {
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(filepath.Dir(cfg.Profile), name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// publishedLifecycles lists, in order, each lifecycle the Provider was
// published with to the browsers.
func (h *restartHarness) publishedLifecycles() []string {
	h.t.Helper()
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	var seen []string
	for _, e := range h.s.history {
		if e.Kind != "providers" {
			continue
		}
		var views []obj
		if err := json.Unmarshal(e.Data, &views); err != nil || len(views) != 1 {
			h.t.Fatalf("providers event %s: %v", e.Data, err)
		}
		if lifecycle, _ := views[0]["lifecycle"].(string); len(seen) == 0 || seen[len(seen)-1] != lifecycle {
			seen = append(seen, lifecycle)
		}
	}
	return seen
}

// diagnosticsCodes lists the codes of the Provider's diagnostics events,
// oldest first.
func (h *restartHarness) diagnosticsCodes() []string {
	var codes []string
	for _, e := range h.s.diag.recent(diagEventLimit) {
		if e.Provider == h.cfg.ID {
			codes = append([]string{e.Code}, codes...)
		}
	}
	return codes
}

// A Provider whose first start fails is started again by the Daemon, as one
// that ended unexpectedly is: the Daemon gets ready without anyone starting
// it. The reason shows as the Provider's error while the next attempt waits,
// and the failure stays among the diagnostics events after that attempt
// worked. The Provider is never shown failed on the way.
func TestAProviderWhoseFirstStartFailsIsStartedAgain(t *testing.T) {
	shortenRestartTimings(t, func() { providerRestartDelay = 300 * time.Millisecond })
	h := newRestartHarness(t, nil, markBeforeBoot(t, "crash-once", "events"))
	v := h.waitFor("the failed first start was not followed by another attempt", 10*time.Second, func(v obj) bool {
		return v["lifecycle"] == "restarting" && v["nextRestartAt"] != nil
	})
	if problem, _ := v["error"].(string); !strings.Contains(problem, "OpenCode를 시작할 수 없습니다") || !strings.Contains(problem, "exited before readiness") {
		t.Fatalf("the reason of the failed start is not shown while the next attempt waits: %q", problem)
	}
	if blockers := readinessBlockers(t, h.s); !slices.Equal(blockers, []string{"Native 자동 재시작 중"}) {
		t.Fatalf("blockers while the next attempt waits: %q", blockers)
	}
	h.running()
	h.waitFor("the event stream did not open", 10*time.Second, func(obj) bool {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		return h.s.health["native"].Stream
	})
	if blockers := readinessBlockers(t, h.s); len(blockers) != 0 {
		t.Fatalf("the Daemon is not ready after the second attempt: %q", blockers)
	}
	if v := h.view(); v["restarts"] != 1 || v["error"] != "" {
		t.Fatalf("after the second attempt: restarts=%v error=%q", v["restarts"], v["error"])
	}
	if n := len(h.starts()); n != 2 {
		t.Fatalf("%d fixture starts, want 2", n)
	}
	if codes := h.diagnosticsCodes(); len(codes) < 2 || !slices.Equal(codes[:2], []string{"provider.start", "provider.restart"}) ||
		slices.Contains(codes[2:], "provider.start") || slices.Contains(codes[2:], "provider.restart") {
		t.Fatalf("diagnostics events of the Provider: %q", codes)
	}
	if seen := h.publishedLifecycles(); slices.Contains(seen, "failed") {
		t.Fatalf("the Provider was shown failed on the way: %q", seen)
	}
}

// A Provider that fails every start is tried as many times as one that keeps
// ending, then left failed with the reason; the only failed state it is
// ever shown in is that last one.
func TestAProviderThatNeverStartsIsLeftFailedAtTheLimit(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerRestartDelay = 20 * time.Millisecond
		providerRestartMaxDelay = 80 * time.Millisecond
	})
	h := newRestartHarness(t, nil, markBeforeBoot(t, "crash"))
	v := h.waitFor("the limit was not reached", 20*time.Second, func(v obj) bool {
		return v["lifecycle"] == "failed" && v["restarts"] == providerRestartLimit
	})
	problem, _ := v["error"].(string)
	if !strings.Contains(problem, "자동 재시작") || !strings.Contains(problem, "exited before readiness") {
		t.Fatalf("problem at the limit = %q", problem)
	}
	h.quiet(300 * time.Millisecond)
	noRestartPending(t)
	if n := len(h.starts()); n != providerRestartLimit+1 {
		t.Fatalf("%d fixture starts, want the first and %d automatic ones", n, providerRestartLimit)
	}
	if seen := h.publishedLifecycles(); !slices.Equal(seen, []string{"restarting", "failed"}) {
		t.Fatalf("lifecycles shown: %q", seen)
	}
	// Its epoch is the one a start by the user names.
	if w := h.action("start", h.view()["epoch"].(string)); w.Code != 503 {
		t.Fatalf("a start of the Provider that still cannot start: %d %s", w.Code, w.Body)
	}
}

func TestAutoRestartIsAnOptionalDaemonFeature(t *testing.T) {
	if !slices.Contains(daemonFeatures, "provider-autorestart") || slices.Contains(gatewayFeatures, "provider-autorestart") {
		t.Fatal("provider-autorestart must be offered by the Daemon and not required by the Gateway")
	}
}

func TestUpdateReadinessNamesAnAutomaticRestart(t *testing.T) {
	shortenRestartTimings(t, func() { providerRestartDelay = time.Hour })
	h := newRestartHarness(t, nil, nil)
	pid, _ := h.running()
	h.kill(pid)
	h.waitFor("no restart was planned", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "restarting" && v["nextRestartAt"] != nil })
	if blockers := readinessBlockers(t, h.s); !slices.Equal(blockers, []string{"Native 자동 재시작 중"}) {
		t.Fatalf("blockers during back-off: %q", blockers)
	}
	// During the attempt itself the admission lock is held.
	h.s.mu.Lock()
	h.s.controls["native"].nextRestart = time.Time{}
	h.s.mu.Unlock()
	c := h.s.control("native")
	c.admission.Lock()
	blockers := readinessBlockers(t, h.s)
	c.admission.Unlock()
	if !slices.Equal(blockers, []string{"Native 자동 재시작 중"}) {
		t.Fatalf("blockers during an attempt: %q", blockers)
	}
}

func TestHungProviderIsRestarted(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerRestartDelay = 300 * time.Millisecond
		providerHealthEvery = 50 * time.Millisecond
		providerHealthTimeout = 400 * time.Millisecond
		providerHangAfter = 1200 * time.Millisecond
		providerHangChecks = 3
	})
	h := newRestartHarness(t, nil, nil)
	pid, _ := h.running()

	// Answers slower than usual but within the health timeout are not a hang.
	h.mark("slow", true)
	h.quiet(2 * time.Second)
	if v := h.view(); v["pid"] != pid || v["lifecycle"] != "running" {
		t.Fatalf("a slow Provider was replaced: lifecycle=%v pid=%v", v["lifecycle"], v["pid"])
	}
	h.mark("slow", false)

	// No answer at all for longer than the threshold ends the process.
	h.hang(pid)
	fd := testPIDFD(t, pid)
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(10 * time.Second)
	for {
		n, err := unix.Poll(fds, 100)
		if err == nil && n == 1 {
			break
		}
		if err != nil && !errors.Is(err, unix.EINTR) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hung Provider was not ended: %v", h.view()["lifecycle"])
		}
	}
	if v := h.view(); v["lifecycle"] != "restarting" || !strings.Contains(v["error"].(string), "응답하지 않아") {
		t.Fatalf("after ending the hung process: lifecycle=%v error=%q", v["lifecycle"], v["error"])
	}
	h.waitFor("the hung Provider was not restarted", 15*time.Second, func(v obj) bool {
		return v["lifecycle"] == "running" && v["pid"].(int) != 0 && v["pid"] != pid
	})
}

// A Provider that misses a check or two and then answers is slow, however
// long ago its last answer was.
func TestAFewMissedChecksAreNotAHang(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerHealthEvery = 50 * time.Millisecond
		providerHealthTimeout = 300 * time.Millisecond
		providerHangAfter = 10 * time.Millisecond
		providerHangChecks = 8
	})
	h := newRestartHarness(t, nil, nil)
	pid, _ := h.running()
	h.hang(pid)
	// Two or three checks time out; far fewer than the eight that count.
	time.Sleep(900 * time.Millisecond)
	h.mark("hang", false)
	h.quiet(1500 * time.Millisecond)
	if v := h.view(); v["pid"] != pid || v["lifecycle"] != "running" {
		t.Fatalf("a Provider that missed a few checks was replaced: lifecycle=%v pid=%v", v["lifecycle"], v["pid"])
	}
}

// Many checks failing quickly are not a hang either until the Provider has
// had its time to answer: a burst of load fails several in a row.
func TestFailedChecksWithinTheGraceAreNotAHang(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerHealthEvery = 30 * time.Millisecond
		providerHealthTimeout = 60 * time.Millisecond
		providerHangAfter = time.Hour
		providerHangChecks = 2
	})
	h := newRestartHarness(t, nil, nil)
	pid, _ := h.running()
	h.hang(pid)
	// Well over two failed checks, a moment compared with the grace.
	time.Sleep(900 * time.Millisecond)
	h.mark("hang", false)
	h.quiet(1200 * time.Millisecond)
	if v := h.view(); v["pid"] != pid || v["lifecycle"] != "running" {
		t.Fatalf("a Provider within its grace was replaced: lifecycle=%v pid=%v", v["lifecycle"], v["pid"])
	}
}

// ended reports whether the process behind fd, a pidfd, ends within wait.
func ended(t *testing.T, fd int, wait time.Duration) bool {
	t.Helper()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(wait)
	for {
		n, err := unix.Poll(fds, 50)
		if err == nil && n == 1 {
			return true
		}
		if err != nil && !errors.Is(err, unix.EINTR) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// A Provider whose health check does not answer but whose stream still
// delivers events is at work, not hung. Once the events stop too, it is.
func TestAProviderThatStillSendsEventsIsNotHung(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerRestartDelay = 300 * time.Millisecond
		providerHealthEvery = 30 * time.Millisecond
		providerHealthTimeout = 100 * time.Millisecond
		providerHangAfter = 400 * time.Millisecond
		providerHangChecks = 2
	})
	h := newRestartHarness(t, nil, nil)
	h.mark("events", true)
	pid, _ := h.running()
	h.waitFor("the event stream did not open", 10*time.Second, func(obj) bool {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		return h.s.health["native"].Stream
	})
	fd := testPIDFD(t, pid)
	h.hang(pid)
	// Several times the threshold, with every check failing.
	if ended(t, fd, 2*time.Second) {
		t.Fatalf("a Provider that still sends events was ended: %v", h.view()["lifecycle"])
	}
	if v := h.view(); v["pid"] != pid || v["lifecycle"] != "running" {
		t.Fatalf("a Provider that still sends events was replaced: lifecycle=%v pid=%v", v["lifecycle"], v["pid"])
	}
	h.mark("events", false)
	if !ended(t, fd, 10*time.Second) {
		t.Fatalf("the Provider that went silent was not ended: %v", h.view()["lifecycle"])
	}
	if v := h.view(); v["lifecycle"] != "restarting" || !strings.Contains(v["error"].(string), "응답하지 않아") {
		t.Fatalf("after ending the silent process: lifecycle=%v error=%q", v["lifecycle"], v["error"])
	}
}

// While a response runs on the Provider, a silence that would end an idle
// process does not end it; the longer threshold does. Another Provider's
// response does not lengthen the wait.
func TestAHangDuringAResponseTakesLongerToTell(t *testing.T) {
	for _, test := range []struct {
		name    string
		session Session
		patient bool
	}{
		{"a response on this Provider", Session{Key: "k", Provider: "native", Status: "running"}, true},
		{"a retry on this Provider", Session{Key: "k", Provider: "native", Status: "retry"}, true},
		{"a compaction on this Provider", Session{Key: "k", Provider: "native", Status: "idle", Compaction: SessionCompaction{State: "running"}}, true},
		{"a response on another Provider", Session{Key: "k", Provider: "other", Status: "running"}, false},
		{"a finished response", Session{Key: "k", Provider: "native", Status: "succeeded"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			shortenRestartTimings(t, func() {
				providerRestartDelay = 300 * time.Millisecond
				providerHealthEvery = 30 * time.Millisecond
				providerHealthTimeout = 100 * time.Millisecond
				providerHangAfter = 400 * time.Millisecond
				providerHangBusyAfter = 3 * time.Second
				providerHangChecks = 2
			})
			h := newRestartHarness(t, nil, nil)
			pid, _ := h.running()
			h.s.mu.Lock()
			h.s.sessions[test.session.Key] = test.session
			h.s.mu.Unlock()
			fd := testPIDFD(t, pid)
			h.hang(pid)
			hung := time.Now()
			early := ended(t, fd, 1800*time.Millisecond)
			if early == test.patient {
				t.Fatalf("ended within 1.8 s = %v, want %v", early, !test.patient)
			}
			if !test.patient {
				return
			}
			if !ended(t, fd, 10*time.Second) {
				t.Fatalf("the Provider that hung during a response was never ended: %v", h.view()["lifecycle"])
			}
			// The Daemon counts from the last answer, which is up to a
			// check and its wait earlier than the mark was written.
			if took, least := time.Since(hung), providerHangBusyAfter-providerHealthEvery-providerHealthTimeout; took < least {
				t.Fatalf("ended after %s, before the %s a response is given", took, providerHangBusyAfter)
			}
		})
	}
}

// The exporter takes a session for idle only while its Provider's state is
// Native's (State.reconciledLocked). A real process gets there by itself:
// its stream connects, a reconcile reads it under that connection. It is
// lost when the process ends and reached again by the next process. Without
// a stream it is never reached.
func TestProviderStateIsNativesOnlyUnderAReconciledStream(t *testing.T) {
	shortenRestartTimings(t, func() {
		providerRestartDelay = 1500 * time.Millisecond
		providerHealthEvery = 30 * time.Millisecond
		providerHealthTimeout = 400 * time.Millisecond
	})
	h := newRestartHarness(t, nil, nil)
	reconciled := func() bool {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		return h.s.reconciledLocked("native")
	}
	pid, _ := h.running()
	// Running and answering, but the fixture offers no stream yet.
	h.quiet(500 * time.Millisecond)
	if reconciled() {
		t.Fatal("the state counts as Native's without an event stream")
	}
	h.mark("events", true)
	h.waitFor("the state never became Native's under the stream", 15*time.Second, func(obj) bool { return reconciled() })
	h.kill(pid)
	h.waitFor("the Provider was not seen ending", 10*time.Second, func(v obj) bool { return v["lifecycle"] == "restarting" })
	if reconciled() {
		t.Fatal("the state still counts as Native's after the process ended")
	}
	h.waitFor("the next process did not start", 15*time.Second, func(v obj) bool {
		return v["lifecycle"] == "running" && v["pid"].(int) != 0 && v["pid"] != pid
	})
	h.waitFor("the state never became Native's again", 15*time.Second, func(obj) bool { return reconciled() })
}

// TestProviderRestartFixture is the Native process of the tests above. It
// answers just enough of the API for launch and for an update readiness check
// (no session runs, nothing waits for an answer), and reads marker files in
// its working directory: "crash" exits before serving, "crash-once" does so
// once and removes itself, "hang" holding its PID never answers the health
// check, "slow" answers it late, "events" opens an event stream that sends an
// event every 20 ms for as long as the file is there.
func TestProviderRestartFixture(t *testing.T) {
	args := flag.Args()
	if len(args) != 5 || args[0] != "serve" {
		t.Skip("provider restart fixture")
	}
	log, err := os.OpenFile("starts", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(log, "%d %d\n", os.Getpid(), time.Now().UnixNano())
	_ = log.Close()
	exists := func(name string) bool { _, err := os.Stat(name); return err == nil }
	if exists("crash") {
		os.Exit(3)
	}
	if os.Remove("crash-once") == nil {
		fmt.Fprintln(os.Stderr, "stand-in: this start fails")
		os.Exit(3)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		if mark, _ := os.ReadFile("hang"); string(mark) == strconv.Itoa(os.Getpid()) {
			<-r.Context().Done()
			return
		}
		if exists("slow") {
			time.Sleep(150 * time.Millisecond)
		}
		_, _ = io.WriteString(w, `{"data":{"version":"2.4.3"}}`)
	})
	mux.HandleFunc("GET /api/event", func(w http.ResponseWriter, r *http.Request) {
		if !exists("events") {
			http.NotFound(w, r)
			return
		}
		for n := 0; exists("events") && r.Context().Err() == nil; n++ {
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"e%d\",\"type\":\"server.heartbeat\"}\n\n", n)
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
		// Left open and silent, as a stopped process leaves it.
		<-r.Context().Done()
	})
	mux.HandleFunc("GET /api/model", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"providerID":"demo","id":"demo","enabled":true}]}`)
	})
	mux.HandleFunc("GET /api/agent", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"build"}]}`)
	})
	mux.HandleFunc("GET /api/session/active", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{}}`)
	})
	for _, path := range []string{"GET /api/permission/request", "GET /api/form"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"data":[]}`)
		})
	}
	t.Fatal(http.ListenAndServe(net.JoinHostPort("127.0.0.1", args[4]), mux))
}

// A suite may shorten the limit for a responding Provider, but only to whole
// seconds above the limit for an idle one; anything else stops the Daemon
// before a Provider starts, and an unset variable leaves three minutes.
func TestTheTestModelShortensTheLimitForARespondingProvider(t *testing.T) {
	shortenRestartTimings(t, func() {})
	t.Setenv(testHangBusyLimit, "")
	if err := applyTestHangBusyLimit(); err != nil || providerHangBusyAfter != 3*time.Minute {
		t.Fatalf("unset: %v, limit %s", err, providerHangBusyAfter)
	}
	for _, raw := range []string{"30", "29", "0", "-5", "1.5", "90s", "601"} {
		t.Setenv(testHangBusyLimit, raw)
		if err := applyTestHangBusyLimit(); err == nil || providerHangBusyAfter != 3*time.Minute {
			t.Fatalf("%q: %v, limit %s", raw, err, providerHangBusyAfter)
		}
	}
	t.Setenv(testHangBusyLimit, "100")
	if err := applyTestHangBusyLimit(); err != nil || providerHangBusyAfter != 100*time.Second {
		t.Fatalf("100: %v, limit %s", err, providerHangBusyAfter)
	}
}
