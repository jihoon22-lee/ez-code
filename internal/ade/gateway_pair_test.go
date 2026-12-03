package ade

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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
