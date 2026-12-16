package ade

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
)

// historyModel is one terminal's history beside every byte it was given.
type historyModel struct {
	mu     sync.Mutex // stands for the terminal's mu
	h      *terminalHistory
	output []byte
	oldest uint64
}

func (m *historyModel) append(data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.h.append(data)
	m.output = append(m.output, data...)
}

// randomOutput is a chunk of terminal-like bytes: lines of mixed widths,
// multi-byte characters and now and then a long run without a newline.
func randomOutput(rng *rand.Rand, n int) []byte {
	pieces := [][]byte{[]byte("한"), []byte("🙂"), []byte("\r\n"), []byte("\x1b[1m"), []byte("abc"), []byte("é")}
	var out []byte
	for len(out) < n {
		switch rng.IntN(9) {
		case 0:
			out = append(out, bytes.Repeat([]byte("z"), rng.IntN(300))...)
		default:
			out = append(out, pieces[rng.IntN(len(pieces))]...)
		}
	}
	return out[:n]
}

// checkHistories holds every invariant of a store and its histories, and
// that what each history returns is what its terminal printed.
func checkHistories(t *testing.T, rng *rand.Rand, store *terminalSegments, ring int, models []*historyModel) {
	t.Helper()
	store.mu.Lock()
	count := 0
	for _, m := range models {
		h := m.h
		if h.released {
			if len(h.segments) != 0 {
				t.Fatal("a released history kept segments")
			}
			continue
		}
		count += len(h.segments)
		if _, held := store.holders[h]; held != (len(h.segments) > 0) {
			t.Fatalf("holder record %v for %d segments", held, len(h.segments))
		}
		if len(h.segments) > store.each {
			t.Fatalf("a terminal holds %d segments, more than %d", len(h.segments), store.each)
		}
		for i, segment := range h.segments {
			if len(segment.data) == 0 || len(segment.data) > store.size || cap(segment.data) != store.size {
				t.Fatalf("segment %d holds %d of %d bytes", i, len(segment.data), cap(segment.data))
			}
			next := h.ring.oldest()
			if i+1 < len(h.segments) {
				next = h.segments[i+1].start
			}
			if segment.start+uint64(len(segment.data)) != next {
				t.Fatalf("segment %d ends at %d, the next byte kept is %d", i, segment.start+uint64(len(segment.data)), next)
			}
		}
	}
	if count != store.count || store.count > store.limit {
		t.Fatalf("%d segments allocated, %d held, limit %d", store.count, count, store.limit)
	}
	store.mu.Unlock()

	for _, m := range models {
		m.mu.Lock()
		oldest, end := m.h.bounds()
		if end != uint64(len(m.output)) || oldest < m.oldest || end-oldest > uint64(ring+store.each*store.size) {
			t.Fatalf("history keeps [%d,%d) of %d bytes; oldest was %d", oldest, end, len(m.output), m.oldest)
		}
		m.oldest = oldest
		for range 3 {
			after := oldest + uint64(rng.IntN(int(end-oldest)+1))
			limit := rng.IntN(3*store.size + 1)
			start, stop, data, gap := m.h.read(after, limit)
			if gap || start != after || stop != start+uint64(len(data)) || !bytes.Equal(data, m.output[start:min(end, start+uint64(limit))]) {
				t.Fatalf("read(%d,%d) = [%d,%d) gap %v, differs from the output", after, limit, start, stop, gap)
			}
		}
		if oldest > 0 {
			start, _, data, gap := m.h.read(uint64(rng.IntN(int(oldest))), 16)
			if !gap || start != oldest || !bytes.Equal(data, m.output[oldest:min(end, oldest+16)]) {
				t.Fatalf("a read before the oldest byte did not report the gap: start %d gap %v", start, gap)
			}
		}
		if end > oldest {
			before := oldest + 1 + uint64(rng.IntN(int(end-oldest)))
			limit := 1 + rng.IntN(2*store.size)
			start, kept, data := m.h.page(before, limit)
			raw := max(oldest, before-min(before, uint64(limit)))
			if kept != oldest || start < raw || start >= before || !bytes.Equal(data, m.output[start:before]) {
				t.Fatalf("page(%d,%d) = [%d,%d) oldest %d", before, limit, start, before, kept)
			}
			checkAligned(t, m.output, raw, start, oldest)
			size := uint64(rng.IntN(int(end) + 2))
			tail, kept, stop := m.h.tail(size)
			raw = max(oldest, end-min(end, size))
			if kept != oldest || stop != end || tail < raw || tail > end || tail == end && raw != end {
				t.Fatalf("tail(%d) = %d of [%d,%d)", size, tail, oldest, end)
			}
			checkAligned(t, m.output, raw, tail, oldest)
		}
		if start, _, data := m.h.page(oldest, 10); len(data) != 0 || start != oldest {
			t.Fatalf("a page before the oldest byte returned %d bytes from %d", len(data), start)
		}
		m.mu.Unlock()
	}
}

