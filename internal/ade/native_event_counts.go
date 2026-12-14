package ade

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// maxNativeEventTypes is how many types of one Provider are counted by name.
// The pinned schemas declare about a hundred; past the limit an event is
// counted without its name (overflow), so a Provider cannot make the Daemon
// keep names without end.
const maxNativeEventTypes = 256

// maxNativeEventTypeName is the longest type name kept. The pinned schemas'
// longest has 30 characters.
const maxNativeEventTypeName = 64

// nativeEventCounts is how many events of each type the event stream of
// every Provider brought since the Daemon started, and when the first and
// the last of them came. Only an event's type is read, and a name is kept
// only when it is shaped like one; an event without such a type counts as
// untyped, and a frame that is no JSON object as unparsable. Nothing else
// of an event (session IDs, paths, text) is kept.
// Its lock guards the counts alone and is taken with no other lock waited
// for under it.
type nativeEventCounts struct {
	mu        sync.Mutex
	providers map[string]*providerEventCounts
}

type providerEventCounts struct {
	types                         map[string]*nativeEventCount
	untyped, overflow, unparsable int64
}

type nativeEventCount struct {
	count, first, last int64
}

// of is the counts of a Provider, made on its first event. The caller holds
// the lock.
func (c *nativeEventCounts) of(provider string) *providerEventCounts {
	counts := c.providers[provider]
	if counts == nil {
		if c.providers == nil {
			c.providers = map[string]*providerEventCounts{}
		}
		counts = &providerEventCounts{types: map[string]*nativeEventCount{}}
		c.providers[provider] = counts
	}
	return counts
}

// note counts one event a Provider's stream brought at the time given.
func (c *nativeEventCounts) note(provider string, e obj, at time.Time) {
	name := str(e["type"])
	ms := at.UnixMilli()
	c.mu.Lock()
	defer c.mu.Unlock()
	counts := c.of(provider)
	if seen := counts.types[name]; seen != nil {
		seen.count++
		seen.last = ms
		return
	}
	// A name not seen before is checked once, before it is kept.
	switch {
	case !nativeEventTypeName(name):
		counts.untyped++
	case len(counts.types) >= maxNativeEventTypes:
		counts.overflow++
	default:
		counts.types[name] = &nativeEventCount{count: 1, first: ms, last: ms}
	}
}

// noteUnparsable counts a frame of a Provider's stream whose data is no JSON
// object.
func (c *nativeEventCounts) noteUnparsable(provider string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.of(provider).unparsable++
}

// forget drops the counts of a Provider whose registration was removed.
func (c *nativeEventCounts) forget(provider string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.providers, provider)
}

// view is what GET /api/diagnostics shows of the counts: an entry for each
// Provider named, in the order given, with its types by name.
func (c *nativeEventCounts) view(providers []string) []obj {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]obj, 0, len(providers))
	for _, id := range providers {
		entry := obj{"provider": id, "total": int64(0), "types": []obj{}, "untyped": int64(0), "overflow": int64(0), "unparsable": int64(0)}
		if counts := c.providers[id]; counts != nil {
			total := counts.untyped + counts.overflow + counts.unparsable
			types := make([]obj, 0, len(counts.types))
			for _, name := range slices.Sorted(maps.Keys(counts.types)) {
				seen := counts.types[name]
				total += seen.count
				types = append(types, obj{"type": name, "handling": nativeEventHandling(name), "count": seen.count, "first": seen.first, "last": seen.last})
			}
			entry["total"], entry["types"], entry["untyped"], entry["overflow"], entry["unparsable"] = total, types, counts.untyped, counts.overflow, counts.unparsable
		}
		out = append(out, entry)
	}
	return out
}

// nativeEventTypeName reports whether name is shaped like an event type:
// words of lower-case letters, digits, '-' and '_' that begin with a letter,
// joined by dots, at most maxNativeEventTypeName long. Every type a pinned
// schema declares is.
func nativeEventTypeName(name string) bool {
	if len(name) > maxNativeEventTypeName {
		return false
	}
	word := 0
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == '.':
			if word == 0 {
				return false
			}
			word = 0
			continue
		case c >= 'a' && c <= 'z':
		case word > 0 && (c >= '0' && c <= '9' || c == '-' || c == '_'):
		default:
			return false
		}
		word++
	}
	return word > 0
}

var nativeEventHandlings = func() map[string]string {
	handlings := map[string]string{}
	for _, name := range slices.Concat(nativeContract.Declared, nativeContract.Stream) {
		handlings[name] = "declared"
	}
	for _, e := range nativeContract.Events {
		handlings[e.Type] = "handled"
	}
	return handlings
}()

// nativeEventHandling says what the Daemon does with events of a type:
// "handled" for the events of the contract, which it acts on, "declared" for
// the other events the contract names (those the pinned schemas declare and
// those the pinned binaries define for the stream itself), which it lets
// pass, and "unknown" for a name no pinned version has.
func nativeEventHandling(name string) string {
	if handling, ok := nativeEventHandlings[name]; ok {
		return handling
	}
	return "unknown"
}
