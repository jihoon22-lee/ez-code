package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// logSink takes what is logged while a test looks on. The log is of the whole
// process, so what an earlier test left running may still write to it.
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *logSink) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.buf.Bytes())
}

func (s *logSink) String() string { return string(s.Bytes()) }

func TestDiagnosticEventsKeepTheLatest(t *testing.T) {
	var d diagEvents
	for i := range diagEventLimit + 10 {
		d.add(diagEvent{Code: "e", Status: i})
	}
	recent := d.recent(100)
	if len(recent) != 100 || recent[0].Status != diagEventLimit+9 || recent[99].Status != diagEventLimit-90 {
		t.Fatalf("%d events, newest %d, oldest %d", len(recent), recent[0].Status, recent[len(recent)-1].Status)
	}
	if all := d.recent(1000); len(all) != diagEventLimit || all[len(all)-1].Status != 10 {
		t.Fatalf("%d kept, oldest %d", len(all), all[len(all)-1].Status)
	}
}

func TestNativePathShapeKeepsOnlyRouteWords(t *testing.T) {
	for path, want := range map[string]string{
		"/api/session/ses_3fA9/message?directory=%2Fhome%2Fsomeone": "/api/session/{}/message",
		"/api/experimental/mcp/my-company-tool?location=x":          "/api/experimental/mcp/{}",
		"/api/experimental/job/job_7/cancel":                        "/api/experimental/job/{}/cancel",
		"/global/health":                                            "/global/health",
	} {
		if got := nativePathShape(path); got != want {
			t.Errorf("%s -> %s, want %s", path, got, want)
		}
	}
}