// checkAligned holds that a start moved from raw only past the first newline
// within terminalLineSearch bytes or past continuation bytes of a character,
// and never from the oldest byte kept.
func checkAligned(t *testing.T, output []byte, raw, start, oldest uint64) {
	t.Helper()
	if start == raw {
		return
	}
	if raw == oldest {
		t.Fatalf("start moved from the oldest byte %d to %d", raw, start)
	}
	if output[start-1] == '\n' && start-raw <= terminalLineSearch && bytes.IndexByte(output[raw:start-1], '\n') < 0 {
		return
	}
	if start-raw <= 3 && !bytes.ContainsFunc(output[raw:start], func(r rune) bool { return r != 0xFFFD }) {
		for _, b := range output[raw:start] {
			if b&0xC0 != 0x80 {
				t.Fatalf("start moved from %d to %d past a byte that begins a character", raw, start)
			}
		}
		return
	}
	t.Fatalf("start moved from %d to %d, neither to a line nor past a character", raw, start)
}

// Reads across the ring and the segments give back what was printed; the
// oldest byte kept only moves forward; no terminal holds more than its
// segments, and all of them together stay within the budget.
func TestTerminalHistoryMatchesWhatWasPrinted(t *testing.T) {
	for seed := range uint64(8) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 99))
			const ring = 48
			store := newTerminalSegments(64, 4, 6*64)
			models := make([]*historyModel, 4)
			for i := range models {
				models[i] = &historyModel{h: store.history(ring)}
			}
			for step := range 3000 {
				m := models[rng.IntN(len(models))]
				// Mostly chunks the ring holds, sometimes one longer than it.
				size := rng.IntN(40)
				if rng.IntN(10) == 0 {
					size = rng.IntN(5 * ring)
				}
				m.append(randomOutput(rng, size))
				if step%7 == 0 {
					checkHistories(t, rng, store, ring, models)
				}
			}
			checkHistories(t, rng, store, ring, models)
			for _, m := range models {
				if m.oldest == 0 {
					t.Fatal("a terminal never lost a segment: the budget was not exercised")
				}
				m.h.release()
			}
			if store.count != 0 || len(store.holders) != 0 {
				t.Fatalf("released histories left %d segments", store.count)
			}
		})
	}
}

func segmentCounts(store *terminalSegments, histories ...*terminalHistory) []int {
	store.mu.Lock()
	defer store.mu.Unlock()
	counts := make([]int, len(histories))
	for i, h := range histories {
		counts[i] = len(h.segments)
	}
	return counts
}

// segmented appends n segments' worth of output to a history whose ring and
// segments hold 4 bytes each: the first 4 bytes fill the ring, and every 4
// after them push 4 older bytes into a segment.
func segmented(h *terminalHistory, n int) {
	if h.ring.end == 0 {
		h.append([]byte("ring"))
	}
	for range n {
		h.append([]byte("next"))
	}
}

