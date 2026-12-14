package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testdata/events-v2.json is a run of OpenCode V2 events: the text deltas in
// it reach the session's history.
func TestNativeEventReplay(t *testing.T) {
	p := &Provider{Config: Config{ID: "demo", Protocol: "v2"}}
	b, err := os.ReadFile(filepath.Join("testdata", "events-v2.json"))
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
}

// A question the agent asks reaches ez-code as a form: the pinned binaries
// declare form.* and permission.* events and no question.* event (OpenCode
// 1.x announced questions that way). The attention events of the contract
// mark what the session waits for as unknown and have its workspace read
// again; an undeclared question.* event changes nothing.
func TestAttentionEventsAreTheContractedOnes(t *testing.T) {
	var contracted []string
	for _, e := range nativeContract.Events {
		if strings.HasPrefix(e.Type, "permission.") || strings.HasPrefix(e.Type, "form.") || strings.HasPrefix(e.Type, "question.") {
			contracted = append(contracted, e.Type)
		}
	}
	if !slices.Equal(contracted, []string{"permission.asked", "permission.replied", "form.created", "form.replied", "form.cancelled"}) {
		t.Fatalf("the contract's attention events are %v", contracted)
	}
	retired := []string{"question.asked", "question.replied", "question.rejected"}
	for _, version := range pinnedVersions() {
		for _, typ := range loadSchemaSummary(t, version).Events {
			if strings.HasPrefix(typ, "question.") {
				t.Fatalf("%s declares %s", version, typ)
			}
		}
	}
	for _, typ := range append(contracted, retired...) {
		h := newFeatureHarness(t, "2.4.3", "ses_1", "", nil)
		h.s.mu.Lock()
		row := h.s.sessions[h.key]
		row.Attention = Attention{Questions: 1, Known: true}
		h.s.sessions[h.key] = row
		h.s.mu.Unlock()
		scope := h.s.nativeEvent(t.Context(), h.p, obj{"type": typ, "data": obj{"sessionID": "ses_1"}})
		acted := scope != nil || !h.row().Attention.Known
		if want := slices.Contains(contracted, typ); acted != want {
			t.Errorf("%s: acted on %v, want %v", typ, acted, want)
		}
		if acted && (scope == nil || scope.workspaceID != "workspace" || h.row().Attention.Known) {
			t.Errorf("%s: scope %v, attention %+v", typ, scope, h.row().Attention)
		}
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
