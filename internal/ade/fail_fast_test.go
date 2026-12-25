package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// recordExits replaces the process exit with a recorder and sends fatal
// output to a temporary crash file instead of the test's stderr.
func recordExits(t *testing.T) (<-chan int, func() string) {
	t.Helper()
	exits := make(chan int, 4)
	previousExit, previousStderr := failFastExit, crashStderr
	failFastExit = func(code int) { exits <- code }
	crashStderr = io.Discard
	path := filepath.Join(t.TempDir(), "crash.log")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	crashRecord.Lock()
	previousFile := crashRecord.file
	crashRecord.file = file
	crashRecord.Unlock()
	t.Cleanup(func() {
		crashRecord.Lock()
		crashRecord.file = previousFile
		crashRecord.Unlock()
		file.Close()
		failFastExit, crashStderr = previousExit, previousStderr
	})
	return exits, func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func testAdmission(t *testing.T) *releaseAdmission {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	applyTestStoreSchema(t, db)
	admission, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	return admission
}

// The defect: net/http recovers a handler panic and keeps serving, but an
// inline Lock/Unlock pair around the panic leaves the state lock held for
// good while GET /ipc still answers. The Daemon must end instead.
func TestHandlerPanicUnderTheStateLockEndsTheDaemon(t *testing.T) {
	exits, crash := recordExits(t)
	s := newState()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/half-written", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		panic("half-written state")
		// s.mu.Unlock() is never reached.
	})
	server := httptest.NewServer(daemonHandler(testAdmission(t), mux))
	defer server.Close()
	res, err := http.Get(server.URL + "/api/half-written?token=secret-value")
	if err == nil {
		res.Body.Close()
	}
	select {
	case code := <-exits:
		if code != exitHandlerPanic {
			t.Fatalf("exit code %d, want %d", code, exitHandlerPanic)
		}
	default:
		t.Fatal("the process exit was not called; the state lock stays held while the server keeps serving")
	}
	got := crash()
	for _, want := range []string{"half-written state", "GET /api/half-written", "goroutine ", "fail_fast_test.go"} {
		if !strings.Contains(got, want) {
			t.Errorf("crash record lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "secret-value") || strings.Contains(got, "token=") {
		t.Errorf("crash record holds the query string:\n%s", got)
	}
}

func TestAbortedHandlerDoesNotEndTheProcess(t *testing.T) {
	exits, crash := recordExits(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/abort", func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	})
	server := httptest.NewServer(daemonHandler(testAdmission(t), mux))
	defer server.Close()
	if res, err := http.Get(server.URL + "/api/abort"); err == nil {
		res.Body.Close()
		t.Fatal("an aborted handler still produced a response")
	}
	select {
	case code := <-exits:
		t.Fatalf("http.ErrAbortHandler ended the process with %d", code)
	default:
	}
	if got := crash(); got != "" {
		t.Fatalf("an abort was recorded as a crash:\n%s", got)
	}
}

// Streaming, WebSocket and terminal keystrokes keep working through the
// Daemon's handler chain; keystrokes still skip the admission watermark,
// which only works while admission sees the mux itself.
func TestDaemonHandlerKeepsStreamsAndTerminalIO(t *testing.T) {
	exits, _ := recordExits(t)
	previous := sseHeartbeat
	sseHeartbeat = 20 * time.Millisecond
	t.Cleanup(func() { sseHeartbeat = previous })
	s, mux, processes := setupTerminalRoutes(t)
	mux.HandleFunc("GET /api/events", s.events)
	admission := testAdmission(t)
	view := createFixtureTerminal(t, mux)
	process := <-processes
	server := httptest.NewServer(daemonHandler(admission, mux))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/events?multiplex=1", nil)
	events, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	buffer := make([]byte, 4096)
	seen := ""
	for !strings.Contains(seen, "event: heartbeat") {
		n, err := events.Body.Read(buffer)
		if err != nil {
			t.Fatalf("event stream ended before a heartbeat: %v (%q)", err, seen)
		}
		seen += string(buffer[:n])
	}

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/workspaces/a/terminals/" + view.ID + "/ws?epoch=daemon-epoch"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	if _, err := process.output.Write([]byte("through-the-chain")); err != nil {
		t.Fatal(err)
	}
	if kind, data, err := conn.Read(ctx); err != nil || kind != websocket.MessageBinary || string(data) != "through-the-chain" {
		t.Fatalf("ws frame %v %q %v", kind, data, err)
	}

	before := admission.watermark.Load()
	input, _ := http.NewRequest("POST", server.URL+"/api/workspaces/a/terminals/"+view.ID+"/input", strings.NewReader(`{"epoch":"daemon-epoch","data":"bHM="}`))
	input.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(input)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		t.Fatalf("terminal input returned %d", res.StatusCode)
	}
	if got := admission.watermark.Load(); got != before {
		t.Fatalf("a keystroke moved the admission watermark from %d to %d", before, got)
	}
	select {
	case code := <-exits:
		t.Fatalf("a working request ended the process with %d", code)
	default:
	}
}