// When the budget is used up, the terminal holding the most segments gives up
// its oldest, and its oldest byte moves forward past them.
func TestTerminalSegmentBudgetTakesFromTheLargestHolder(t *testing.T) {
	store := newTerminalSegments(4, 3, 4*4)
	a, b, c := store.history(4), store.history(4), store.history(4)
	segmented(a, 3)
	segmented(b, 1)
	if got := segmentCounts(store, a, b, c); fmt.Sprint(got) != "[3 1 0]" || store.count != 4 {
		t.Fatalf("segments %v, %d allocated", got, store.count)
	}
	oldest, _ := a.bounds()
	segmented(c, 1)
	if got := segmentCounts(store, a, b, c); fmt.Sprint(got) != "[2 1 1]" || store.count != 4 {
		t.Fatalf("the largest holder did not give: segments %v, %d allocated", got, store.count)
	}
	if moved, _ := a.bounds(); moved != oldest+4 {
		t.Fatalf("the oldest byte of the giving terminal moved from %d to %d", oldest, moved)
	}
	if start, _, _, gap := a.read(oldest, 4); !gap || start != oldest+4 {
		t.Fatal("a read of the given-up bytes did not report the gap")
	}
	// c asks again: a still holds the most and gives again.
	segmented(c, 1)
	if got := segmentCounts(store, a, b, c); fmt.Sprint(got) != "[1 1 2]" {
		t.Fatalf("segments %v", got)
	}
	// Now c holds the most itself: it rotates its own oldest.
	segmented(c, 2)
	if got := segmentCounts(store, a, b, c); fmt.Sprint(got) != "[1 1 2]" || store.count != 4 {
		t.Fatalf("c, holding the most, took another terminal's segment: %v", got)
	}
	for _, h := range []*terminalHistory{a, b, c} {
		h.release()
	}
	if store.count != 0 || len(store.holders) != 0 {
		t.Fatalf("%d segments left after every release", store.count)
	}
}

// Between terminals holding as many segments, the asking one rotates its own
// oldest; when it is not among them, the one whose oldest segment is the
// oldest gives.
func TestTerminalSegmentBudgetBreaksTies(t *testing.T) {
	store := newTerminalSegments(4, 4, 4*4)
	a, b, c := store.history(4), store.history(4), store.history(4)
	segmented(a, 2)
	segmented(b, 2)
	bOldest, _ := b.bounds()
	aOldest, _ := a.bounds()
	segmented(a, 2)
	if got := segmentCounts(store, a, b, c); fmt.Sprint(got) != "[2 2 0]" {
		t.Fatalf("segments %v", got)
	}
	if moved, _ := b.bounds(); moved != bOldest {
		t.Fatal("a took b's segment although they held as many")
	}
	if moved, _ := a.bounds(); moved != aOldest+8 {
		t.Fatal("a did not rotate its own oldest segments")
	}
	// c holds none; a and b hold two each, and b's oldest segment is the
	// older: both of a's were made after b's.
	segmented(c, 1)
	if got := segmentCounts(store, a, b, c); fmt.Sprint(got) != "[2 1 1]" {
		t.Fatalf("the terminal with the oldest segment did not give: %v", got)
	}
	if moved, _ := b.bounds(); moved != bOldest+4 {
		t.Fatal("b's oldest byte did not move")
	}
	// Per terminal there are never more than the cap, whatever the budget.
	wide := newTerminalSegments(4, 2, 64*4)
	d := wide.history(4)
	segmented(d, 9)
	if got := segmentCounts(wide, d); fmt.Sprint(got) != "[2]" || wide.count != 2 {
		t.Fatalf("one terminal holds %v segments, %d allocated", got, wide.count)
	}
	if oldest, end := d.bounds(); oldest != end-4-2*4 {
		t.Fatalf("d keeps [%d,%d)", oldest, end)
	}
}

