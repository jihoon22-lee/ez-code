// Package redact leaves secrets out of text that is shown in lists, stored or
// sent to a phone: commands, error messages and log lines. It knows secrets by
// their form and by the names they are given, so it is a safety net and no
// proof that none is left.
package redact

import (
	"regexp"
	"slices"
	"strings"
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
