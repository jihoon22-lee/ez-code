package ade

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Disconnect the HTTP client from the Gateway, publish while it is away,
// replay from its last ID and switch the watched session on the same stream.
// There must be no subscription left on either index after any round.
func TestGatewayResumesAcrossSessionChanges(t *testing.T) {
	s := newState()
	s.providers["p"] = &Provider{Config: Config{ID: "p"}, epoch: "original"}
	s.health["p"] = Health{API: true, Stream: true}
	for _, key := range []string{"p~a", "p~b"} {
		s.sessions[key] = Session{Key: key, Provider: "p"}
	}

	stopped := make(chan struct{}, 1)
	routes := http.NewServeMux()
	routes.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		s.events(w, r)
		stopped <- struct{}{}
	})
	routes.HandleFunc("PUT /api/events/subscription", s.updateEventSubscription)
	daemon := httptest.NewServer(routes)
	defer daemon.Close()
	upstream, err := url.Parse(daemon.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := daemonProxies(daemon.Client().Transport, upstream)
	gateway := httptest.NewServer(gatewayMux(proxy, nil, t.TempDir()))
	defer gateway.Close()
	client := gateway.Client()
	client.Timeout = 10 * time.Second
	client.Transport.(*http.Transport).DisableKeepAlives = true

	publish := func(key string) string {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.emit(key, "detail", obj{"ordinal": s.revision + 1})
		return fmt.Sprintf("%s:%d", s.generation, s.revision)
	}
	var cursor string
	for range maxReplayEvents {
		cursor = publish("p~a")
	}

	run := func() {
		t.Helper()
		publish("p~b")
		replay := publish("p~a")
		r, err := http.NewRequestWithContext(t.Context(), "GET", gateway.URL+"/api/events?multiplex=1&clientId=panel&session=p~a", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Last-Event-ID", cursor)
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET stream: %d", res.StatusCode)
		}
		input := bufio.NewReader(res.Body)
		checkWatchedEvent(t, input, s.generation, replay, "p~a")
		change, err := http.NewRequestWithContext(t.Context(), "PUT", gateway.URL+"/api/events/subscription", strings.NewReader(`{"clientId":"panel","sessions":["p~b"]}`))
		if err != nil {
			t.Fatal(err)
		}
		change.Header.Set("Content-Type", "application/json")
		ack, err := client.Do(change)
		if err != nil {
			t.Fatal(err)
		}
		ack.Body.Close()
		if ack.StatusCode != http.StatusNoContent {
			t.Fatalf("switch: %d", ack.StatusCode)
		}
		publish("p~a")
		cursor = publish("p~b")
		checkWatchedEvent(t, input, s.generation, cursor, "p~b")
		res.Body.Close()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Fatal("stream still open")
		}
		s.broker.mu.Lock()
		clients, ids := len(s.broker.clients), len(s.broker.byID)
		s.broker.mu.Unlock()
		if clients != 0 || ids != 0 {
			t.Fatalf("after close %d clients, %d ids", clients, ids)
		}
	}

	// Compare a full replay buffer to a full one. Record process-wide
	// counters for isolated runs; other tests may also be using the process.
	sample := func(phase string) {
		client.CloseIdleConnections()
		daemon.Client().CloseIdleConnections()
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		files, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s heap=%d goroutines=%d fds=%d", phase, stats.HeapAlloc, runtime.NumGoroutine(), len(files))
	}
	for range 50 {
		run()
	}
	sample("before")
	for range 1000 {
		run()
	}
	sample("after")
	runtime.KeepAlive(s)
}

func checkWatchedEvent(t *testing.T, input *bufio.Reader, generation, id, key string) {
	t.Helper()
	var block strings.Builder
	for {
		line, err := input.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		block.WriteString(line)
		if line == "\n" {
			break
		}
	}
	event := parseEvents(t, block.String())[0]
	var entry struct {
		Key, ProviderEpoch string
		Ordinal            uint64
	}
	if event.id != id || event.name != "detail" || json.Unmarshal(event.data, &entry) != nil ||
		entry.Key != key || entry.ProviderEpoch != "original" || fmt.Sprintf("%s:%d", generation, entry.Ordinal) != id {
		t.Fatalf("expected %s for %s, got %.160q", id, key, block.String())
	}
}
