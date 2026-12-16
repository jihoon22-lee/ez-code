package ade

import (
	"bytes"
	"sync"
)

const (
	// The bytes a terminal's replay ring lets go are kept in segments of this
	// size, at most terminalSegmentsEach of them, so a terminal keeps about
	// 4.25 MiB of output in all.
	terminalSegmentSize  = 1 << 20
	terminalSegmentsEach = 4
	// All terminals' segments together stay within this. Terminal output can
	// carry secrets, so it is kept in memory only and never written to disk.
	terminalSegmentBudget = 32 << 20
	// A tail or a page that would start inside a line starts at the next line
	// instead, if one begins this close.
	terminalLineSearch = 4 << 10
)

// terminalSegments keeps the older output of the terminals of one registry
// within one budget. A segment is allocated when a terminal first needs it.
// When a new one would exceed the budget, the terminal holding the most
// segments gives up its oldest: the asking terminal itself when it is one of
// them, else the one whose oldest segment is the oldest.
//
// mu guards the segments of every terminal, because an append of one terminal
// can take a segment of another. It is taken last: under a terminal's mu
// (terminalRegistry.mu, terminalSession.mu, then this) and never around
// another lock.
type terminalSegments struct {
	mu      sync.Mutex
	size    int // bytes of one segment
	each    int // segments one terminal keeps
	limit   int // segments of all terminals together
	count   int // segments allocated
	serial  uint64
	holders map[*terminalHistory]struct{}
}

func newTerminalSegments(size, each, budget int) *terminalSegments {
	if size <= 0 || each <= 0 || budget < size {
		panic("terminal history needs room for one segment")
	}
	return &terminalSegments{size: size, each: each, limit: budget / size, holders: map[*terminalHistory]struct{}{}}
}

type terminalSegment struct {
	start  uint64 // offset of data[0]
	data   []byte // filled part; cap is the segment size
	serial uint64 // allocation order, oldest first
}

// terminalHistory is what a terminal keeps of its output: the ring of the most
// recent bytes and, before them, segments of what the ring let go, with no
// hole between them. The terminal's mu serializes appends and reads; the
// methods take the store's mu for the segments.
type terminalHistory struct {
	ring     *terminalReplay
	store    *terminalSegments
	segments []terminalSegment // oldest first; guarded by store.mu
	released bool              // guarded by store.mu
}

func (s *terminalSegments) history(ring int) *terminalHistory {
	if ring <= 0 {
		panic("terminal history needs a ring")
	}
	return &terminalHistory{ring: newTerminalReplay(ring), store: s}
}

// append adds output, first moving what the ring is about to drop into the
// segments: the oldest bytes the ring holds and, when data is longer than the
// ring, the head of data that the ring would never hold.
func (h *terminalHistory) append(data []byte) {
	ring := h.ring
	end := ring.end + uint64(len(data))
	keep := end - min(end, uint64(len(ring.buffer)))
	if from := ring.oldest(); keep > from {
		h.store.mu.Lock()
		if !h.released {
			held := min(keep, ring.end)
			for at := from; at < held; {
				segment := h.writable(at)
				n := min(held-at, uint64(cap(segment.data)-len(segment.data)))
				filled := len(segment.data)
				segment.data = segment.data[:filled+int(n)]
				ring.copyOut(segment.data[filled:], at)
				at += n
			}
			// The head of data the ring never holds starts at ring.end.
			for head := data[:keep-held]; len(head) > 0; {
				segment := h.writable(keep - uint64(len(head)))
				n := copy(segment.data[len(segment.data):cap(segment.data)], head)
				segment.data = segment.data[:len(segment.data)+n]
				head = head[n:]
			}
		}
		h.store.mu.Unlock()
	}
	ring.Append(data)
}

// writable returns the segment the byte at offset at goes into: the newest
// while it has room, else a new one. The caller holds store.mu.
func (h *terminalHistory) writable(at uint64) *terminalSegment {
	if n := len(h.segments); n > 0 && len(h.segments[n-1].data) < cap(h.segments[n-1].data) {
		return &h.segments[n-1]
	}
	buffer := h.store.take(h)
	h.store.serial++
	h.segments = append(h.segments, terminalSegment{start: at, data: buffer[:0], serial: h.store.serial})
	h.store.holders[h] = struct{}{}
	return &h.segments[len(h.segments)-1]
}

// take returns an empty segment buffer for h, from the budget or from the
// oldest segment of the terminal that must give one up. The caller holds mu.
func (s *terminalSegments) take(h *terminalHistory) []byte {
	if len(h.segments) >= s.each {
		return h.dropOldest()
	}
	if s.count < s.limit {
		s.count++
		return make([]byte, 0, s.size)
	}
	var victim *terminalHistory
	for other := range s.holders {
		if victim == nil || s.gives(other, victim, h) {
			victim = other
		}
	}
	return victim.dropOldest()
}

