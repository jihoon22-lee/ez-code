package ade

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The diagnostics and telemetry routes pass the same Gateway checks as every
// other API: an unpaired browser reads nothing, and a settings change needs
// the configured origin as well as a paired browser.
func TestGatewayGuardsDiagnosticsAndTelemetry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	const code = "private-test-pairing-code"
	const origin = "http://localhost:15420"
	if err := os.WriteFile(filepath.Join(root, "pair-code"), []byte(code+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	defer browsers.db.Close()
	var passed atomic.Int32
	handler := (&gate{cfg: Access{Local: 15420}, browsers: browsers}).handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		passed.Add(1)
		w.WriteHeader(204)
	}), false)
	send := func(method, path, source string, cookie *http.Cookie) int {
		request := httptest.NewRequest(method, origin+path, strings.NewReader(`{"enabled":true,"endpoint":"http://collector.invalid"}`))
		request.Host = "localhost:15420"
		if source != "" {
			request.Header.Set("Origin", source)
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code
	}
	for _, c := range []struct{ method, path, source string }{
		{"GET", "/api/diagnostics", ""},
		{"GET", "/api/telemetry", ""},
		{"PUT", "/api/telemetry", origin},
	} {
		if status := send(c.method, c.path, c.source, nil); status < 400 {
			t.Fatalf("unpaired %s %s answered %d", c.method, c.path, status)
		}
	}
	if passed.Load() != 0 {
		t.Fatal("an unpaired request reached the Daemon")
	}
	request := httptest.NewRequest("POST", origin+"/auth/pair", strings.NewReader(`{"code":"`+code+`"}`))
	request.Host = "localhost:15420"
	request.Header.Set("Origin", origin)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	cookies := recorder.Result().Cookies()
	if recorder.Code != 204 || len(cookies) != 1 {
		t.Fatalf("pairing failed: %d", recorder.Code)
	}
	for _, source := range []string{"", "http://localhost:15421", "http://evil.invalid"} {
		if status := send("PUT", "/api/telemetry", source, cookies[0]); status != 403 {
			t.Fatalf("a settings change from origin %q answered %d", source, status)
		}
	}
	if passed.Load() != 0 {
		t.Fatal("a cross-origin settings change reached the Daemon")
	}
	if send("GET", "/api/diagnostics", "", cookies[0]) != 204 || send("PUT", "/api/telemetry", origin, cookies[0]) != 204 || passed.Load() != 2 {
		t.Fatal("a paired browser on the configured origin was refused")
	}
}

// The method a page sent is its own text: only known methods are named.
// One event per 10 s, on the monotonic clock.
func TestGatewayUnreachableEventNamesKnownMethodsOnly(t *testing.T) {
	var buffer strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	daemonUnreachable.Lock()
	daemonUnreachable.last = time.Time{}
	daemonUnreachable.Unlock()

	noteDaemonUnreachable(httptest.NewRequest("acme-internal-token-0123", "/api/sessions/p1~ses_secret/messages?x=y", nil))
	noteDaemonUnreachable(httptest.NewRequest("GET", "/api/state", nil))
	out := buffer.String()
	if strings.Contains(out, "acme") || strings.Contains(out, "ses_secret") || !strings.Contains(out, "(OTHER /api/sessions)") {
		t.Fatalf("%s", out)
	}
	if strings.Count(out, `"event":"gateway.daemon"`) != 1 {
		t.Fatalf("not limited: %s", out)
	}
	// A clock set back does not silence the next event once 10 s passed on
	// the monotonic clock; a time read before the step stands in for that.
	daemonUnreachable.Lock()
	daemonUnreachable.last = time.Now().Add(-11 * time.Second)
	daemonUnreachable.Unlock()
	noteDaemonUnreachable(httptest.NewRequest("POST", "/api/projects", nil))
	if !strings.Contains(buffer.String(), "(POST /api/projects)") {
		t.Fatalf("%s", buffer.String())
	}
}
