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