// gives reports whether a rather than b gives up a segment for asking: the
// one with more segments; between equals the asking terminal, then the one
// whose oldest segment is older. The caller holds mu.
func (s *terminalSegments) gives(a, b, asking *terminalHistory) bool {
	if len(a.segments) != len(b.segments) {
		return len(a.segments) > len(b.segments)
	}
	if a == asking || b == asking {
		return a == asking
	}
	return a.segments[0].serial < b.segments[0].serial
}

// dropOldest removes h's oldest segment and returns its emptied buffer for
// reuse. Its bytes are gone: oldest moves to the next segment or the ring.
// The caller holds store.mu.
func (h *terminalHistory) dropOldest() []byte {
	buffer := h.segments[0].data[:0]
	h.segments[0] = terminalSegment{}
	h.segments = h.segments[1:]
	if len(h.segments) == 0 {
		delete(h.store.holders, h)
	}
	return buffer
}

// release gives back the segments of a terminal that left the registry. What
// it appends afterwards (a shell still ending) stays in the ring only.
func (h *terminalHistory) release() {
	s := h.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.released {
		return
	}
	h.released = true
	s.count -= len(h.segments)
	h.segments = nil
	delete(s.holders, h)
}

// oldestLocked is the offset of the first byte still kept. The caller holds
// store.mu.
func (h *terminalHistory) oldestLocked() uint64 {
	if len(h.segments) > 0 {
		return h.segments[0].start
	}
	return h.ring.oldest()
}

// bounds returns the first byte still kept and the end of the output.
func (h *terminalHistory) bounds() (oldest, end uint64) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	return h.oldestLocked(), h.ring.end
}

// copyLocked fills dst with the bytes from offset from, all of which must be
// kept. The caller holds store.mu.
func (h *terminalHistory) copyLocked(dst []byte, from uint64) {
	for _, segment := range h.segments {
		if len(dst) == 0 {
			return
		}
		if end := segment.start + uint64(len(segment.data)); from >= segment.start && from < end {
			n := copy(dst, segment.data[from-segment.start:])
			dst, from = dst[n:], from+uint64(n)
		}
	}
	h.ring.copyOut(dst, from)
}

// read copies up to limit bytes of output from offset after. When the bytes
// at after are no longer kept, it reads from the oldest that is and reports
// the gap; an offset beyond the end reads nothing from the end.
func (h *terminalHistory) read(after uint64, limit int) (start, end uint64, data []byte, gap bool) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	oldest := h.oldestLocked()
	start = max(oldest, min(after, h.ring.end))
	size := min(h.ring.end-start, uint64(max(limit, 0)))
	data = make([]byte, size)
	h.copyLocked(data, start)
	return start, start + size, data, after < oldest
}

// page returns up to limit bytes that end at before, with the oldest offset
// still kept. A page cut by the limit starts at a line (alignLocked); one that
// reaches the oldest byte starts there, mid-line or not, so that paging back
// always ends. Nothing is returned when before is not after oldest.
func (h *terminalHistory) page(before uint64, limit int) (start, oldest uint64, data []byte) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	oldest = h.oldestLocked()
	before = min(before, h.ring.end)
	if before <= oldest || limit <= 0 {
		return before, oldest, nil
	}
	start = max(oldest, before-min(before, uint64(limit)))
	if start > oldest {
		start = h.alignLocked(start, before)
	}
	data = make([]byte, before-start)
	h.copyLocked(data, start)
	return start, oldest, data
}

// tail returns where the last size bytes of output start, moved to a line
// like a page, with the first offset still kept and the end.
func (h *terminalHistory) tail(size uint64) (start, oldest, end uint64) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	oldest, end = h.oldestLocked(), h.ring.end
	start = max(oldest, end-min(end, size))
	if start > oldest && start < end {
		start = h.alignLocked(start, end)
	}
	return start, oldest, end
}

// alignLocked moves a start that falls inside a line past the first newline
// within terminalLineSearch bytes, else past the UTF-8 continuation bytes it
// falls among. It keeps at least one byte before bound, so a page is never
// empty. The byte before start must be kept. The caller holds store.mu.
func (h *terminalHistory) alignLocked(start, bound uint64) uint64 {
	var previous [1]byte
	h.copyLocked(previous[:], start-1)
	if previous[0] == '\n' || bound-start < 2 {
		return start
	}
	window := make([]byte, min(bound-start-1, terminalLineSearch))
	h.copyLocked(window, start)
	if i := bytes.IndexByte(window, '\n'); i >= 0 {
		return start + uint64(i) + 1
	}
	for i := 0; i < len(window) && i < 3 && window[i]&0xC0 == 0x80; i++ {
		start++
	}
	return start
}
