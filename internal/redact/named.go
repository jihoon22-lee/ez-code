package redact

import (
	"regexp"
	"strings"
)

// word finds where a name can be that of a secret.
var word = regexp.MustCompile(`(?i:` + strong + `|token|authorization|cookie)|(?:PASS|KEY|PW)\b|(?i:-pass)\b`)

const amount = `(?:total|max|maximum|min|minimum|input|output|prompt|completion|context|limit|usage|used|budget|cached?|reasoning|count|per)`

const strong = `passw(?:or)?d|passphrase|secret|credential|(?:api|access|private)[_-]?key|비밀번호|패스워드|암호`

var (
	strongName = regexp.MustCompile(strong)
	// variable is a name that says so little that only an assignment counts,
	// or a header, which has a hyphen.
	variable = regexp.MustCompile(`(?:PASS|KEY|PW)$`)
	// counting names tell how many tokens there are, and so can the word
	// before the name.
	counting = regexp.MustCompile(`tokens|tokencount|(?:^|[_-])` + amount + `(?:[_-]|$)`)
	counted  = regexp.MustCompile(`^` + amount + `$`)
)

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
		start = nameStart(text, start, at)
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

// nameStart takes from a run of name characters what is not part of the name:
// the letter of an escape (\n--password) and what stands before an option.
func nameStart(text string, start, end int) int {
	slashes := 0
	for start-slashes > 0 && text[start-slashes-1] == '\\' {
		slashes++
	}
	if slashes%2 == 1 && text[start] != '-' && start < end {
		start++
	}
	if at := strings.LastIndex(text[start:end], "--"); at > 0 {
		start += at
	}
	return start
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
// empty when the name has none, or is not that of a secret.
func valueOf(text string, start, end int) (from, to int) {
	name := strings.ToLower(text[start:end])
	option := name[0] == '-'
	header := strings.HasSuffix(name, "authorization") || strings.HasSuffix(name, "cookie")
	weak := variable.MatchString(text[start:end])
	if !weak && !header && !strongName.MatchString(name) && !strings.Contains(name, "token") && !(option && strings.HasSuffix(name, "-pass")) {
		return 0, 0
	}
	assigned := weak && !strings.Contains(strings.TrimLeft(name, "-"), "-")
	quote := skip(text, end, `\"'`)
	i := skip(text, quote, " \t")
	switch {
	case i < len(text) && (text[i] == '=' || text[i] == ':' && !assigned):
		i = skip(text, skip(text, i, "=:>"), " \t[")
		if block := skip(text, i, "|>"); block > i {
			i = skip(text, block, "+- \t\r\n") // of YAML
		}
	case option && i < len(text) && (i > quote || text[i] == ',' || text[i] == '\n'):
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
	own := skip(text, i, `\`)
	switch {
	case own < len(text) && (text[own] == '"' || text[own] == '\''):
		to = quoted(text, own+1, text[own], own-i)
	case quote == end && start > 0 && (text[start-1] == '"' || text[start-1] == '\''):
		// The name is in the quotes too: 'Cookie: a=b; c="d"'.
		depth := 0
		for start-2-depth >= 0 && text[start-2-depth] == '\\' {
			depth++
		}
		if to = quoted(text, i, text[start-1], depth); text[to-1] == text[start-1] {
			to -= 1 + depth // the closing quote is not part of the value
		}
	case header:
		to = lineEnd(text, i)
	default:
		for to = i; to < len(text) && !isSpace(text[to]) && text[to] != '"'; to++ {
		}
	}
	if strings.Contains(name, "token") && counts(text[:start], name, text[i:to]) {
		return 0, 0
	}
	return i, to
}

// counts reports that a name with "token" in it says how many there are, or
// which one a parser did not expect.
func counts(before, name, value string) bool {
	bare := strings.Trim(value, `\"',;.()[]{}`)
	number := strings.Trim(bare, "0123456789,._/%kKmM") == ""
	last := ""
	if words := strings.Fields(before[max(0, len(before)-32):]); len(words) > 0 {
		last = strings.ToLower(words[len(words)-1])
	}
	switch {
	case strongName.MatchString(name):
		return false
	case strings.Contains(name, "tokeniz"):
		return true
	case counting.MatchString(name) || name == "token" && counted.MatchString(last):
		return number
	}
	return name == "token" && (last == "unexpected" || last == "expected") && len(value) < 12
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
