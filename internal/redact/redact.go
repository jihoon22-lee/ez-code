// Package redact leaves secrets out of text that is shown in lists, stored or
// sent to a phone: commands, error messages and log lines. It knows secrets by
// their form and by the names they are given, so it is a safety net and no
// proof that none is left.
package redact

import (
	"bytes"
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Mark stands for what was left out.
const Mark = "<REDACTED>"

// A rule runs only on text that holds one of its hints, in lower case: most
// text has none of them, and looking for them costs next to nothing.
type rule struct {
	hints []string
	find  *regexp.Regexp
	with  string
}

var rules = []rule{
	{[]string{"bearer", "basic"},
		regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`), "$1 " + Mark},
	// Tokens known by how they begin.
	{[]string{"sk-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "xox", "akia", "asia", "aiza", "ya29.", "npm_", "hf_", "eyj"},
		regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|xox[a-z]-[A-Za-z0-9-]{10,}|(?:AKIA|ASIA)[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{30,}|ya29\.[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{30,}|hf_[A-Za-z0-9]{24,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*)`), Mark},
	{[]string{"hooks.slack.com"}, regexp.MustCompile(`(hooks\.slack\.com/services/)[A-Za-z0-9/_-]+`), "${1}" + Mark},
	{[]string{"api.telegram.org"}, regexp.MustCompile(`(api\.telegram\.org/bot)[0-9]+:[A-Za-z0-9_-]+`), "${1}" + Mark},
	{[]string{"key=", "sig=", "signature=", "code="},
		regexp.MustCompile(`(?i)([?&](?:key|sig|signature|code)=)[^&\s"']+`), "${1}" + Mark},
	{[]string{" -u", " --user"},
		regexp.MustCompile(`(\s(?:-u|--user)[\s=]+["']?[^\s:"']+:)[^\s"']*[^\s"'0-9][^\s"']*`), "${1}" + Mark},
	{[]string{"sshpass"}, regexp.MustCompile(`(\bsshpass\s+-p\s*)` + shellWord), "${1}" + Mark},
	{[]string{"mysql"}, regexp.MustCompile(`(\bmysql(?:dump|admin)?\s(?:[^|;&]*\s)?-p)` + shellWord), "${1}" + Mark},
}

const shellWord = `(?:"[^"]*"?|'[^']*'?|[^\s"'])+`

var privateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)

// userinfo runs to the last @ before the path. A password can hold any other
// character, also those that would end the address for a browser.
var userinfo = regexp.MustCompile(`://[^/\s"']+@`)

// Secrets returns text with everything that looks like a secret replaced.
func Secrets(text string) string {
	if strings.Contains(text, "PRIVATE KEY-----") {
		text = privateKey.ReplaceAllString(text, Mark)
	}
	if strings.Contains(text, "://") && strings.Contains(text, "@") {
		text = userinfo.ReplaceAllStringFunc(text, func(m string) string {
			if m == "://git@" { // the name everybody uses, and no password
				return m
			}
			return "://" + Mark + "@"
		})
	}
	lower := strings.ToLower(text)
	holds := func(hint string) bool { return strings.Contains(lower, hint) }
	if slices.ContainsFunc([]string{"pass", "secret", "credential", "key", "token", "authorization", "cookie", "비밀번호", "패스워드", "암호", "pw"}, holds) {
		text = named(text)
	}
	for _, r := range rules {
		if slices.ContainsFunc(r.hints, holds) {
			text = r.find.ReplaceAllString(text, r.with)
		}
	}
	return text
}

// Prose leaves secrets out of what people and agents write about their work.
// Secrets is made for commands and logs: in a sentence it would take "token:
// see the wiki" and "basic authentication" for secrets. So where it would
// leave something out, it is shown only the parts of the line that can hold a
// secret, each with the words it knows one by. A value that has nothing but a
// name and a colon before it stays.
func Prose(text string) string {
	text = brokenKey.ReplaceAllString(wholeKey.ReplaceAllString(text, Mark), Mark)
	var out strings.Builder
	for line := range strings.Lines(text) {
		if Secrets(line) != line {
			line = userinfo.ReplaceAllStringFunc(line, Secrets)
			line = scheme.ReplaceAllStringFunc(line, credential)
			line = byForm.ReplaceAllStringFunc(line, Secrets)
			line = assigned.ReplaceAllStringFunc(line, func(part string) string {
				if harmless(part) {
					return part
				}
				return Secrets(part)
			})
			line = inCommand.ReplaceAllStringFunc(line, Secrets)
		}
		out.WriteString(line)
	}
	return out.String()
}

// In a text a value also ends at a backtick, and without quotes at what is not
// ASCII: a Korean sentence goes on right behind it.
const (
	plain    = `[^\s"'\x60\x80-\x{10FFFF}]`
	output   = `\$\([^)\n]*\)?` // of a command, which has blanks and quotes of its own
	oneValue = `(?:"` + output + `[^"\n]*"?|"(?:[^"\\\n]|\\.)*"?|'[^'\n]*'?|` + plain + `)+`
	inDouble = `(?:[!#-\[\]-~]|\\[!-~])*`
	inSingle = `[!-&(-~]*`
	anyName  = `(?:[A-Za-z0-9_-]+|비밀번호|패스워드|암호)["']?`
	signs    = `[^\w\n\x80-\x{10FFFF}]*`
)

