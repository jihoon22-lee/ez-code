package ade

// terminalReplay keeps the most recent bytes and their absolute stream offsets.
// The owner serializes reads and appends, and returned data is independent.
type terminalReplay struct {
	buffer []byte
	end    uint64
}

func newTerminalReplay(capacity int) *terminalReplay {
	return &terminalReplay{buffer: make([]byte, max(capacity, 0))}
}

func (r *terminalReplay) End() uint64 {
	return r.end
}

// oldest is the offset of the first byte the ring still holds.
func (r *terminalReplay) oldest() uint64 {
	return r.end - min(r.end, uint64(len(r.buffer)))
}

func (r *terminalReplay) Append(data []byte) {
	start := r.end
	r.end += uint64(len(data))
	if len(data) == 0 || len(r.buffer) == 0 {
		return
	}
	capacity := len(r.buffer)
	if len(data) > capacity {
		data = data[len(data)-capacity:]
		start = r.end - uint64(capacity)
	}
	position := int(start % uint64(capacity))
	written := copy(r.buffer[position:], data)
	copy(r.buffer, data[written:])
}

// copyOut fills dst with the bytes from offset from, which the ring must hold
// together with the len(dst) bytes after it.
func (r *terminalReplay) copyOut(dst []byte, from uint64) {
	if len(dst) == 0 {
		return
	}
	position := int(from % uint64(len(r.buffer)))
	read := copy(dst, r.buffer[position:])
	copy(dst[read:], r.buffer)
}

func (r *terminalReplay) Read(after uint64, limit int) (start, end uint64, data []byte, truncated bool) {
	start = max(r.oldest(), min(after, r.end))
	truncated = start != after
	size := r.end - start
	if limit > 0 {
		size = min(size, uint64(limit))
	}
	end = start + size
	data = make([]byte, size)
	r.copyOut(data, start)
	return start, end, data, truncated
}
