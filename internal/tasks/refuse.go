package tasks

import (
	"errors"
	"strconv"
)

var (
	// ErrNotFound says that the place has no such task or note. One of another
	// place is not found either.
	ErrNotFound = errors.New("there is no such task or note in this place")
	// ErrConflict says that a task or a note is no longer what a change was
	// made from.
	ErrConflict = errors.New("this task or note has changed in the meantime: read it again")
)

// Why a change is refused.
const (
	Invalid   = "invalid"   // the request does not hold what it needs
	Forbidden = "forbidden" // somebody else may do this
	Limit     = "limit"     // there is no room for more
)

// Refusal is a change that was not made and why, once for the person and once
// for a model. Agent is short enough and plain enough to be the reason in a
// tool's failure: one line of ASCII, 240 bytes at most.
type Refusal struct {
	Kind  string // Invalid, Forbidden or Limit
	Text  string // Korean
	Agent string // English, says what to do instead
}

// Error is what the model is told: a tool hands on the text of its error.
func (r *Refusal) Error() string { return r.Agent }

func refuse(kind, text, agent string) error {
	return &Refusal{Kind: kind, Text: text, Agent: agent}
}

// quoted shows a model what it sent, in a few characters of plain ASCII.
func quoted(s string) string {
	q := strconv.QuoteToASCII(clip(s, 60))
	if len(q) > 64 {
		q = q[:60] + `..."`
	}
	return q
}