var (
	// A private key that is there and not only spoken of. One that breaks off is
	// looked for by itself: as a second way to match it made 64 KiB that are
	// full of them take seconds.
	wholeKey  = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
	brokenKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?:(?:\s|\\n)*[A-Za-z0-9+/=]{40,})+`)
	// scheme is what follows Bearer or Basic. Behind the name of the header, with
	// nothing but quotes and other signs between, that can be anything. Only the
	// names ignore case: plain would lose s and k with their forms outside ASCII.
	scheme = regexp.MustCompile(`(?i:authorization)` + signs + `[:=]` + signs + `(?i:bearer|basic)[ \t]+\x60?(` + output + `|` + plain + `{7,}[^\s"'\x60,;\x80-\x{10FFFF}])` +
		`|\b((?i:bearer|basic))[ \t]+([A-Za-z0-9._~+/=-]{8,})`)
	byForm = regexp.MustCompile(`hooks\.slack\.com/services/[A-Za-z0-9/_-]+|api\.telegram\.org/bot[0-9]+:[A-Za-z0-9_-]+|[A-Za-z0-9_.-]{15,}`)
	// assigned is a value with its name: in the query of an address, as
	// NAME=value, as a header in quotes and as --name "value". What can also be
	// code or a sentence needs a digit: name = "value1", "name": "value1" and
	// --name value1.
	assigned = regexp.MustCompile(`[?&][A-Za-z0-9_.-]+=[^&\s"'\x60\x80-\x{10FFFF}]+` +
		`|` + anyName + `:?=` + oneValue +
		`|` + anyName + `(?:[ \t]*:?[=:][ \t]*|[ \t]+)(?:"` + inDouble + `[0-9]` + inDouble + `"|'` + inSingle + `[0-9]` + inSingle + `')` +
		`|["'][A-Za-z][A-Za-z0-9-]*:[ \t]*[^"'\x60\n]*[0-9][^"'\x60\n]*["']` +
		`|--?[A-Za-z][A-Za-z0-9_-]*[ \t]+(?:"(?:[^"\\\n]|\\.)+"|'[^'\n]+'|` + plain + `*[0-9]` + plain + `*)`)
	// noValue is one that gives nothing away: TOKEN=$TOKEN, token=<token>,
	// API_KEY=..., token=null, KEY=value, the PASS=12 of a test run,
	// -H "Authorization: Bearer $TOKEN", base64(user:pass) and $(cat token).
	noValue = regexp.MustCompile(`^PASS=\d+\W*$|(?i)^[^\s=:]+(?:[ \t]*:?[=:][ \t]*|[ \t]+)["']?(?:[\w-]+:[ \t]+)?(?:(?:bearer|basic|token)[ \t]+)?` +
		`(?:\$(?:\w+|\{+[\w. ()]*\}*|\([^)]*\)*)|<[a-z_ -]*>?|\{+[a-z_. -]*\}*|%[a-z_]+%?|[.*x]+|base64\(?[a-z_:. -]*|null|nil|none|undefined|true|false|value)["',;:.)\]}/>*]*$`)
	// encodes finds a command that turns a name and a password into base64.
	encodes   = regexp.MustCompile(`(?i)\w:[^\s$%/"'][^\n]*base64|base64[^\n]*\w:[^\s$%/"']`)
	inCommand = regexp.MustCompile(`\s(?:-u|--user)[ \t=]+` + oneValue + `|\bsshpass[ \t]+-p[ \t]*` + oneValue +
		`|\bmysql(?:dump|admin)?[ \t](?:[^|;&\n]*[ \t])?-p` + oneValue)
	words = regexp.MustCompile(`^(?:(?:[A-Za-z][a-z]{0,14}|[A-Z]{1,15})(?:[-_./]+|[:)\]}>*]*$))+$`)
)

// harmless reports that a value with its name gives nothing away. What a
// command prints does not, as long as no secret is in the command.
func harmless(part string) bool {
	_, command, _ := strings.Cut(part, "$(")
	return noValue.MatchString(part) && !encodes.MatchString(command) && Secrets(command) == command
}

// credential leaves out what follows Bearer or Basic, unless it is a word or
// stands for a value. Where the header is not named, "basic 3-column layout" is
// no login either: that is name:password in base64. "OpenCode" read that way
// has a colon too, but also control characters, and no login has (RFC 7617).
func credential(part string) string {
	m := scheme.FindStringSubmatch(part)
	value := m[1] + m[3]
	if words.MatchString(value) || harmless("Authorization: "+value) {
		return part
	}
	if strings.EqualFold(m[2], "basic") {
		// What stands in front of an error is decoded all the same.
		login, _ := base64.RawStdEncoding.DecodeString(strings.TrimRight(value, "=._~-"))
		if !utf8.Valid(login) {
			login = fromLatin1(login)
		}
		if !bytes.Contains(login, []byte(":")) || bytes.ContainsFunc(login, unicode.IsControl) {
			return part
		}
	}
	return strings.TrimSuffix(part, value) + Mark
}

func fromLatin1(text []byte) (out []byte) {
	for _, c := range text {
		out = utf8.AppendRune(out, rune(c))
	}
	return out
}