// A failure carries text from outside ez-code in several places: Native's
// error body, the problem a Provider published (which can end with its own
// last output line), the query of a Native path. None of it may reach the
// diagnostics, which the bundle copies.
func TestDiagnosticsCarryNoTextFromOutside(t *testing.T) {
	const prompt = "PROMPT-SENTINEL please refactor the billing module"
	const key = "sk-diagnostic0123456789abcdef"
	const account = "someone@example.com"
	var logs logSink
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := newState()
	s.startedAt = time.Now().UnixMilli()
	p := &Provider{Config: Config{ID: "p1", Name: account, Executable: "/home/" + account + "/bin/opencode"}}
	s.providers["p1"] = p
	s.controls = map[string]*providerControl{"p1": {config: p.Config, lifecycle: "failed", problem: "Provider를 시작할 수 없습니다. (" + prompt + " " + key + ")"}}
	runningDaemon.Store(s)
	t.Cleanup(func() { runningDaemon.Store(nil) })

	w := httptest.NewRecorder()
	nativeError(w, &nativeHTTPError{provider: "p1", method: "POST", path: "/api/session/ses_1/message", status: 500, detail: prompt + " " + key + " " + account})
	if w.Code != 502 || !strings.Contains(w.Body.String(), "Provider 오류") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	nativeError(httptest.NewRecorder(), &nativeTransportError{"p1", "GET", "/api/session/ses_1/message",
		&url.Error{Op: "Get", URL: "/api/session/ses_1/message", Err: errors.New("dial tcp: connection refused")}})
	// A browser that went away is not a Provider failure.
	nativeError(httptest.NewRecorder(), &nativeTransportError{"p1", "GET", "/api/session/ses_1/message",
		&url.Error{Op: "Get", URL: "/api/session/ses_1/message", Err: context.Canceled}})
	s.note("warn", "session.failed", diagEvent{Provider: "p1", Session: "p1~ses_1", Message: "세션 실행이 실패했습니다."})

	w = httptest.NewRecorder()
	s.diagnostics(w, httptest.NewRequest("GET", "/api/diagnostics", nil))
	body := w.Body.String()
	for _, secret := range []string{prompt, key, account, "PROMPT-SENTINEL", "billing"} {
		if strings.Contains(body, secret) {
			t.Fatalf("diagnostics hold %q: %s", secret, body)
		}
	}
	var out struct {
		Providers []map[string]any `json:"providers"`
		Events    []diagEvent      `json:"events"`
		Daemon    map[string]any   `json:"daemon"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Providers) != 1 || out.Providers[0]["lifecycle"] != "failed" || out.Providers[0]["error"] != nil || out.Providers[0]["name"] != nil {
		t.Fatalf("providers %v", out.Providers)
	}
	// Why a Provider's features are off is answered from the bundle alone.
	if d, _ := out.Providers[0]["distribution"].(map[string]any); d == nil || d["verified"] != false || d["treatAs"] != "" || d["applied"] != "" {
		t.Fatalf("distribution %v", out.Providers[0]["distribution"])
	}
	if len(out.Events) != 3 || out.Events[2].Code != "native.request" || out.Events[2].Status != 500 ||
		out.Events[2].Level != "error" || out.Events[1].Level != "error" ||
		!strings.Contains(out.Events[2].Message, "POST /api/session/{}/message (HTTP 500)") ||
		!strings.Contains(out.Events[1].Message, "연결 실패") || out.Events[0].Code != "session.failed" {
		t.Fatalf("events %+v", out.Events)
	}
	if out.Daemon["pid"] == nil || out.Daemon["version"] != "development" {
		t.Fatalf("daemon %v", out.Daemon)
	}
}

func TestNativeFailureKindReadsNamesAndStatusesOnly(t *testing.T) {
	name, code := nativeFailureKind(obj{"error": obj{"name": "APIError", "data": obj{"message": "the prompt was ...", "statusCode": 503.0}}})
	if name != "APIError" || code != 503 {
		t.Fatalf("%q %d", name, code)
	}
	if name, code = nativeFailureKind(obj{"error": obj{"name": "not a class name: secret text", "statusCode": 42.0}}); name != "" || code != 0 {
		t.Fatalf("%q %d", name, code)
	}
}

func TestCrashRecordsGiveTheKindAndTimeOnly(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("daemon-crash.log.1", at.Format(time.RFC3339Nano)+" pid 7: handler panic: SECRET value\nrequest: GET /api/x\n")
	write("daemon-crash.log", at.Add(time.Hour).Format(time.RFC3339Nano)+" pid 8: state lock held for 31 s\n\ngoroutine 1\n")
	write("gateway-crash.log", "fatal error: concurrent map writes\n")
	write("gateway-crash.log.1", "")
	records := crashRecords(root)
	raw, _ := json.Marshal(records)
	if len(records) != 3 || strings.Contains(string(raw), "SECRET") {
		t.Fatalf("%s", raw)
	}
	kinds := map[string]string{}
	for _, r := range records {
		kinds[r.Role+"/"+r.Kind] = time.UnixMilli(r.At).UTC().Format(time.RFC3339)
	}
	if kinds["daemon/handler-panic"] != at.Format(time.RFC3339) || kinds["daemon/lock-stall"] != at.Add(time.Hour).Format(time.RFC3339) || kinds["gateway/runtime"] == "" {
		t.Fatalf("%v", kinds)
	}
}

func TestSupervisorReportLosesItsPaths(t *testing.T) {
	root := t.TempDir()
	home, _ := os.UserHomeDir()
	report := `{"updated": 1765000000.5, "roles": {"daemon": "ended 10 times in 30 minutes and is left stopped. See ` + root + `/daemon.log, then run scripts/dev start.", "gateway": "running", "other": "x"},
		"standingBy": "could not look: OSError: ` + home + `/x", "daemonAnswers": false}`
	if err := os.WriteFile(filepath.Join(root, "supervisor.json"), []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}
	out := supervisorReport(root)
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), root) || (home != "" && strings.Contains(string(raw), home)) || strings.Contains(string(raw), `"other"`) {
		t.Fatalf("%s", raw)
	}
	if out["updated"] != int64(1765000000500) || out["daemonAnswers"] != false || !strings.Contains(str(out["roles"].(obj)["daemon"]), "<root>/daemon.log") {
		t.Fatalf("%s", raw)
	}
}

// The supervisor writes a stable code next to each English sentence so the
// screen can show the reason in Korean. Only a code of the supervisor's own
// shape and only for the two roles gets through; a record an older supervisor
// wrote has none.
func TestSupervisorReportCarriesItsCodes(t *testing.T) {
	root := t.TempDir()
	write := func(report string) obj {
		if err := os.WriteFile(filepath.Join(root, "supervisor.json"), []byte(report), 0o600); err != nil {
			t.Fatal(err)
		}
		return supervisorReport(root)
	}
	out := write(`{"updated": 1, "roles": {"daemon": "running", "gateway": "waiting for the Daemon"},
		"roleCodes": {"daemon": "running", "gateway": "waiting-for-daemon", "other": "x", "bad": "../etc"},
		"standingBy": "another command is running", "standingByCode": "another-command"}`)
	codes, _ := out["roleCodes"].(obj)
	if codes["daemon"] != "running" || codes["gateway"] != "waiting-for-daemon" || len(codes) != 2 || out["standingByCode"] != "another-command" {
		t.Fatalf("%v", out)
	}
	out = write(`{"updated": 1, "roles": {"daemon": "running"}, "roleCodes": {"daemon": "Not A Code"}, "standingByCode": "x y"}`)
	if codes, _ := out["roleCodes"].(obj); len(codes) != 0 || out["standingByCode"] != nil {
		t.Fatalf("a malformed code got through: %v", out)
	}
	out = write(`{"updated": 1, "roles": {"daemon": "running"}}`)
	if _, ok := out["roleCodes"]; ok {
		t.Fatalf("an older record gained codes: %v", out)
	}
}

// The role log is set aside only while standard output and standard error
// are that file, as the launcher starts a role.
func TestRoleLogIsSetAsideWhileTheRoleRuns(t *testing.T) {
	if path := os.Getenv("EZ_ROLE_LOG_FIXTURE"); path != "" {
		os.Stderr.WriteString(strings.Repeat("x", 100) + "\n")
		if err := rotateRoleLog(path, 50); err != nil {
			os.Exit(3)
		}
		os.Stderr.WriteString("after\n")
		os.Stdout.WriteString("out\n")
		os.Exit(0)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")
	run := func(stdout, stderr *os.File) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestRoleLogIsSetAsideWhileTheRoleRuns$")
		cmd.Env = append(os.Environ(), "EZ_ROLE_LOG_FIXTURE="+path)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	log, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	run(log, log)
	log.Close()
	aside, _ := os.ReadFile(path + ".1")
	now, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(aside), strings.Repeat("x", 100)) || string(now) != "after\nout\n" {
		t.Fatalf("aside %q now %q", aside, now)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}

	// Started any other way (output to another file), nothing is moved.
	os.Remove(path + ".1")
	other, err := os.Create(filepath.Join(dir, "other.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	run(other, other)
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("a log that is not the role's output was set aside")
	}
}

func TestNativeRefusalsAreWarnings(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := newState()
	runningDaemon.Store(s)
	t.Cleanup(func() { runningDaemon.Store(nil) })
	nativeError(httptest.NewRecorder(), &nativeHTTPError{provider: "p1", method: "POST", path: "/api/session/ses_1/abort", status: 409})
	events := s.diag.recent(10)
	if len(events) != 1 || events[0].Level != "warn" || events[0].Status != 409 {
		t.Fatalf("%+v", events)
	}
}

// The scripts resolve the instance root; a Daemon started from a shell may
// know it through a link. Both spellings are replaced.
func TestSupervisorReportLosesResolvedPaths(t *testing.T) {
	real := filepath.Join(t.TempDir(), "real-someone")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	report := `{"updated": 1765000000, "roles": {"gateway": "left stopped. See ` + real + `/gateway.log, then run scripts/dev start."}}`
	if err := os.WriteFile(filepath.Join(link, "supervisor.json"), []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}
	out := supervisorReport(link)
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "someone") || !strings.Contains(str(out["roles"].(obj)["gateway"]), "<root>/gateway.log") {
		t.Fatalf("%s", raw)
	}
}

// A start the Daemon gave up because it is stopping is not a Provider failure.
func TestStartFailuresAreNotedUnlessTheDaemonStops(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := newState()
	c := &providerControl{config: Config{ID: "p1"}, invalid: "설정을 읽지 못했습니다."}
	s.controls = map[string]*providerControl{"p1": c}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.launch(stopped, c, "", ""); err == nil {
		t.Fatal("an invalid configuration started")
	}
	if events := s.diag.recent(10); len(events) != 0 {
		t.Fatalf("noted while stopping: %+v", events)
	}
	if err := s.launch(context.Background(), c, "", ""); err == nil {
		t.Fatal("an invalid configuration started")
	}
	if events := s.diag.recent(10); len(events) != 1 || events[0].Code != "provider.config" || events[0].Level != "error" {
		t.Fatalf("%+v", events)
	}
}

// The log loop never panics on a root the role will refuse anyway.
func TestRoleLogLoopLeavesAnInvalidRootAlone(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", "relative-root")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	KeepRoleLogSmall(ctx, "gateway")
}