func TestGatewayHandlerPanicEndsTheGateway(t *testing.T) {
	exits, crash := recordExits(t)
	g := newStaticGateway(t)
	g.api = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/abort" {
			panic(http.ErrAbortHandler)
		}
		panic("gateway fault")
	}
	server := httptest.NewServer(g.handler)
	defer server.Close()
	get := func(path string) {
		req, _ := http.NewRequest("GET", server.URL+path, nil)
		req.Host = staticTestHost
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}
	get("/api/abort")
	select {
	case code := <-exits:
		t.Fatalf("an aborted proxy copy ended the Gateway with %d", code)
	default:
	}
	get("/api/fault?code=secret")
	select {
	case code := <-exits:
		if code != exitHandlerPanic {
			t.Fatalf("exit code %d", code)
		}
	default:
		t.Fatal("a Gateway handler panic did not end the process")
	}
	if got := crash(); !strings.Contains(got, "gateway fault") || !strings.Contains(got, "GET /api/fault") || strings.Contains(got, "secret") {
		t.Fatalf("crash record:\n%s", got)
	}
}

func runWatchdog(t *testing.T, mu *sync.Mutex) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	previousLimit, previousEvery := stateLockStallLimit, stateLockProbeEvery
	stateLockStallLimit, stateLockProbeEvery = 300*time.Millisecond, 5*time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); watchLock(ctx, mu, "state lock") }()
	// Restore the variables only after the goroutine that read them is gone.
	t.Cleanup(func() {
		cancel()
		<-done
		stateLockStallLimit, stateLockProbeEvery = previousLimit, previousEvery
	})
	return cancel, done
}

func TestStateLockStallEndsTheDaemon(t *testing.T) {
	exits, crash := recordExits(t)
	// This case requires uninterrupted probes. On a busy test host a
	// scheduling gap over three ticks counts as a process pause, resetting
	// the wait. Run the watchdog's clock one interval per actual probe.
	previous, start := watchNow, time.Now()
	var probes atomic.Int64
	watchNow = func() time.Time { return start.Add(time.Duration(probes.Add(1)) * stateLockProbeEvery) }
	t.Cleanup(func() { watchNow = previous }) // after runWatchdog has stopped
	var mu sync.Mutex
	mu.Lock()
	defer mu.Unlock()
	_, done := runWatchdog(t, &mu)
	select {
	case code := <-exits:
		if code != exitStateLockStall {
			t.Fatalf("exit code %d, want %d", code, exitStateLockStall)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a state lock held past the limit did not end the process")
	}
	<-done
	if elapsed := time.Duration(probes.Load()-1) * stateLockProbeEvery; elapsed <= stateLockStallLimit || elapsed > stateLockStallLimit+stateLockProbeEvery {
		t.Errorf("exit after %s of uninterrupted probes, limit %s", elapsed, stateLockStallLimit)
	}
	if got := crash(); !strings.Contains(got, "state lock held for") || !strings.Contains(got, "goroutine ") || !strings.Contains(got, "TestStateLockStallEndsTheDaemon") {
		t.Fatalf("crash record:\n%s", got)
	}
}

func TestBriefStateLockHoldsDoNotTripTheWatchdog(t *testing.T) {
	exits, _ := recordExits(t)
	var mu sync.Mutex
	cancel, done := runWatchdog(t, &mu)
	// Hold for 30 ms of every 60 ms, well past the 300 ms limit in total.
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		mu.Lock()
		time.Sleep(30 * time.Millisecond)
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
	}
	cancel()
	<-done
	select {
	case code := <-exits:
		t.Fatalf("brief holds ended the process with %d", code)
	default:
	}
}

