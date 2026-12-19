package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestM1SSEBrokerScopedFanoutAndDynamicSubscription(t *testing.T) {
	s := newState()
	p := &Provider{Config: Config{ID: "p", Protocol: "v2"}, epoch: "ep1"}
	s.providers["p"] = p
	s.health["p"] = Health{Process: true, API: true, Stream: true}
	s.sessions["p~a"] = Session{Key: "p~a", Provider: "p", Native: "a"}
	s.sessions["p~b"] = Session{Key: "p~b", Provider: "p", Native: "b"}

	cA := newSSEClient("client-a", false, "", "", true, true, map[string]bool{"p~a": true})
	cB := newSSEClient("client-b", false, "", "", true, true, map[string]bool{"p~b": true})
	s.broker.subscribe(cA)
	s.broker.subscribe(cB)
	defer s.broker.unsubscribe(cA)
	defer s.broker.unsubscribe(cB)

	s.mu.Lock()
	s.appendLiveText("p~a", "msg_a", "hello-a")
	s.mu.Unlock()

	select {
	case ev := <-cA.ch:
		if ev.kind != "text-delta" || !strings.Contains(string(ev.payload()), "hello-a") {
			t.Fatalf("unexpected cA event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("cA did not receive p~a delta")
	}
	select {
	case ev := <-cB.ch:
		t.Fatalf("cB should not receive p~a event, got %+v", ev)
	default:
	}

	// Switch cB dynamically to watch p~a without reconnecting SSE.
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/events/subscription", s.updateEventSubscription)
	body, _ := json.Marshal(obj{"clientId": "client-b", "sessions": []string{"p~a"}})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/events/subscription", bytes.NewReader(body)))
	if w.Code != http.StatusNoContent {
		t.Fatalf("subscription update failed: %d %s", w.Code, w.Body.String())
	}
	select {
	case ev := <-cB.ch:
		if ev.kind != "text" || !strings.Contains(string(ev.payload()), "hello-a") {
			t.Fatalf("cB did not receive live snapshot for switched session: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("cB did not receive live snapshot after dynamic switch")
	}
}

func TestM1PairRateLimitBlocksExcessiveAttempts(t *testing.T) {
	b := &browserSessions{root: t.TempDir()}
	now := time.Now()
	for i := range 10 {
		if b.pairLimited("127.0.0.1:43210", now.Add(time.Duration(i)*time.Millisecond)) {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
		b.recordPairFailure("127.0.0.1:43210", now.Add(time.Duration(i)*time.Millisecond))
	}
	if !b.pairLimited("127.0.0.1:43210", now.Add(time.Second)) {
		t.Fatal("11th attempt within 1 minute should be rate-limited")
	}
	if b.pairLimited("127.0.0.1:43210", now.Add(61*time.Second)) {
		t.Fatal("attempt after 1 minute window should succeed")
	}
}

func TestM1RemoveSessionClearsLiveReasoning(t *testing.T) {
	s := newState()
	s.sessions["p~s"] = Session{Key: "p~s", Provider: "p"}
	s.appendLiveReasoning("p~s", "m1", "thinking...")
	if s.liveReasoning["p~s"] == nil {
		t.Fatal("expected liveReasoning entry")
	}
	s.removeSession("p~s")
	if _, exists := s.liveReasoning["p~s"]; exists {
		t.Fatal("removeSession leaked s.liveReasoning")
	}
}

func TestM1TerminalRegistrySpawnDoesNotBlockList(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	reg := newTerminalRegistry("ep", func(ws Workspace, _ string, cols, rows uint16) (terminalProcess, error) {
		close(entered)
		<-release
		return nil, errTerminalClosed
	})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = reg.start("prj", Workspace{ID: "ws1", Directory: t.TempDir()}, "", "", 80, 24)
	}()
	<-entered
	// List must return immediately even while spawn is blocked.
	done := make(chan struct{})
	go func() {
		_ = reg.list("ws1")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("terminalRegistry.list blocked on concurrent spawn")
	}
	close(release)
	wg.Wait()
}

func TestM1WorkspaceSearchBoundedAndCleanEnv(t *testing.T) {
	dir := t.TempDir()
	// Create a file with a clear match; verify search succeeds cleanly with isolated env.
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("hello v060 search marker\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	matches, _, err := workspaceTextSearch(context.Background(), dir, root, "v060 search marker", workspaceSearchMaxMatches)
	if err != nil || len(matches) != 1 || matches[0].Path != "sample.txt" {
		t.Fatalf("unexpected search result: %+v err=%v", matches, err)
	}
}
