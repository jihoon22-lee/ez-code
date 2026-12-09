package ade

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Browsers never surface SSE comments, so the stream heartbeat is a named
// event the client can use to tell a live stream from a silently dead one.
// It carries no id, so a reconnect's Last-Event-ID still names the last real
// event.
func TestEventStreamSendsObservableHeartbeat(t *testing.T) {
	previous := sseHeartbeat
	sseHeartbeat = 20 * time.Millisecond
	t.Cleanup(func() { sseHeartbeat = previous })

	s := newState()
	server := httptest.NewServer(http.HandlerFunc(s.events))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/events?multiplex=1", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	lines := bufio.NewScanner(res.Body)
	var frame []string
	heartbeats := 0
	for heartbeats < 2 && lines.Scan() {
		line := lines.Text()
		if line != "" {
			frame = append(frame, line)
			continue
		}
		if len(frame) > 0 && frame[0] == "event: heartbeat" {
			for _, field := range frame {
				if strings.HasPrefix(field, "id:") {
					t.Fatalf("heartbeat must not move the event cursor: %q", frame)
				}
			}
			heartbeats++
		}
		frame = nil
	}
	if heartbeats < 2 {
		t.Fatalf("saw %d heartbeat events (scan error %v)", heartbeats, lines.Err())
	}
}
