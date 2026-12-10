package ade

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Diagnostics events say what went wrong recently, in a form that can be
// shown and shared. An event carries ez-code's own words and identifiers
// only: a code, a Provider ID, a session key, an HTTP status. Text from
// outside ez-code (a Native error body, a Provider's output, Git's error
// text, a panic value) can hold prompt text, paths and account names, so it
// never becomes part of an event. The screens that show such text locally
// (the Provider manager's log) are left as they are.

const diagEventLimit = 256

type diagEvent struct {
	At       int64  `json:"at"`
	Level    string `json:"level"` // info, warn or error
	Code     string `json:"code"`
	Provider string `json:"provider,omitempty"`
	Session  string `json:"session,omitempty"`
	Status   int    `json:"status,omitempty"`
	Message  string `json:"message"`
}

// diagEvents keeps the latest events in memory. A restart empties it; the
// role's log keeps every event, and the bundle reads them from there.
type diagEvents struct {
	mu   sync.Mutex
	ring [diagEventLimit]diagEvent
	n    int // events noted since the start
}

func (d *diagEvents) add(e diagEvent) {
	d.mu.Lock()
	d.ring[d.n%diagEventLimit] = e
	d.n++
	d.mu.Unlock()
}

// recent returns up to limit events, newest first.
func (d *diagEvents) recent(limit int) []diagEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := min(d.n, diagEventLimit, limit)
	out := make([]diagEvent, 0, count)
	for i := range count {
		out = append(out, d.ring[(d.n-1-i)%diagEventLimit])
	}
	return out
}

// note records an event and writes it to the role's log. It takes only its
// own lock, so it may be called with s.mu held.
func (s *State) note(level, code string, e diagEvent) {
	e.At, e.Level, e.Code = time.Now().UnixMilli(), level, code
	s.diag.add(e)
	logEvent(e)
}

func logEvent(e diagEvent) {
	attrs := []any{"event", e.Code}
	if e.Provider != "" {
		attrs = append(attrs, "provider", e.Provider)
	}
	if e.Session != "" {
		attrs = append(attrs, "session", e.Session)
	}
	if e.Status != 0 {
		attrs = append(attrs, "status", e.Status)
	}
	level := slog.LevelInfo
	switch e.Level {
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	slog.Log(context.Background(), level, e.Message, attrs...)
}
