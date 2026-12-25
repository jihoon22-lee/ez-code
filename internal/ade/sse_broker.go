package ade

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
)

const sseClientQueueSize = 256

type sseClient struct {
	id          string
	detailOnly  bool
	detailKey   string
	detailEpoch string
	multi       bool
	deltas      bool

	mu       sync.RWMutex
	selected map[string]bool

	ch       chan wireEvent
	overflow atomic.Bool
	wake     chan struct{}

	// queued, when set, sees each event at the moment it is queued, before
	// it is. Only tests set it, to place something exactly there.
	queued func(wireEvent)
}

func newSSEClient(id string, detailOnly bool, detailKey, detailEpoch string, multi, deltas bool, selected map[string]bool) *sseClient {
	sel := make(map[string]bool, len(selected))
	for k, v := range selected {
		if v {
			sel[k] = true
		}
	}
	return &sseClient{
		id:          id,
		detailOnly:  detailOnly,
		detailKey:   detailKey,
		detailEpoch: detailEpoch,
		multi:       multi,
		deltas:      deltas,
		selected:    sel,
		ch:          make(chan wireEvent, sseClientQueueSize),
		wake:        make(chan struct{}, 1),
	}
}

func (c *sseClient) accepts(entry Event, currentEpoch string) bool {
	if entry.Key == "" {
		return !c.detailOnly || entry.Kind == "resync"
	}
	if c.multi {
		c.mu.RLock()
		ok := c.selected[entry.Key]
		c.mu.RUnlock()
		return ok && currentEpoch != "" && currentEpoch == entry.ProviderEpoch
	}
	if entry.Key != c.detailKey {
		return false
	}
	return !c.detailOnly || entry.ProviderEpoch == c.detailEpoch
}

func (c *sseClient) enqueue(we wireEvent) {
	if c.queued != nil {
		c.queued(we)
	}
	select {
	case c.ch <- we:
	default:
		c.overflow.Store(true)
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
}

func (c *sseClient) setSelected(keys []string) {
	c.mu.Lock()
	next := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k != "" {
			next[k] = true
		}
	}
	c.selected = next
	c.mu.Unlock()
}

type sseBroker struct {
	mu      sync.Mutex
	clients map[*sseClient]struct{}
	byID    map[string]*sseClient
	signal  chan struct{} // present only while a test waits for a publication
}

func newSSEBroker() *sseBroker {
	return &sseBroker{
		clients: map[*sseClient]struct{}{},
		byID:    map[string]*sseClient{},
	}
}

func (b *sseBroker) nextSignal() <-chan struct{} {
	b.mu.Lock()
	if b.signal == nil {
		b.signal = make(chan struct{})
	}
	ch := b.signal
	b.mu.Unlock()
	return ch
}

func (b *sseBroker) subscribe(c *sseClient) {
	b.mu.Lock()
	b.clients[c] = struct{}{}
	if c.id != "" {
		b.byID[c.id] = c
	}
	b.mu.Unlock()
}

func (b *sseBroker) unsubscribe(c *sseClient) {
	b.mu.Lock()
	delete(b.clients, c)
	if c.id != "" && b.byID[c.id] == c {
		delete(b.byID, c.id)
	}
	b.mu.Unlock()
}

// publish fans out an event only to subscribed clients whose topic/session filter matches.
// Never blocks the caller (overflowing slow clients trigger a clean resync/snapshot).
func (b *sseBroker) publish(entry Event, currentEpoch string) {
	b.mu.Lock()
	if b.signal != nil {
		close(b.signal)
		b.signal = nil
	}
	if len(b.clients) == 0 {
		b.mu.Unlock()
		return
	}
	// Most events already have the same bytes for both protocols. Keep
	// the views on the stack and only capture the legacy text prefix
	// when a client that actually needs it is listening.
	delta := entry.forClient(true)
	var full wireEvent
	haveFull := false
	for c := range b.clients {
		if !c.accepts(entry, currentEpoch) {
			continue
		}
		if c.deltas || entry.preview == nil {
			c.enqueue(delta)
			continue
		}
		if !haveFull {
			full = entry.forClient(false)
			haveFull = true
		}
		c.enqueue(full)
	}
	b.mu.Unlock()
}

func (b *sseBroker) updateSubscription(clientID string, sessions []string) (*sseClient, bool) {
	b.mu.Lock()
	c, ok := b.byID[clientID]
	b.mu.Unlock()
	if !ok || c.detailOnly || !c.multi {
		return nil, false
	}
	c.setSelected(sessions)
	return c, true
}

// updateEventSubscription allows an open multiplexed SSE connection to switch
// its watched session keys without tearing down the EventSource or re-fetching snapshots.
func (s *State) updateEventSubscription(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID string   `json:"clientId"`
		Sessions []string `json:"sessions"`
	}
	if !input(w, r, &in) {
		return
	}
	if in.ClientID == "" || len(in.ClientID) > 128 || len(in.Sessions) > 4 {
		http.Error(w, "구독 요청을 확인하세요.", http.StatusBadRequest)
		return
	}
	c, ok := s.broker.updateSubscription(in.ClientID, in.Sessions)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Push any active live streaming snapshot for newly selected sessions onto the open stream.
	// Each carries the revision it was read at, so it is queued under s.mu like
	// every emitted event: a delta emitted in between would otherwise reach the
	// client ahead of this older text, and the id would go back.
	s.mu.Lock()
	rev := s.revision
	for _, id := range in.Sessions {
		if id == "" {
			continue
		}
		msg, hasLive := s.live[id]
		row, exists := s.sessions[id]
		provider := s.providers[row.Provider]
		if hasLive && exists && provider != nil && s.health[row.Provider].API {
			raw, _ := json.Marshal(scopedText{msg.message(), id, provider.epoch})
			c.enqueue(wireEvent{seq: rev, kind: "text", data: raw})
		}
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
