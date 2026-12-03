package ade

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Requests carry only synthetic credentials in a temporary Gateway root.
func TestBrowserSessionIsolationMigrationAndRevocation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "gateway-cookie")
	const legacy = "synthetic-legacy-browser-cookie"
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	open := func() *browserSessions {
		b, err := openBrowserSessions(root)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := open()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("legacy plaintext still present")
	}
	defer func() { b.db.Close() }()
	g := gate{cfg: Access{Local: 12535, Public: 19443, DNS: "unit.test", Owner: "member"}, browsers: b,
		identify: func(context.Context, string) string { return "member" }}
	started := make(chan struct{})
	ended := make(chan struct{})
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/events" {
			close(started)
			<-r.Context().Done()
			close(ended)
			return
		}
		w.WriteHeader(204)
	})
	call := func(method, path, cookie, body string, tailnet bool) *httptest.ResponseRecorder {
		origin := "http://localhost:12535"
		if tailnet {
			origin = "https://unit.test:19443"
		}
		r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "ez_session", Value: cookie})
		}
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		g.handler(next, tailnet).ServeHTTP(w, r)
		return w
	}
	codeFile := filepath.Join(root, "pair-code")
	writeCode := func() {
		if err := os.WriteFile(codeFile, []byte("fixture-only"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pair := func(label string) string {
		writeCode()
		w := call("POST", "/auth/pair", "", `{"code":"fixture-only","name":"`+label+`"}`, false)
		if w.Code != 204 || len(w.Result().Cookies()) != 1 {
			t.Fatal("pair", w.Code)
		}
		return w.Result().Cookies()[0].Value
	}
	writeCode()
	expired := time.Now().Add(-pairLifetime - time.Second)
	if err := os.Chtimes(codeFile, expired, expired); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/auth/pair", "", `{"code":"fixture-only"}`, false); w.Code != 401 {
		t.Fatal("expired code", w.Code)
	}
	a, c := pair("A"), pair("B")
	if a == c || a == legacy || c == legacy {
		t.Fatal("shared new browser cookie")
	}
	if w := call("GET", "/api/state", legacy, "", false); w.Code != 204 {
		t.Fatal("legacy migration", w.Code)
	}
	if w := call("GET", "/auth/browsers", a, "", false); w.Code != 200 || strings.Contains(w.Body.String(), a) || strings.Contains(w.Body.String(), browserDigest(c)) {
		t.Fatal("unsafe listing")
	}
	items, err := b.list(context.Background())
	if err != nil || len(items) != 3 {
		t.Fatal("expected three browser connections")
	}
	ids := map[string]string{}
	for _, item := range items {
		ids[item.Name] = item.ID
	}
	if ids["A"] == "" || ids["B"] == "" || ids["이전 버전의 공유 연결"] == "" {
		t.Fatal("wrong device names")
	}
	raw, err := os.ReadFile(filepath.Join(root, "gateway-sessions.sqlite"))
	if err != nil || strings.Contains(string(raw), a) || strings.Contains(string(raw), c) || strings.Contains(string(raw), legacy) {
		t.Fatal("plaintext cookie in browser store")
	}
	go call("GET", "/api/events", a, "", false)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not open")
	}
	if w := call("DELETE", "/auth/browsers/"+ids["A"], c, "", false); w.Code != 204 {
		t.Fatal("revoke", w.Code)
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("active stream survived revocation")
	}
	if w := call("GET", "/api/state", a, "", false); w.Code != 401 {
		t.Fatal("revoked browser still active")
	}
	if w := call("GET", "/api/state", c, "", false); w.Code != 204 {
		t.Fatal("other browser lost access")
	}
	b.db.Close()
	b = open()
	g.browsers = b
	if w := call("GET", "/api/state", a, "", false); w.Code != 401 {
		t.Fatal("revoked browser survived restart")
	}
	if w := call("GET", "/api/state", c, "", false); w.Code != 204 {
		t.Fatal("surviving browser lost after restart")
	}
	if w := call("DELETE", "/auth/browsers/"+ids["이전 버전의 공유 연결"], "", "", true); w.Code != 204 {
		t.Fatal("owner revoke legacy", w.Code)
	}
	if w := call("GET", "/api/state", legacy, "", false); w.Code != 401 {
		t.Fatal("legacy group stayed active")
	}
	w := call("POST", "/auth/logout", c, "{}", false)
	if w.Code != 204 || w.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("logout", w.Code)
	}
	if w := call("GET", "/api/state", c, "", false); w.Code != 401 {
		t.Fatal("logged-out browser still active")
	}
	if w := call("GET", "/api/state", "", "", true); w.Code != 204 {
		t.Fatal("local logout affected tailnet")
	}
}

func TestBrowserSessionExpiryClosesLiveRequest(t *testing.T) {
	b, err := openBrowserSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()
	_, err = b.db.Exec("INSERT INTO browser_sessions VALUES(?,?,?,?,?,0)", "exp-test", browserDigest("synthetic"), "Expiring", 0, time.Now().Unix()+2)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	stopped := make(chan struct{})
	server := httptest.NewUnstartedServer(nil)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	g := gate{cfg: Access{Local: port}, browsers: b}
	server.Config.Handler = g.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/events" {
			w.WriteHeader(200)
			http.NewResponseController(w).Flush()
			close(start)
			<-r.Context().Done()
			close(stopped)
		}
	}), false)
	server.Start()
	defer server.Close()
	get := func(path string) *http.Response {
		r, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+path, nil)
		r.AddCookie(&http.Cookie{Name: "ez_session", Value: "synthetic"})
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := get("/api/events")
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	<-start
	select {
	case <-stopped:
	case <-time.After(4 * time.Second):
		t.Fatal("expired stream stayed open")
	}
	post := get("/api/state")
	defer post.Body.Close()
	if post.StatusCode != 401 {
		t.Fatal("expired", post.StatusCode)
	}
}
