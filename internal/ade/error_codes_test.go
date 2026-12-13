package ade

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// refusedWith checks a refusal whole: its status, its sentence exactly as
// http.Error writes it, and its code.
func refusedWith(t *testing.T, w *httptest.ResponseRecorder, status int, message, code string) {
	t.Helper()
	if w.Code != status || w.Body.String() != message+"\n" || w.Header().Get(errorCodeHeader) != code {
		t.Fatalf("got %d %q with code %q, want %d %q with code %q", w.Code, w.Body, w.Header().Get(errorCodeHeader), status, message, code)
	}
	if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type %q", got)
	}
}

func TestTheDaemonAnnouncesErrorCodes(t *testing.T) {
	if !slices.Contains(daemonFeatures, "error-codes-v1") {
		t.Fatal("error-codes-v1 is not announced")
	}
	// A new Gateway must keep working with a Daemon that sends no codes.
	if slices.Contains(gatewayFeatures, "error-codes-v1") {
		t.Fatal("the Gateway requires error-codes-v1 of its Daemon")
	}
}

func TestPromptRefusalsCarryTheirCode(t *testing.T) {
	running := func(f *titleFixture) {
		f.s.mu.Lock()
		row := f.s.sessions[f.row.Key]
		row.Status = "running"
		f.s.sessions[row.Key] = row
		f.s.mu.Unlock()
	}
	t.Run("a plain prompt with a request ID during a run", func(t *testing.T) {
		f := newTitleFixture(t)
		running(f)
		refusedWith(t, f.prompt(obj{"text": "두 번째 요청", "requestId": token()[:32]}), http.StatusConflict, errSessionRunning.Error(), codeSessionRunning)
	})
	t.Run("a prompt while another is on its way to the idle session", func(t *testing.T) {
		f := newTitleFixture(t)
		f.s.mu.Lock()
		f.s.markSubmittingLocked(f.row.Key)
		f.s.mu.Unlock()
		refusedWith(t, f.prompt(obj{"text": "두 번째 요청", "requestId": token()[:32]}), http.StatusConflict, errDispatchInFlight.Error(), codePromptInFlight)
	})
	t.Run("other conflicts carry no code", func(t *testing.T) {
		f := newTitleFixture(t)
		w := f.prompt(obj{"text": "지시", "requestId": token()[:32], "project": "project", "workspace": "workspace",
			"epoch": "first", "generation": f.s.generation, "native": obj{"delivery": "steer"}})
		if w.Code != http.StatusConflict || w.Body.String() != errSteerIdle.Error()+"\n" || w.Header().Get(errorCodeHeader) != "" {
			t.Fatalf("a steer for an idle session: %d %q code %q", w.Code, w.Body, w.Header().Get(errorCodeHeader))
		}
	})
}

// A client older than receipts posts a prompt without a request ID. During
// a run that prompt is refused as a plain prompt with an ID is, instead of
// being handed to Native and folded into the running turn.
func TestAPromptWithoutARequestIDIsRefusedWhileTheSessionRuns(t *testing.T) {
	f := newTitleFixture(t)
	f.s.mu.Lock()
	row := f.s.sessions[f.row.Key]
	row.Status = "running"
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	refusedWith(t, f.prompt(obj{"text": "실행 중에 보낸 요청"}), http.StatusConflict, errSessionRunning.Error(), codeSessionRunning)
	f.native.mu.Lock()
	sent := len(f.native.messages)
	f.native.mu.Unlock()
	f.s.mu.Lock()
	submitting := f.s.submitting[row.Key]
	f.s.mu.Unlock()
	if sent != 0 || submitting {
		t.Fatalf("Native received %d prompts, submitting %t", sent, submitting)
	}
	row.Status = "succeeded"
	f.s.mu.Lock()
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()
	if w := f.prompt(obj{"text": "실행이 끝난 뒤의 요청"}); w.Code != http.StatusAccepted || w.Header().Get(errorCodeHeader) != "" {
		t.Fatalf("the same client once the run ended: %d %s", w.Code, w.Body)
	}
	f.native.mu.Lock()
	sent = len(f.native.messages)
	f.native.mu.Unlock()
	if sent != 1 {
		t.Fatalf("Native received %d prompts", sent)
	}
}

func openTestAdmission(t *testing.T) (*releaseAdmission, *sql.DB) {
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
	return admission, db
}

func TestAdmissionRefusalsCarryTheirCode(t *testing.T) {
	handler := func(a *releaseAdmission) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
		return a.wrap(mux)
	}
	send := func(h http.Handler) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/projects", strings.NewReader("{}")))
		return w
	}
	t.Run("an update holds the gate", func(t *testing.T) {
		a, _ := openTestAdmission(t)
		a.gate.Lock()
		defer a.gate.Unlock()
		refusedWith(t, send(handler(a)), http.StatusServiceUnavailable, "Daemon 업데이트 중입니다.", codeUpdateHeld)
	})
	t.Run("a release holds this Daemon", func(t *testing.T) {
		a, _ := openTestAdmission(t)
		a.holder = strings.Repeat("a", 64)
		refusedWith(t, send(handler(a)), http.StatusServiceUnavailable, "Daemon 업데이트 중입니다.", codeUpdateHeld)
	})
	t.Run("the watermark cannot be written", func(t *testing.T) {
		a, db := openTestAdmission(t)
		refuseWrites(t, db)
		refusedWith(t, send(handler(a)), http.StatusServiceUnavailable, "Daemon 작업 요청을 저장하지 못했습니다.", codeStoreUnavailable)
	})
	t.Run("an admitted request carries no code", func(t *testing.T) {
		a, _ := openTestAdmission(t)
		if w := send(handler(a)); w.Code != http.StatusNoContent || w.Header().Get(errorCodeHeader) != "" {
			t.Fatalf("admitted: %d code %q", w.Code, w.Header().Get(errorCodeHeader))
		}
	})
}

// The browser reaches the Daemon through the Gateway's access gate and
// reverse proxy; the code must come out on the other side with the status
// and the sentence.
func TestTheGatewayPassesTheErrorCodeToTheBrowser(t *testing.T) {
	admission, _ := openTestAdmission(t)
	admission.holder = strings.Repeat("a", 64)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	daemon := httptest.NewServer(admission.wrap(mux))
	t.Cleanup(daemon.Close)
	target, _ := url.Parse(daemon.URL)
	api, agents := daemonProxies(http.DefaultTransport, target)

	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { browsers.db.Close() })
	guard := gate{
		cfg: Access{Local: 15420, Public: 443, DNS: staticTestHost, Owner: "owner@example.com"}, browsers: browsers,
		identify: func(context.Context, string) string { return "owner@example.com" },
	}
	gateway := httptest.NewServer(guard.handler(gatewayMux(api, agents, t.TempDir()), true))
	t.Cleanup(gateway.Close)

	request, err := http.NewRequest("POST", gateway.URL+"/api/projects", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = staticTestHost
	request.Header.Set("Origin", "https://"+staticTestHost)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusServiceUnavailable || string(body) != "Daemon 업데이트 중입니다.\n" || response.Header.Get(errorCodeHeader) != codeUpdateHeld {
		t.Fatalf("through the Gateway: %d %q code %q", response.StatusCode, body, response.Header.Get(errorCodeHeader))
	}
}