// A lock that many requests queue for is busy, not stuck: it changes hands
// all the time although it is never free when looked at.
func TestQueuedStateLockHoldersDoNotTripTheWatchdog(t *testing.T) {
	exits, _ := recordExits(t)
	var mu sync.Mutex
	cancel, done := runWatchdog(t, &mu)
	stop := make(chan struct{})
	var holders sync.WaitGroup
	for range 8 {
		holders.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				mu.Lock()
				time.Sleep(5 * time.Millisecond)
				mu.Unlock()
			}
		})
	}
	// Four times the 300 ms limit with the lock never left free.
	time.Sleep(1200 * time.Millisecond)
	close(stop)
	holders.Wait()
	cancel()
	<-done
	select {
	case code := <-exits:
		t.Fatalf("a busy lock ended the process with %d", code)
	default:
	}
}

// A process that was paused (a suspended machine, SIGSTOP) finds a long time
// gone at once. The lock was not held through it in any sense that matters.
func TestAPauseOfTheProcessDoesNotTripTheWatchdog(t *testing.T) {
	exits, _ := recordExits(t)
	var mu sync.Mutex
	var skew atomic.Int64
	previous := watchNow
	watchNow = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	mu.Lock()
	cancel, done := runWatchdog(t, &mu)
	// The probe is waiting for the lock when the pause begins.
	time.Sleep(60 * time.Millisecond)
	skew.Store(int64(time.Hour))
	// Held for a third of the 300 ms limit after the pause, then freed.
	time.Sleep(100 * time.Millisecond)
	mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	watchNow = previous
	select {
	case code := <-exits:
		t.Fatalf("the time a pause took ended the process with %d", code)
	default:
	}
}

func TestWatchdogStopsWithTheDaemonEvenWhileTheLockIsHeld(t *testing.T) {
	exits, _ := recordExits(t)
	var mu sync.Mutex
	mu.Lock()
	defer mu.Unlock()
	cancel, done := runWatchdog(t, &mu)
	// Shutdown may hold the lock while it tears down; that is no stall.
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watchdog did not stop with the Daemon")
	}
	select {
	case code := <-exits:
		t.Fatalf("shutdown ended the process with %d", code)
	default:
	}
}

