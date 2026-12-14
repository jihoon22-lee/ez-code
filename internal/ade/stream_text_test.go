package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func streamFixture() (*State, string) {
	s := newState()
	p := &Provider{Config: Config{ID: "p"}, epoch: "native-1"}
	s.providers[p.ID] = p
	key := "p~session"
	s.sessions[key] = Session{Key: key, Provider: p.ID, Status: "running"}
	s.health[p.ID] = Health{API: true, Stream: true}
	return s, key
}

func streamRead(s *State, query, after string) string {
	r := httptest.NewRequest("GET", "/api/events?multiplex=1&session=p~session"+query, nil)
	r.Header.Set("Last-Event-ID", after)
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	w := httptest.NewRecorder()
	s.events(w, r.WithContext(ctx))
	return w.Body.String()
}

func TestTextReplayByteBudgetAndLegacyWire(t *testing.T) {
	s, key := streamFixture()
	s.appendLiveText(key, "m", "안녕")
	s.appendLiveText(key, "m", " 🙂")
	// Completion drops the active pointer, while a bounded replay still
	// supports the older browser's absolute text contract.
	delete(s.live, key)
	cursor := s.generation + ":0"
	legacy := streamRead(s, "", cursor)
	if !strings.Contains(legacy, `"text":"안녕 🙂"`) || strings.Contains(legacy, "event: text-delta") {
		t.Fatal(legacy)
	}
	delta := streamRead(s, "&textDelta=1", cursor)
	if !strings.Contains(delta, `"offset":6,"delta":" 🙂"`) || strings.Contains(delta, `"text":"안녕 🙂"`) {
		t.Fatal(delta)
	}
	chunk := strings.Repeat("x", 4096)
	for i := 0; i < 36; i++ {
		// Separate messages force independent compatibility backing buffers.
		for j := 0; j < 50; j++ {
			s.appendLiveText(key, fmt.Sprint(i), chunk)
		}
		if s.replayBytes > maxReplayBytes || len(s.history) > maxReplayEvents {
			t.Fatalf("unbounded replay: %d bytes / %d entries", s.replayBytes, len(s.history))
		}
	}
	s.emit("", "projects", strings.Repeat("a", maxReplayBytes+1))
	if len(s.history) != 0 || s.replayBytes != 0 || s.replayFloor != s.revision {
		t.Fatalf("oversize event left replay bytes: %d", s.replayBytes)
	}
	if !strings.Contains(streamRead(s, "&textDelta=1", cursor), "event: snapshot") {
		t.Fatal("lost history must force a new snapshot even when the ring is empty")
	}
	s.emit("", "resync", nil)
	if s.replayBytes != len("null") {
		t.Fatal("replay retained evicted message backings")
	}
}

func TestUTF8PreviewTruncationIsSticky(t *testing.T) {
	s, key := streamFixture()
	prefix := strings.Repeat("x", maxPreviewBytes-2)
	s.appendLiveText(key, "m", prefix)
	s.appendLiveText(key, "m", "한")
	last := s.revision
	s.appendLiveText(key, "m", "!")
	message := s.live[key].message()
	if message.Text != prefix || !message.Truncated || last != s.revision || !utf8.ValidString(message.Text) {
		t.Fatal("truncated preview must retain the last complete UTF-8 prefix")
	}
	anchor := streamRead(s, "&textDelta=1", "")
	if !strings.Contains(anchor, `"truncated":true`) || !strings.Contains(anchor, "event: text\n") {
		t.Fatal("a joining browser did not receive the truncation marker")
	}
	s.appendLiveText(key, "next", "새")
	if msg := s.live[key].message(); msg.Text != "새" || msg.Truncated {
		t.Fatal("a new message inherited old truncation state")
	}
}

func TestDeltaPayloadGrowsWithInput(t *testing.T) {
	run := func(n int) int {
		// Same Native packet, scope, ID lengths and chunk size as the RC1 baseline.
		s := newState()
		p := &Provider{Config: Config{ID: "v2", Protocol: "v2"}, epoch: "epoch"}
		s.providers[p.ID] = p
		s.sessions["v2~s"] = Session{Key: "v2~s", Native: "s", Provider: p.ID}
		chunk := strings.Repeat("a", 16)
		packet := obj{"type": "session.text.delta", "data": obj{"sessionID": "s", "assistantMessageID": "m", "delta": chunk}}
		payload := 0
		for i := 0; i < n; i++ {
			s.nativeEvent(context.Background(), p, packet)
			event := s.history[len(s.history)-1]
			var delta textDelta
			if json.Unmarshal(event.Data, &delta) != nil || delta.Offset != i*16 || delta.Delta != chunk {
				t.Fatalf("invalid offset or delta at %d", i)
			}
			payload += len(event.Data)
		}
		t.Logf("input %d B; generated event JSON %d B; retained payload and backing %d B", n*16, payload, s.replayBytes)
		return payload
	}
	short, long := run(2048), run(4096)
	if long > short*21/10 {
		t.Fatalf("doubling content produced %d -> %d serialized bytes", short, long)
	}
}

