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

func (r *terminalReplay) Read(after uint64, limit int) (start, end uint64, data []byte, truncated bool) {
	oldest := r.end - min(r.end, uint64(len(r.buffer)))
	start = max(oldest, min(after, r.end))
	truncated = start != after
	size := r.end - start
	if limit > 0 {
		size = min(size, uint64(limit))
	}
	end = start + size
	data = make([]byte, size)
	if size > 0 {
		position := int(start % uint64(len(r.buffer)))
		read := copy(data, r.buffer[position:])
		copy(data[read:], r.buffer)
	}
	return start, end, data, truncated
}
