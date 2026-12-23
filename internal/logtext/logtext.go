// Package logtext makes what a program printed fit to be shown, stored and
// given to a model: the end of it, without what only steers a terminal and
// without secrets.
package logtext

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"ez-code/internal/redact"
)

// Plain takes out of a program's output what a terminal would not show: escape
// sequences, control characters, and characters that nobody sees but that
// change how the rest reads. Of a line that was written over itself, as a
// progress bar is, the last state stays.
func Plain(raw string) string {
	var out strings.Builder
	out.Grow(len(raw))
	var line []byte
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRuneInString(raw[i:])
		switch {
		case r == 0x1b:
			i += escape(raw[i:])
			continue
		case r == '\n':
			out.Write(append(line, '\n'))
			line = line[:0]
		case r == '\r':
			// Written over only when something other than the line's end follows.
			if rest := raw[i+1:]; rest != "" && rest[0] != '\n' && rest[0] != '\r' {
				line = line[:0]
			}
		case r == '\t':
			line = append(line, '\t')
		case r == utf8.RuneError && size == 1, unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == '\u2028', r == '\u2029':
		default:
			line = append(line, raw[i:i+size]...)
		}
		i += size
	}
	out.Write(line)
	return out.String()
}

// escape is the length of the escape sequence s begins with. One that is cut
// off runs to the end.
func escape(s string) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[': // parameters, then one letter
		for i := 2; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return i + 1
			}
			if s[i] < 0x20 || s[i] > 0x7e {
				return i // no such sequence: what follows is text
			}
		}
		return len(s)
	case ']', 'P', 'X', '^', '_': // a string that a bell or ESC \ ends
		for i := 2; i < len(s); i++ {
			switch {
			case s[i] == 0x07:
				return i + 1
			case s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\':
				return i + 2
			case s[i] == '\n':
				return i
			}
		}
		return len(s)
	case '(', ')', '*', '+', '#', '%', ' ':
		return min(3, len(s))
	}
	if s[1] >= 0x30 && s[1] <= 0x7e {
		return 2
	}
	return 1
}

// Tail keeps the end of what is written to it.
type Tail struct {
	limit int
	kept  []byte
	cut   bool
}

// NewTail returns a Tail for the last limit bytes.
func NewTail(limit int) *Tail { return &Tail{limit: limit} }

func (t *Tail) Write(p []byte) (int, error) {
	t.kept = append(t.kept, p...)
	if len(t.kept) > 2*t.limit {
		t.kept = append(t.kept[:0], t.kept[len(t.kept)-t.limit:]...)
		t.cut = true
	}
	return len(p), nil
}

// Text is the end of the output in at most limit bytes, made of whole lines
// where it can be, and whether something came before it.
func (t *Tail) Text(limit int) (text string, cut bool) {
	raw, cut := t.kept, t.cut
	if len(raw) > t.limit {
		raw, cut = raw[len(raw)-t.limit:], true
	}
	if cut {
		// The first line has lost its beginning, and with it the sign by which
		// an escape sequence or a secret in it would be known.
		if at := bytes.IndexByte(raw, '\n'); at >= 0 {
			raw = raw[at+1:]
		}
	}
	text = Shown(string(raw), cut)
	short, shortened := Last(text, limit)
	return short, cut || shortened
}

// Shown is a program's output as it is shown: plain and without secrets. cut
// says that its beginning is missing.
func Shown(raw string, cut bool) string {
	text := Plain(raw)
	if cut {
		// The rest of a private key whose first line is gone.
		end := strings.Index(text, "PRIVATE KEY-----")
		if begin := strings.Index(text, "-----BEGIN "); end >= 0 && (begin < 0 || begin > end) {
			text = redact.Mark + text[end+len("PRIVATE KEY-----"):]
		}
	}
	return redact.Secrets(text)
}

// Last is the end of text in at most limit bytes. It begins with a whole line
// unless the last line alone is longer.
func Last(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	text = text[len(text)-limit:]
	if at := strings.IndexByte(text, '\n'); at >= 0 && at+1 < len(text) {
		return text[at+1:], true
	}
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return text, true
}
