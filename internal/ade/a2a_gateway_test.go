package ade

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// seenRequest is what the stand-in Daemon received.
type seenRequest struct {
	method, path string
	header       http.Header
}

type a2aGateway struct {
	t       *testing.T
	handler http.Handler
	mu      sync.Mutex
	seen    []seenRequest
}

func (g *a2aGateway) reached() []seenRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]seenRequest(nil), g.seen...)
}

// newA2AGateway runs the Gateway's real access gate, mux and both reverse
// proxies in front of a stand-in Daemon that records each request.
func newA2AGateway(t *testing.T, tailnet bool, identity string) *a2aGateway {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	browsers, err := openBrowserSessions(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { browsers.db.Close() })
	g := &a2aGateway{t: t}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.seen = append(g.seen, seenRequest{r.Method, r.URL.EscapedPath(), r.Header.Clone()})
		g.mu.Unlock()
		w.WriteHeader(299)
	}))
	t.Cleanup(daemon.Close)
	target, _ := url.Parse(daemon.URL)
	api, agents := daemonProxies(http.DefaultTransport, target)
	guard := gate{
		cfg: Access{Local: 15420, Public: 443, DNS: staticTestHost, Owner: "owner@example.com"}, browsers: browsers,
		identify: func(context.Context, string) string { return identity },
	}
	g.handler = guard.handler(gatewayMux(api, agents, t.TempDir()), tailnet)
	return g
}

