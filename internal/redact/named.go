package redact

import (
	"regexp"
	"strings"
)

// word is what makes a name that of a secret. In lower case "pass" and "key"
// name other things too.
var word = regexp.MustCompile(`(?i:passw(?:or)?d|passphrase|secret|credential|(?:api|access|private)[_-]?key|token|authorization|cookie)|(?:PASS|KEY)\b|-(?i:pass)\b`)

// maxValue is how far a quoted value is followed.
const maxValue = 8 << 10

// named leaves out what follows the name of a secret: name=value,
// "name": "value", a header, --name value, also in JSON that is itself a
// string and in lists of arguments. Names inside a value count as well: where
// a quote was never closed, what looks like the end of one value can be the
// start of the next.
func named(text string) string {
	var out strings.Builder
	done := 0
	for at := 0; ; {
		m := word.FindStringIndex(text[at:])
		if m == nil {
			break
		}
		start, end := at+m[0], at+m[1]
		at = end
		for start > 0 && identifier(text[start-1]) {
			start--
		}
		for end < len(text) && identifier(text[end]) {
			end++
		}
		from, to := valueOf(text, start, end)
		if from, to = max(from, done), min(to, len(text)); to <= from {
			continue
		}
		if from > done || done == 0 {
			out.WriteString(text[done:from])
			out.WriteString(Mark)
		}
		done = to
	}
	if done == 0 {
		return text
	}
	return out.String() + text[done:]
}

func identifier(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

// skip is the first position from i on whose character is not one of set.
func skip(text string, i int, set string) int {
	for i < len(text) && strings.IndexByte(set, text[i]) >= 0 {
		i++
	}
	return i
}

// lineEnd is where the line of i ends.
func lineEnd(text string, i int) int {
	if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
		return i + n
	}
	return len(text)
}

// valueOf finds the value that belongs to the name in text[start:end]. It is
// empty when the name has none.
func valueOf(text string, start, end int) (from, to int) {
	name := strings.ToLower(text[start:end])
	flag := name[0] == '-'
	header := strings.HasSuffix(name, "authorization") || strings.HasSuffix(name, "cookie")
	if (strings.Contains(name, "authorization") || strings.Contains(name, "cookie")) && !header {
		return 0, 0 // the name of a package or an option
	}
	quote := skip(text, end, `\"'`)
	i := skip(text, quote, " \t")
	switch {
	case i < len(text) && (text[i] == '=' || text[i] == ':'):
		if name == "pass" || name == "key" || strings.HasSuffix(name, "_pass") || strings.HasSuffix(name, "_key") {
			// Only as a variable: PASS=x, and not "PASS: 12".
			if text[i] == ':' && !strings.Contains(name, "api") && !strings.Contains(name, "access") && !strings.Contains(name, "private") && !strings.Contains(name, "secret") {
				return 0, 0
			}
		}
		i = skip(text, skip(text, i, "=:>"), " \t[")
		if j := skip(text, i, "|>"); j > i {
			i = skip(text, j, "+- \t\r\n") // a YAML block
		}
	case flag && i < len(text) && (i > quote || text[i] == ',' || text[i] == '\n'):
		i = skip(text, i, ", \t\r\n")
		if strings.HasPrefix(text[i:], "\\\n") {
			i = skip(text, i+1, " \t\r\n")
		}
	default:
		return 0, 0
	}
	if i >= len(text) {
		return 0, 0
	}
	own := i + len(text[i:]) - len(strings.TrimLeft(text[i:], `\`))
	switch {
	case own < len(text) && (text[own] == '"' || text[own] == '\''):
		to = quoted(text, own+1, text[own], own-i)
	case quote == end && start > 0 && (text[start-1] == '"' || text[start-1] == '\''):
		// The name is in the quotes too: 'Cookie: a=b; c="d"'.
		depth := 0
		for start-2-depth >= 0 && text[start-2-depth] == '\\' {
			depth++
		}
		to = quoted(text, i, text[start-1], depth)
		if to < len(text) || strings.HasSuffix(text, text[start-1:start]) {
			to-- // the quote is not part of the value
		}
	case header:
		return i, lineEnd(text, i)
	default:
		for to = i; to < len(text) && !isSpace(text[to]) && text[to] != '"'; to++ {
		}
	}
	if counts(name, text[i:to]) {
		return 0, 0
	}
	return i, to
}

// quoted finds the end of a text that a quote with depth backslashes before it
// opened, behind the closing quote and what is attached to it. A quote that is
// never closed takes the rest of the line.
func quoted(text string, i int, q byte, depth int) int {
	slashes := 0
	for k := i; k < min(len(text), i+maxValue); k++ {
		switch {
		case text[k] == '\\':
			slashes++
			continue
		case text[k] == q && slashes >= depth && (slashes-depth)%(2*(depth+1)) == 0:
			return attached(text, k+1)
		}
		slashes = 0
	}
	return lineEnd(text, i)
}

// attached goes on over what a shell adds to a quoted text: "a"b'c'. It stops
// at the name of another value.
func attached(text string, i int) int {
	for i < len(text) {
		if c := text[i]; c == '"' || c == '\'' {
			i = quoted(text, i+1, c, 0)
			continue
		}
		end := i
		for end < len(text) && !isSpace(text[end]) && strings.IndexByte(`,;&|)}]\"'=:`, text[end]) < 0 {
			end++
		}
		if end == i || end < len(text) && (text[end] == '=' || text[end] == ':') {
			break
		}
		i = end
	}
	return i
}

// counts reports that a name with "token" in it counts them, or says which one
// a parser did not expect.
func counts(name, value string) bool {
	if !strings.Contains(name, "token") || strings.Contains(name, "secret") {
		return false
	}
	bare := strings.Trim(value, `\"',;.()[]{}`)
	return strings.Contains(name, "tokens") || strings.Contains(name, "tokeniz") ||
		strings.Trim(bare, "0123456789,._/%kKmM") == "" || strings.Trim(name, "-") == "token" && name[0] != '-' && bare == value && len(value) < 12
}
