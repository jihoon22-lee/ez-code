package ade

import (
	"encoding/json"
	"testing"
)

func TestSSEBrokerSignalsOnlyRegisteredWaiters(t *testing.T) {
	b := newSSEBroker()
	b.publish(Event{Kind: "heartbeat"}, "")
	if b.signal != nil {
		t.Fatal("created a channel for an event nobody waits for")
	}
	first, other := b.nextSignal(), b.nextSignal()
	b.publish(Event{Kind: "resync"}, "")
	for _, wait := range []<-chan struct{}{first, other} {
		select {
		case <-wait:
		default:
			t.Fatal("lost wake-up")
		}
	}
	select {
	case <-b.nextSignal():
		t.Fatal("new waiter observed an earlier event")
	default:
	}
}

func TestSSEBrokerMixedClientsRetainEachTextPrefix(t *testing.T) {
	s, key := streamFixture()
	join := func(delta bool, session string) *sseClient {
		c := newSSEClient("", false, "", "", true, delta, map[string]bool{session: true})
		s.broker.subscribe(c)
		t.Cleanup(func() { s.broker.unsubscribe(c) })
		return c
	}
	deltas, first, second, other := join(true, key), join(false, key), join(false, key), join(true, "p~other")
	chunks := []string{"응답", " 한 줄", " 🙂"}
	for _, chunk := range chunks {
		s.appendLiveText(key, "m", chunk)
	}
	if len(other.ch) != 0 || len(deltas.ch) != len(chunks) || len(first.ch) != len(chunks) || len(second.ch) != len(chunks) {
		t.Fatal("wrong recipients")
	}
	// Serialize the full views only after every later delta has arrived.
	var prefix string
	for _, chunk := range chunks {
		wire := <-deltas.ch
		var change textDelta
		if wire.kind != "text-delta" || json.Unmarshal(wire.payload(), &change) != nil || change.Delta != chunk || change.Offset != len(prefix) {
			t.Fatalf("delta %s", wire.payload())
		}
		prefix += chunk
		for _, c := range []*sseClient{first, second} {
			whole := <-c.ch
			var text scopedText
			if whole.seq != wire.seq || whole.kind != "text" || json.Unmarshal(whole.payload(), &text) != nil || text.Text != prefix || text.Key != key {
				t.Fatalf("prefix %s", whole.payload())
			}
		}
	}
}

func TestSSEBrokerFanoutReusesEncodedData(t *testing.T) {
	b := newSSEBroker()
	var clients []*sseClient
	for i := range 10 {
		c := newSSEClient("", false, "", "", true, i%2 == 0, map[string]bool{"p~s": true})
		b.subscribe(c)
		clients = append(clients, c)
	}
	ev := Event{Seq: 10, Key: "p~s", ProviderEpoch: "ep", Kind: "detail", Data: json.RawMessage(`{"key":"p~s","providerEpoch":"ep"}`)}
	allocs := testing.AllocsPerRun(100, func() {
		b.publish(ev, "ep")
		for _, c := range clients {
			select {
			case got := <-c.ch:
				if got.seq != ev.Seq || got.kind != ev.Kind || &got.data[0] != &ev.Data[0] {
					t.Fatal("wrong detail")
				}
			default:
				t.Fatal("event missing")
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("publishing an encoded detail made %g allocations", allocs)
	}
}