func (g *a2aGateway) send(method, target, host string, header map[string]string) int {
	g.t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ListTasks"}`))
	r.Host = host
	for key, value := range header {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	g.handler.ServeHTTP(w, r)
	return w.Code
}

func TestGatewayForwardsA2AWithItsBearerTokenOnly(t *testing.T) {
	g := newA2AGateway(t, false, "")
	const host = "localhost:15420"
	code := g.send("POST", "/a2a/alpha", host, map[string]string{
		"Authorization": "Bearer a2a-test-token", "Cookie": "ez_session=private-cookie", "Tailscale-User-Login": "someone@example.com",
		"X-Forwarded-Host": "evil.example", "X-Forwarded-Proto": "https", "A2A-Version": "1.0",
	})
	seen := g.reached()
	if code != 299 || len(seen) != 1 {
		t.Fatalf("a server-to-server POST without Origin or cookie: %d, %d forwarded", code, len(seen))
	}
	got := seen[0]
	if got.path != "/a2a/alpha" || got.header.Get("Authorization") != "Bearer a2a-test-token" || got.header.Get("A2A-Version") != "1.0" {
		t.Fatalf("forwarded %s %v", got.path, got.header)
	}
	if got.header.Get("Cookie") != "" || got.header.Get("Tailscale-User-Login") != "" {
		t.Fatalf("the cookie or the Tailscale identity reached the Daemon: %v", got.header)
	}
	// The client's own forwarded headers are replaced by what the gate checked.
	if got.header.Get("X-Forwarded-Host") != host || got.header.Get("X-Forwarded-Proto") != "http" {
		t.Fatalf("forwarded host %q proto %q", got.header.Get("X-Forwarded-Host"), got.header.Get("X-Forwarded-Proto"))
	}
	// The card is a GET; the same Origin rule applies.
	if code := g.send("GET", "/a2a/alpha/.well-known/agent-card.json", host, map[string]string{"Authorization": "Bearer t"}); code != 299 {
		t.Fatalf("card GET: %d", code)
	}
	// The Gateway's own origin passes; any other, or two, are a browser page
	// of another site.
	before := len(g.reached())
	if code := g.send("POST", "/a2a/alpha", host, map[string]string{"Origin": "http://localhost:15420"}); code != 299 {
		t.Fatalf("own origin: %d", code)
	}
	for _, origin := range []string{"https://evil.example", "null", "http://127.0.0.1:15420"} {
		for _, method := range []string{"POST", "GET"} {
			path := "/a2a/alpha"
			if method == "GET" {
				path += "/.well-known/agent-card.json"
			}
			if code := g.send(method, path, host, map[string]string{"Origin": origin}); code != 403 {
				t.Errorf("%s with Origin %s: %d", method, origin, code)
			}
		}
	}
	r := httptest.NewRequest("POST", "/a2a/alpha", nil)
	r.Host = host
	r.Header.Add("Origin", "http://localhost:15420")
	r.Header.Add("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	g.handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("two Origin headers: %d", w.Code)
	}
	// A Host the Gateway does not serve is refused before anything else.
	for _, wrong := range []string{"evil.example:15420", "localhost:15421", staticTestHost} {
		if code := g.send("POST", "/a2a/alpha", wrong, nil); code != 403 {
			t.Errorf("Host %s: %d", wrong, code)
		}
	}
	if after := len(g.reached()); after != before+1 {
		t.Fatalf("%d refused requests reached the Daemon", after-before-1)
	}
}

func TestGatewayKeepsTheBrowserAPIAsItWas(t *testing.T) {
	g := newA2AGateway(t, false, "")
	const host, origin = "localhost:15420", "http://localhost:15420"
	// No cookie: the browser API is refused, whatever the path looks like.
	for _, path := range []string{"/api/state", "/a2a/../api/state", "/a2a/x/../../api/state", "/a2a//api/state"} {
		g.send("GET", path, host, map[string]string{"Authorization": "Bearer a2a-test-token"})
		g.send("POST", path, host, map[string]string{"Origin": origin})
	}
	for _, seen := range g.reached() {
		if strings.HasPrefix(seen.path, "/api/") {
			t.Fatalf("an unpaired request reached the browser API: %s %s", seen.method, seen.path)
		}
	}
	// A paired browser reaches it, without the Authorization header.
	code := "private-a2a-gateway-pairing-code"
	if err := os.WriteFile(filepath.Join(os.Getenv("EZ_CODE_INSTANCE_ROOT"), "pair-code"), []byte(code+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pair := httptest.NewRequest("POST", "/auth/pair", strings.NewReader(`{"code":"`+code+`"}`))
	pair.Host = host
	pair.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	g.handler.ServeHTTP(w, pair)
	cookies := w.Result().Cookies()
	if w.Code != 204 || len(cookies) != 1 {
		t.Fatalf("pairing %d", w.Code)
	}
	before := len(g.reached())
	if status := g.send("GET", "/api/state", host, map[string]string{"Cookie": cookies[0].Name + "=" + cookies[0].Value, "Authorization": "Bearer a2a-test-token"}); status != 299 {
		t.Fatalf("paired /api/state: %d", status)
	}
	seen := g.reached()
	if len(seen) != before+1 || seen[before].path != "/api/state" || seen[before].header.Get("Authorization") != "" || seen[before].header.Get("Cookie") != "" {
		t.Fatalf("browser API request %+v", seen[len(seen)-1])
	}
	// A browser API write still needs the Gateway's own Origin.
	if status := g.send("POST", "/api/projects", host, map[string]string{"Cookie": cookies[0].Name + "=" + cookies[0].Value}); status != 403 {
		t.Fatalf("browser API POST without Origin: %d", status)
	}
}

func TestGatewayA2AOnTheTailnetNeedsTheOwner(t *testing.T) {
	owner := newA2AGateway(t, true, "owner@example.com")
	if code := owner.send("POST", "https://"+staticTestHost+"/a2a/alpha", staticTestHost, map[string]string{"Authorization": "Bearer t"}); code != 299 {
		t.Fatalf("owner without Origin: %d", code)
	}
	if got := owner.reached()[0].header.Get("X-Forwarded-Proto"); got != "https" {
		t.Fatalf("tailnet proto %q", got)
	}
	if code := owner.send("POST", "https://"+staticTestHost+"/a2a/alpha", staticTestHost, map[string]string{"Origin": "https://evil.example"}); code != 403 {
		t.Fatalf("owner with a foreign Origin: %d", code)
	}
	stranger := newA2AGateway(t, true, "someone-else@example.com")
	if code := stranger.send("POST", "https://"+staticTestHost+"/a2a/alpha", staticTestHost, map[string]string{"Authorization": "Bearer t"}); code != 403 || len(stranger.reached()) != 0 {
		t.Fatalf("another tailnet identity: %d", code)
	}
}

func TestGatewayA2ADaemonUnreachableIsNamedWithoutTheProject(t *testing.T) {
	var buffer strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	daemonUnreachable.Lock()
	daemonUnreachable.last = time.Time{}
	daemonUnreachable.Unlock()
	closed := httptest.NewServer(http.NotFoundHandler())
	target, _ := url.Parse(closed.URL)
	closed.Close()
	_, agents := daemonProxies(http.DefaultTransport, target)
	r := httptest.NewRequest("POST", "/a2a/project-secret-id", nil)
	r.Header.Set("Authorization", "Bearer a2a-secret-token")
	w := httptest.NewRecorder()
	agents.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Body)
	if w.Code != 502 || w.Header().Get("Content-Type") != "application/json" || strings.Contains(string(body), "secret") {
		t.Fatalf("%d %q %s", w.Code, w.Header().Get("Content-Type"), body)
	}
	out := buffer.String()
	if !strings.Contains(out, "(POST /a2a)") || strings.Contains(out, "secret") {
		t.Fatalf("%s", out)
	}
}
