package ade

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// Linux PSI reports cumulative microseconds. Only "full" means all non-idle
// tasks were stalled. Treat unavailable counters differently from a real zero.
func fullStallTime(data []byte) time.Duration {
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "full" {
			continue
		}
		for _, field := range fields[1:] {
			if raw, ok := strings.CutPrefix(field, "total="); ok {
				us, err := strconv.ParseUint(raw, 10, 64)
				if err == nil && us <= math.MaxInt64/uint64(time.Microsecond) {
					return time.Duration(us) * time.Microsecond
				}
				return -1
			}
		}
	}
	return -1
}

type hostStalls struct{ memory, io time.Duration }

func readHostStalls() hostStalls {
	read := func(resource string) time.Duration {
		data, err := os.ReadFile("/proc/pressure/" + resource)
		if err != nil {
			return -1
		}
		return fullStallTime(data)
	}
	return hostStalls{memory: read("memory"), io: read("io")}
}

// One window per Native process, reset on a successful health check or
// the next event. Only the refresh worker touches it.
type providerStalls struct {
	heard   int64
	start   time.Duration
	initial hostStalls
}

// Ending a busy process also loses its response. If the entire host stalled
// while health checks kept failing, allow that time back, at most half the
// normal limit. A real hang must still end even on a saturated machine.
func (w *providerStalls) busyLimit(heard int64, silent time.Duration, read func() hostStalls) time.Duration {
	limit := providerHangBusyAfter
	if w.start == 0 || w.heard != heard {
		*w = providerStalls{heard: heard, start: silent, initial: read()}
		return limit
	}
	if silent < limit || silent >= limit+limit/2 {
		return limit
	}
	current := read()
	delta := func(before, after time.Duration) time.Duration {
		if before < 0 || after < before {
			return 0
		}
		return after - before
	}
	// Memory and I/O stalls overlap. Never count an interval twice, nor
	// grant an extra probe for noise shorter than a health check timeout.
	stalled := max(delta(w.initial.memory, current.memory), delta(w.initial.io, current.io))
	stalled = min(stalled, silent-w.start, limit/2)
	if stalled < providerHealthTimeout {
		return limit
	}
	return limit + stalled
}