// Appends, reads and releases of many terminals at once, each terminal's
// under its own lock as the registry does, while their appends take each
// other's segments.
func TestTerminalHistoryUnderConcurrentUse(t *testing.T) {
	const ring = 256
	store := newTerminalSegments(512, 4, 5*512)
	models := make([]*historyModel, 6)
	for i := range models {
		models[i] = &historyModel{h: store.history(ring)}
	}
	var group sync.WaitGroup
	for i, m := range models {
		group.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(i), 1))
			for range 1500 {
				m.append(randomOutput(rng, rng.IntN(700)))
			}
		})
		group.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(i), 2))
			for range 1500 {
				m.mu.Lock()
				oldest, end := m.h.bounds()
				after := oldest + uint64(rng.IntN(int(end-oldest)+1))
				start, _, data, _ := m.h.read(after, 300)
				if !bytes.Equal(data, m.output[start:start+uint64(len(data))]) {
					m.mu.Unlock()
					t.Errorf("a concurrent read at %d differs from the output", start)
					return
				}
				if end > oldest {
					start, _, data := m.h.page(end, 400)
					if !bytes.Equal(data, m.output[start:end]) {
						m.mu.Unlock()
						t.Errorf("a concurrent page at %d differs from the output", start)
						return
					}
				}
				m.mu.Unlock()
			}
		})
	}
	group.Wait()
	checkHistories(t, rand.New(rand.NewPCG(7, 7)), store, ring, models)
	var releases sync.WaitGroup
	for _, m := range models {
		releases.Go(m.h.release)
		releases.Go(func() { m.append([]byte("after the release\r\n")) })
	}
	releases.Wait()
	if store.count != 0 || len(store.holders) != 0 {
		t.Fatalf("%d segments left after every release", store.count)
	}
}

// A terminal's segments go back to the budget whenever its entry leaves the
// registry: a close, the trim of ended terminals, and its workspace leaving.
func TestTerminalHistoryIsReleasedWithItsEntry(t *testing.T) {
	s, mux, processes := setupTerminalRoutes(t)
	s.terminals.ring = 1 << 10
	s.terminals.segments = newTerminalSegments(1<<10, 4, 64<<10)
	allocated := func() int {
		s.terminals.segments.mu.Lock()
		defer s.terminals.segments.mu.Unlock()
		return s.terminals.segments.count
	}
	print := func(process *fakeTerminalProcess, n int) {
		t.Helper()
		if _, err := process.output.Write(terminalStream(n)); err != nil {
			t.Fatal(err)
		}
	}
	// The pipe hands the bytes over before the terminal appends them.
	printed := func(terminal *terminalSession, n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			terminal.mu.Lock()
			end := terminal.history.ring.End()
			terminal.mu.Unlock()
			if end == uint64(n) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the terminal appended %d of %d bytes", end, n)
			}
			time.Sleep(time.Millisecond)
		}
	}

	// Closed by the user: the entry and its segments go once it is reaped.
	view := createFixtureTerminal(t, mux)
	process := <-processes
	print(process, 3<<10)
	terminal := s.terminals.lookup("a", view.ID)
	printed(terminal, 3<<10)
	terminal.mu.Lock()
	oldest, end := terminal.history.bounds()
	terminal.mu.Unlock()
	if oldest != 0 || end != 3<<10 || allocated() != 2 {
		t.Fatalf("history keeps [%d,%d) in %d segments", oldest, end, allocated())
	}
	terminalRequest(t, mux, "DELETE", "/api/workspaces/a/terminals/"+view.ID+"?epoch=daemon-epoch", "", 204)
	process.wait <- 0
	waitForTerminalGone(t, mux)
	if allocated() != 0 {
		t.Fatalf("a closed terminal left %d segments allocated", allocated())
	}

	// Trimmed: the oldest ended terminals beyond the limit give theirs back.
	for range terminalEndedLimit + 2 {
		view := createFixtureTerminal(t, mux)
		process := <-processes
		print(process, 2<<10)
		settleFakeTerminal(t, s, view, process)
	}
	// A terminal is reaped before the registry trims the ended ones.
	for deadline := time.Now().Add(2 * time.Second); allocated() != terminalEndedLimit; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d segments allocated for %d ended terminals kept", allocated(), terminalEndedLimit)
		}
	}

	// Their workspace leaving takes the rest.
	s.terminals.forgetWorkspace("a")
	if allocated() != 0 || len(terminalList(t, mux)) != 0 {
		t.Fatalf("%d segments allocated after the workspace left", allocated())
	}
}
