package ade

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGatewayPairIsSingleUseAndOnlyForConfiguredOrigin(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	const code = "private-test-pairing-code"
	const cookie = "private-test-session-cookie"
	const origin = "http://localhost:15420"
	path := filepath.Join(root, "pair-code")
	if err := os.WriteFile(path, []byte(code+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var passed atomic.Int32
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	defer browsers.db.Close()
	guard := gate{cfg: Access{Local: 15420}, browsers: browsers}
	handler := guard.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		passed.Add(1)
		w.WriteHeader(204)
	}), false)
	pair := func(host, source string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", origin+"/auth/pair", strings.NewReader(`{"code":"`+code+`"}`))
		request.Host = host
		request.Header.Set("Origin", source)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if strings.Contains(recorder.Body.String(), code) || strings.Contains(recorder.Body.String(), cookie) {
			t.Error("pairing response body disclosed a private sentinel")
		}
		return recorder
	}
	if rejected := pair("local.invalid:15420", "http://local.invalid:15420"); rejected.Code != 403 || len(rejected.Result().Cookies()) != 0 {
		t.Fatal("unconfigured Host accepted")
	}
	if rejected := pair("localhost:15420", "http://localhost:15421"); rejected.Code != 403 || len(rejected.Result().Cookies()) != 0 {
		t.Fatal("unconfigured write Origin accepted")
	}
	if raw, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(raw)) != code {
		t.Fatal("an origin rejection consumed the valid test code")
	}
	var group sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		group.Go(func() { responses <- pair("localhost:15420", origin) })
	}
	group.Wait()
	close(responses)
	codes := map[int]int{}
	var accepted *http.Cookie
	for response := range responses {
		codes[response.Code]++
		if response.Code == 204 {
			issued := response.Result().Cookies()
			if len(issued) != 1 {
				t.Fatal("one successful pairing must issue one cookie")
			}
			accepted = issued[0]
		}
	}
	if codes[204] != 1 || codes[401] != 1 || accepted == nil ||
		accepted.Name != "ez_session" || !accepted.HttpOnly || accepted.Path != "/" ||
		accepted.SameSite != http.SameSiteStrictMode {
		t.Fatal("pairing did not issue exactly one scoped cookie")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("successful pairing retained a reusable code")
	}
	request := httptest.NewRequest("GET", origin+"/api/state", nil)
	request.AddCookie(accepted)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 204 || passed.Load() != 1 {
		t.Fatal("the scoped cookie did not authorize the original local API")
	}
}

// Every local client reaches the Gateway as 127.0.0.1, so wrong codes from
// another local user must not keep the holder of the right code out, while
// repeated wrong codes still burn the issued code.
func TestGatewayPairIsNotLockedOutByAnotherLocalClient(t *testing.T) {
	const origin = "http://localhost:15420"
	setup := func(t *testing.T, code string) (http.Handler, string) {
		root := t.TempDir()
		t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
		path := filepath.Join(root, "pair-code")
		if err := os.WriteFile(path, []byte(code+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		browsers, err := openBrowserSessions(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { browsers.db.Close() })
		guard := gate{cfg: Access{Local: 15420}, browsers: browsers}
		return guard.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false), path
	}
	pair := func(handler http.Handler, code string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", origin+"/auth/pair", strings.NewReader(`{"code":"`+code+`"}`))
		request.Host = "localhost:15420"
		request.Header.Set("Origin", origin)
		request.RemoteAddr = "127.0.0.1:40000"
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	t.Run("right code pairs after many wrong attempts", func(t *testing.T) {
		const code = "private-test-pairing-code-a"
		handler, _ := setup(t, code)
		limited := false
		for range 12 {
			response := pair(handler, "wrong-code")
			if response.Code == 204 {
				t.Fatal("a wrong code paired")
			}
			limited = limited || response.Code == http.StatusTooManyRequests
		}
		if !limited {
			t.Fatal("wrong attempts from one source were not limited")
		}
		if response := pair(handler, code); response.Code != 204 || len(response.Result().Cookies()) != 1 {
			t.Fatalf("the right code was refused after another client's failures: %d %q", response.Code, response.Body.String())
		}
	})
	t.Run("failure cap burns the code", func(t *testing.T) {
		const code = "private-test-pairing-code-b"
		handler, path := setup(t, code)
		for range pairFailureCap {
			if response := pair(handler, "wrong-code"); response.Code == 204 {
				t.Fatal("a wrong code paired")
			}
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("the code survived the failure cap")
		}
		response := pair(handler, code)
		if response.Code == 204 || !strings.Contains(response.Body.String(), "새 코드를 발급") {
			t.Fatalf("a burned code paired or did not ask for a new code: %d %q", response.Code, response.Body.String())
		}
	})
}

// A client that never finishes its body must not hold the pairing handler.
func TestGatewayPairBoundsASlowBody(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	defer browsers.db.Close()
	previous := pairReadTimeout
	pairReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { pairReadTimeout = previous })
	guard := gate{cfg: Access{Local: 15420}, browsers: browsers}
	server := httptest.NewServer(guard.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), false))
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = io.WriteString(conn, "POST /auth/pair HTTP/1.1\r\nHost: localhost:15420\r\nOrigin: http://localhost:15420\r\n"+
		"Content-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"code\":")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(pairReadTimeout + 2*time.Second))
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer to a slow pairing body: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatalf("slow pairing body answered %d", response.StatusCode)
	}
}
