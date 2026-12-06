package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestNativeEventReplay(t *testing.T) {
	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			p := &Provider{Config: Config{ID: "demo", Protocol: version}}
			b, err := os.ReadFile("testdata/events-" + version + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var events []obj
			if err = json.Unmarshal(b, &events); err != nil {
				t.Fatal(err)
			}
			s := newState()
			s.save(p, obj{"id": "sessionID", "title": "demo"}, "busy", nil)
			for _, e := range events {
				s.nativeEvent(context.Background(), p, e)
			}
			found := false
			for _, e := range s.history {
				if e.Key == "demo~sessionID" && e.Kind == "text-delta" && strings.Contains(string(e.Data), "테스트") {
					found = true
				}
			}
			if !found {
				t.Fatal("native stream lost text")
			}
		})
	}
}
func TestStaleCursorGetsSnapshot(t *testing.T) {
	s := newState()
	for i := 0; i < maxReplayEvents+20; i++ {
		s.emit("", "resync", nil)
	}
	r := httptest.NewRequest("GET", "/api/events", nil)
	r.Header.Set("Last-Event-ID", s.generation+":1")
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	w := httptest.NewRecorder()
	s.events(w, r.WithContext(ctx))
	if !strings.Contains(w.Body.String(), "event: snapshot") {
		t.Fatal("missing snapshot")
	}
}
func TestScopedReplay(t *testing.T) {
	s := newState()
	s.emit("a", "detail", "active")
	s.emit("b", "detail", "inactive")
	r := httptest.NewRequest("GET", "/api/events?session=a", nil)
	r.Header.Set("Last-Event-ID", s.generation+":0")
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	w := httptest.NewRecorder()
	s.events(w, r.WithContext(ctx))
	if strings.Contains(w.Body.String(), "inactive") || !strings.Contains(w.Body.String(), "active") {
		t.Fatal("scope mismatch")
	}
}
func TestGatewayAccess(t *testing.T) {
	browsers, err := openBrowserSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer browsers.db.Close()
	g := gate{cfg: Access{Local: 14520, Public: 19443, DNS: "demo.example", Owner: "owner@example"}, browsers: browsers}
	for _, tc := range []struct {
		relay                 bool
		method, login, origin string
		want                  int
	}{
		{true, "GET", "someone", "", 403}, {true, "GET", "", "", 403}, {true, "GET", "owner@example", "", 200},
		{true, "POST", "owner@example", "https://other.example", 403}, {true, "POST", "owner@example", "https://demo.example:19443", 200},
		{false, "GET", "owner@example", "", 401}, {false, "POST", "owner@example", "https://other.example", 403},
	} {
		t.Run(fmt.Sprintf("%v-%s-%d", tc.relay, tc.method, tc.want), func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "http://localhost:14520/api/state", nil)
			if tc.relay {
				r.Host = "demo.example:19443"
			}
			g.identify = func(context.Context, string) string { return tc.login }
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Tailscale-User-Login", "owner@example")
			w := httptest.NewRecorder()
			g.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }), tc.relay).ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}
