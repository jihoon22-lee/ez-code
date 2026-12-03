package ade

import (
	"bytes"
	"testing"
)

func TestTerminalReplayOffsetsAndTruncation(t *testing.T) {
	r := newTerminalReplay(6)
	check := func(after uint64, limit int, start, end uint64, want []byte, truncated bool) {
		t.Helper()
		gotStart, gotEnd, got, lost := r.Read(after, limit)
		if gotStart != start || gotEnd != end || !bytes.Equal(got, want) || lost != truncated {
			t.Fatalf("Read(%d,%d) = (%d,%d,%q,%v), want (%d,%d,%q,%v)", after, limit, gotStart, gotEnd, got, lost, start, end, want, truncated)
		}
	}
	check(0, 3, 0, 0, nil, false)
	r.Append([]byte("abcd"))
	check(0, 3, 0, 3, []byte("abc"), false)
	check(3, 3, 3, 4, []byte("d"), false)
	r.Append([]byte("efgh"))
	check(0, 0, 2, 8, []byte("cdefgh"), true)
	check(5, 2, 5, 7, []byte("fg"), false)
	check(50, 0, 8, 8, nil, true)
	r.Append([]byte{0, 1, 2, 3, 4, 5, 6, 255})
	check(8, 0, 10, 16, []byte{2, 3, 4, 5, 6, 255}, true)
	_, _, detached, _ := r.Read(10, 0)
	detached[0] = 0
	check(10, 1, 10, 11, []byte{2}, false)
	if r.End() != 16 {
		t.Fatalf("replay end = %d", r.End())
	}
}

func TestTerminalReplayEmptyCapacityKeepsOffsets(t *testing.T) {
	r := newTerminalReplay(0)
	r.Append([]byte("lost"))
	start, end, data, lost := r.Read(0, 0)
	if start != 4 || end != 4 || len(data) != 0 || !lost {
		t.Fatalf("zero replay = %d %d %q %v", start, end, data, lost)
	}
}