func TestHealthWaitsForTheStateLock(t *testing.T) {
	s := newState()
	s.mu.Lock()
	answered := make(chan *httptest.ResponseRecorder)
	go func() {
		recorder := httptest.NewRecorder()
		s.ipcHealth(recorder, httptest.NewRequest("GET", "/ipc/health", nil))
		answered <- recorder
	}()
	select {
	case <-answered:
		t.Fatal("health answered while the state lock was held")
	case <-time.After(100 * time.Millisecond):
	}
	s.mu.Unlock()
	recorder := <-answered
	var body struct {
		OK  bool
		PID int
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != 200 || !body.OK || body.PID != os.Getpid() {
		t.Fatalf("health %d %s %v", recorder.Code, recorder.Body, err)
	}
}

func TestHealthAnswersWhileAdmissionIsFrozen(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "")
	client := runTestDaemon(t)
	token := strings.Repeat("c", 64)
	change := func(action string) {
		t.Helper()
		res, err := client.Post("http://daemon/ipc/update/admission", "application/json", strings.NewReader(`{"action":"`+action+`","token":"`+token+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s returned %d", action, res.StatusCode)
		}
	}
	change("freeze")
	defer change("thaw")
	res, err := client.Get("http://daemon/ipc/health")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		OK  bool
		PID int
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != 200 || !body.OK || body.PID != os.Getpid() {
		t.Fatalf("frozen health %d %+v %v", res.StatusCode, body, err)
	}
	if !slices.Contains(daemonFeatures, "health-v1") {
		t.Fatal("health-v1 missing from daemonFeatures")
	}
	if slices.Contains(gatewayFeatures, "health-v1") {
		t.Fatal("the Gateway must keep working with a Daemon without health-v1")
	}
}

func TestCrashRecordKeepsOneEarlierCrash(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "daemon-crash.log")
	if err := os.WriteFile(name+".1", []byte("oldest"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("previous crash"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, rotated, err := openCrashRecord(root, "daemon")
	if err != nil || !rotated {
		t.Fatal(rotated, err)
	}
	defer file.Close()
	if b, _ := os.ReadFile(name + ".1"); string(b) != "previous crash" {
		t.Fatalf("kept %q, want the previous crash", b)
	}
	info, err := os.Stat(name)
	if err != nil || info.Size() != 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("fresh record %v %v", info, err)
	}
	file.WriteString("next")
	file.Close()

	// An empty record is no crash: the earlier one stays.
	os.Truncate(name, 0)
	again, rotated, err := openCrashRecord(root, "daemon")
	if err != nil || rotated {
		t.Fatal(rotated, err)
	}
	again.Close()
	if b, _ := os.ReadFile(name + ".1"); string(b) != "previous crash" {
		t.Fatalf("an empty record replaced the kept crash with %q", b)
	}

	// A link planted at the name is never followed out of the root.
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(name)
	if err := os.Symlink(outside, name); err != nil {
		t.Fatal(err)
	}
	linked, _, err := openCrashRecord(root, "gateway")
	if err != nil {
		t.Fatal(err)
	}
	linked.Close()
	if _, err := os.Stat(filepath.Join(root, "gateway-crash.log")); err != nil {
		t.Fatal(err)
	}
	if linked, _, err = openCrashRecord(root, "daemon"); err == nil {
		linked.WriteString("x")
		linked.Close()
	}
	if b, _ := os.ReadFile(outside); len(b) != 0 {
		t.Fatalf("the crash record followed a link out of the root: %q", b)
	}
}

const crashFixtureEnv = "EZ_CODE_TEST_CRASH_FIXTURE"

// TestCrashOutputFixture is re-executed by TestUnrecoveredPanicReachesTheCrashRecord.
func TestCrashOutputFixture(t *testing.T) {
	if os.Getenv(crashFixtureEnv) != "1" {
		t.Skip("crash fixture")
	}
	RecordCrashes("daemon")
	startCrashRecord()
	go panic("fixture goroutine crash")
	select {}
}

func TestUnrecoveredPanicReachesTheCrashRecord(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "daemon-crash.log"), []byte("crash before"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashOutputFixture$")
	cmd.Env = append(os.Environ(), crashFixtureEnv+"=1", "EZ_CODE_INSTANCE_ROOT="+root)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("fixture ended with %v:\n%s", err, output)
	}
	if !strings.Contains(string(output), "fixture goroutine crash") {
		t.Errorf("stderr lost the panic:\n%s", output)
	}
	got, err := os.ReadFile(filepath.Join(root, "daemon-crash.log"))
	if err != nil || !strings.Contains(string(got), "panic: fixture goroutine crash") || !strings.Contains(string(got), "goroutine ") {
		t.Fatalf("crash record %q %v", got, err)
	}
	if kept, _ := os.ReadFile(filepath.Join(root, "daemon-crash.log.1")); string(kept) != "crash before" {
		t.Fatalf("the earlier crash was not kept: %q", kept)
	}
}

// shortWorkLimits shortens the work limits and the watch's pace. Tests stop
// the goroutines that read them before the cleanup puts them back.
func shortWorkLimits(t *testing.T) {
	t.Helper()
	event, refresh, queue, every, late := providerEventLimit, providerRefreshLimit, queueStepLimit, workWatchEvery, workWatchLate
	providerEventLimit, providerRefreshLimit, queueStepLimit, workWatchEvery, workWatchLate = 200*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond, 5*time.Millisecond, time.Second
	t.Cleanup(func() {
		providerEventLimit, providerRefreshLimit, queueStepLimit, workWatchEvery, workWatchLate = event, refresh, queue, every, late
	})
}

// runWorkWatch runs the State's work watch until the test ends.
func runWorkWatch(t *testing.T, s *State) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.watchWork(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func liveness(t *testing.T, s *State) []stalledWork {
	t.Helper()
	recorder := httptest.NewRecorder()
	s.ipcLiveness(recorder, httptest.NewRequest("GET", "/ipc/liveness", nil))
	var body struct {
		PID     int
		Stalled []stalledWork
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || recorder.Code != 200 || body.PID != os.Getpid() || body.Stalled == nil {
		t.Fatalf("liveness %d %s %v", recorder.Code, recorder.Body, err)
	}
	return body.Stalled
}

func stalledNames(stalled []stalledWork) []string {
	var names []string
	for _, work := range stalled {
		names = append(names, work.Work)
	}
	return names
}

// A step past its limit is stopped work until it ends. It is noted once,
// with every goroutine's stack in the role's log.
func TestWorkPastItsLimitIsReportedUntilItEnds(t *testing.T) {
	shortWorkLimits(t)
	var log strings.Builder
	var logMu sync.Mutex
	previous := crashStderr
	crashStderr = writerFunc(func(b []byte) (int, error) { logMu.Lock(); defer logMu.Unlock(); return log.Write(b) })
	t.Cleanup(func() { crashStderr = previous })
	s := newState()
	runWorkWatch(t, s)
	step := s.work.begin("test work", 100*time.Millisecond)
	eventually(t, "a step past its limit was not reported", func() bool {
		return slices.Equal(stalledNames(liveness(t, s)), []string{"test work"})
	})
	time.Sleep(50 * time.Millisecond)
	logMu.Lock()
	dump := log.String()
	logMu.Unlock()
	if strings.Count(dump, "work stalled: test work") != 1 || !strings.Contains(dump, "TestWorkPastItsLimitIsReportedUntilItEnds") {
		t.Fatalf("the role's log after the stall:\n%s", dump)
	}
	var noted int
	for _, e := range s.diag.recent(100) {
		if e.Code == "daemon.stalled" {
			noted++
		}
	}
	if noted != 1 {
		t.Fatalf("the stall was noted %d times, want once", noted)
	}
	step.done()
	eventually(t, "a step that ended is still reported", func() bool { return len(liveness(t, s)) == 0 })
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// Steps that end within their limit, however many, and a loop waiting for
// work, however long, are no stall.
func TestStepsWithinTheirLimitAndWaitingAreNoStall(t *testing.T) {
	shortWorkLimits(t)
	s := newState()
	runWorkWatch(t, s)
	for end := time.Now().Add(600 * time.Millisecond); time.Now().Before(end); {
		step := s.work.begin("busy work", 100*time.Millisecond)
		time.Sleep(20 * time.Millisecond)
		step.done()
		if stalled := liveness(t, s); len(stalled) != 0 {
			t.Fatalf("work that keeps finishing its steps was reported: %+v", stalled)
		}
	}
}

// A process that was paused finds a long time gone at once. The step was not
// at work through it in any sense that matters.
func TestAPauseOfTheProcessIsNoStall(t *testing.T) {
	shortWorkLimits(t)
	var skew atomic.Int64
	previous := watchNow
	watchNow = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	s := newState()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.watchWork(ctx) }()
	step := s.work.begin("paused work", 300*time.Millisecond)
	time.Sleep(60 * time.Millisecond)
	skew.Store(int64(time.Hour))
	// A third of the limit after the pause.
	time.Sleep(100 * time.Millisecond)
	stalled := liveness(t, s)
	step.done()
	cancel()
	<-done
	watchNow = previous
	if len(stalled) != 0 {
		t.Fatalf("the time a pause took was counted as work: %+v", stalled)
	}
}

// The answer takes no lock that stopped work could hold.
func TestLivenessAnswersWhileTheStateLockIsHeld(t *testing.T) {
	s := newState()
	s.mu.Lock()
	defer s.mu.Unlock()
	answered := make(chan []stalledWork, 1)
	go func() { answered <- liveness(t, s) }()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("liveness waited for the state lock")
	}
}

// A watch that stopped looking cannot say the work goes on: that is stopped
// work too.
func TestAWatchThatStoppedLookingIsStoppedWork(t *testing.T) {
	s := newState()
	looked := time.Now().Add(-2 * workWatchLate)
	s.work.looked.Store(&looked)
	if names := stalledNames(liveness(t, s)); !slices.Equal(names, []string{"work watch"}) {
		t.Fatalf("a watch that has not looked for %s: %v", 2*workWatchLate, names)
	}
}

// A refresh of a Provider's state that does not end is stopped work, while
// the state lock is free and GET /ipc/health answers as for a Daemon at
// work. Waiting for the next refresh is not.
func TestAProviderRefreshThatDoesNotEndIsReported(t *testing.T) {
	shortWorkLimits(t)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(native.Close)
	t.Cleanup(free)
	s := newState()
	runWorkWatch(t, s)
	p := &Provider{Config: Config{ID: "one", Protocol: "v2"}, client: native.Client(), address: native.URL, exited: make(chan struct{}), catalog: new(atomic.Pointer[nativeCatalog])}
	queue := &refreshQueue{wake: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	refreshed := make(chan struct{})
	go func() { defer close(refreshed); s.refreshNative(ctx, p, queue) }()
	t.Cleanup(func() { cancel(); free(); <-refreshed })
	time.Sleep(3 * providerRefreshLimit)
	if stalled := liveness(t, s); len(stalled) != 0 {
		t.Fatalf("a refresh loop waiting for work was reported: %+v", stalled)
	}
	// A health check that Native does not answer.
	queue.add(nil, true, false)
	eventually(t, "the refresh that does not end was not reported", func() bool {
		return slices.Equal(stalledNames(liveness(t, s)), []string{"provider one refresh"})
	})
	recorder := httptest.NewRecorder()
	s.ipcHealth(recorder, httptest.NewRequest("GET", "/ipc/health", nil))
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"ok":true`) {
		t.Fatalf("health %d %s", recorder.Code, recorder.Body)
	}
	free()
	eventually(t, "the refresh that ended is still reported", func() bool { return len(liveness(t, s)) == 0 })
}

// A reconcile reads one workspace after another, each within the limit; a
// Native slow to answer and many workspaces make the whole longer than the
// limit. That refresh moves on and is no stall. One that stops on a
// workspace is.
func TestARefreshThatMovesOnFromWorkspaceToWorkspaceIsNoStall(t *testing.T) {
	shortWorkLimits(t)
	providerRefreshLimit = 300 * time.Millisecond
	const workspaces, read = 10, 60 * time.Millisecond
	var stuck atomic.Bool
	var lists atomic.Int32
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session":
			lists.Add(1)
			if stuck.Load() {
				select {
				case <-release:
				case <-r.Context().Done():
				}
			} else {
				time.Sleep(read)
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/session/active":
			_, _ = w.Write([]byte(`{"data":{}}`))
		default:
			_, _ = w.Write([]byte(`{"data":[]}`))
		}
	}))
	t.Cleanup(native.Close)
	t.Cleanup(free)
	s := newState()
	root := t.TempDir()
	for i := range workspaces {
		dir := filepath.Join(root, fmt.Sprint(i))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("project-%d", i)
		s.projects[id] = Project{ID: id, Directory: dir, Workspaces: []Workspace{{ID: fmt.Sprintf("workspace-%d", i), Directory: dir}}}
	}
	runWorkWatch(t, s)
	p := &Provider{Config: Config{ID: "one", Protocol: "v2"}, client: native.Client(), address: native.URL, exited: make(chan struct{}), catalog: new(atomic.Pointer[nativeCatalog])}
	queue := &refreshQueue{wake: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	refreshed := make(chan struct{})
	go func() { defer close(refreshed); s.refreshNative(ctx, p, queue) }()
	t.Cleanup(func() { cancel(); free(); <-refreshed })
	stepsOpen := func() int {
		s.work.mu.Lock()
		defer s.work.mu.Unlock()
		return len(s.work.open)
	}
	began := time.Now()
	queue.add(nil, false, true)
	eventually(t, "the reconcile did not read every workspace", func() bool { return lists.Load() == workspaces && stepsOpen() == 0 })
	if took := time.Since(began); took <= providerRefreshLimit {
		t.Fatalf("the reconcile took %s, not longer than the limit %s: the test shows nothing", took, providerRefreshLimit)
	}
	for _, e := range s.diag.recent(100) {
		if e.Code == "daemon.stalled" {
			t.Fatalf("a refresh that moved on from workspace to workspace was reported: %s", e.Message)
		}
	}
	stuck.Store(true)
	queue.add(nil, false, true)
	eventually(t, "a refresh that stopped on a workspace was not reported", func() bool {
		return slices.Equal(stalledNames(liveness(t, s)), []string{"provider one refresh"})
	})
	free()
	eventually(t, "the refresh that ended is still reported", func() bool { return len(liveness(t, s)) == 0 })
}

func TestLivenessIsAnnouncedToTheSupervisorOnly(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	t.Setenv("EZ_CODE_TEST_MODEL_CONTROL", "")
	client := runTestDaemon(t)
	res, err := client.Get("http://daemon/ipc/liveness")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		PID     int
		Stalled []stalledWork
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != 200 || body.PID != os.Getpid() || body.Stalled == nil || len(body.Stalled) != 0 {
		t.Fatalf("liveness of a Daemon at rest %d %+v %v", res.StatusCode, body, err)
	}
	if !slices.Contains(daemonFeatures, "liveness-v1") {
		t.Fatal("liveness-v1 is not announced")
	}
	if slices.Contains(gatewayFeatures, "liveness-v1") {
		t.Fatal("the Gateway must keep working with a Daemon without liveness-v1")
	}
}