// Deltas that arrive while the Native event stream is down are lost. A
// preview that began before the drop is marked on the drop; a preview that
// begins after it (the session had no text yet, or a new assistant message
// started during the gap) has lost its beginning and must be marked too.
// A run whose start the reconnected stream reports is complete again.
func TestPreviewStartedAfterAStreamGapIsUnverified(t *testing.T) {
	s, key := streamFixture()
	p := s.providers["p"]
	s.appendLiveText(key, "before", "앞부분")
	other := "p~other"
	s.sessions[other] = Session{Key: other, Provider: p.ID, Status: "running"}
	idle := "p~idle"
	s.sessions[idle] = Session{Key: idle, Provider: p.ID, Status: "idle"}

	s.setHealth(p, func(h *Health) { h.Stream = false })
	s.setHealth(p, func(h *Health) { h.Stream = true })
	if !s.live[key].unverified {
		t.Fatal("the preview in flight at the drop was not marked")
	}
	s.appendLiveText(key, "after", "중간부터")
	s.appendLiveText(other, "first", "중간부터")
	for _, k := range []string{key, other} {
		if preview := s.live[k]; !preview.unverified || !preview.message().Unverified {
			t.Fatalf("%s: a preview begun after the gap is shown as complete", k)
		}
	}
	var last textDelta
	_ = json.Unmarshal(s.history[len(s.history)-1].Data, &last)
	if !last.Unverified {
		t.Fatalf("the delta does not carry the mark: %+v", last)
	}

	// A session idle at the drop whose run starts on the connected stream:
	// its text is whole.
	s.nativeEvent(context.Background(), p, obj{"type": "session.execution.started", "data": obj{"sessionID": "idle"}})
	s.appendLiveText(idle, "next", "처음부터")
	if s.live[idle].unverified {
		t.Fatal("a run seen from its start was marked unverified")
	}
}

// The live text pushed when a session is selected carries the revision it
// was read at as its event id. It must reach the client in revision order:
// a delta emitted just after the read and queued ahead of it would be
// overwritten by the older text, and the id going back makes a reconnect
// replay events the browser already applied.
//
// The delta is placed at the one moment it could do harm, every time: when
// the pushed text is about to be queued, another goroutine's delta can come
// first only if the state lock is free then. The test emits one at that
// moment whenever the lock is free, so a push read under the lock and queued
// after it is caught on each run, not when the scheduler happens to switch
// goroutines there.
func TestSubscriptionTextPushKeepsRevisionOrder(t *testing.T) {
	s, key := streamFixture()
	s.mu.Lock()
	s.appendLiveText(key, "m", "시작")
	s.mu.Unlock()
	client := newSSEClient("tab", false, "", "", true, true, map[string]bool{key: true})
	var pushes, between int
	client.queued = func(we wireEvent) {
		if we.kind != "text" {
			return
		}
		pushes++
		if s.mu.TryLock() {
			between++
			s.appendLiveText(key, "m", "x")
			s.mu.Unlock()
		}
	}
	s.broker.subscribe(client)
	var last uint64
	var events []string
	var regressed string
	check := func() {
		for {
			select {
			case ev := <-client.ch:
				events = append(events, fmt.Sprintf("%s@%d", ev.kind, ev.seq))
				if ev.seq < last && regressed == "" {
					regressed = fmt.Sprintf("%s id %d after %d", ev.kind, ev.seq, last)
				}
				last = max(last, ev.seq)
			default:
				return
			}
		}
	}
	for range 3 {
		w := httptest.NewRecorder()
		s.updateEventSubscription(w, httptest.NewRequest("PUT", "/api/events/subscription", strings.NewReader(`{"clientId":"tab","sessions":["`+key+`"]}`)))
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body)
		}
		// A delta after the push, from the next holder of the lock.
		s.mu.Lock()
		s.appendLiveText(key, "m", "y")
		s.mu.Unlock()
		check()
	}
	if pushes != 3 {
		t.Fatalf("%d texts pushed for 3 subscriptions: %v", pushes, events)
	}
	if regressed != "" {
		t.Fatalf("pushed text went back in revision order: %s (%d deltas came between a read and its push): %v", regressed, between, events)
	}
	if between != 0 {
		t.Fatalf("the state lock was free while a pushed text was queued (%d times): %v", between, events)
	}
}
