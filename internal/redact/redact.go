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

const (
	// value is what follows a name: a quoted text of one line, or all up to
	// the next space or double quote. That takes too much where a shell would
	// end the value, and never too little.
	value = `(` + Mark + `|"[^"\n]*"?|'[^'\n]*'?|[^\s"]+)`
	names = `(?:api[_-]?key|access[_-]?key|private[_-]?key|secret[_-]?key|password|passwd|passphrase|secret|credentials?|(?:access|auth|refresh|id|bearer)[_-]?token)[a-z0-9_-]*`
)

// A rule runs only on text that holds one of its hints, in lower case: most
// text has none of them, and looking for them costs next to nothing.
type rule struct {
	hints []string
	find  *regexp.Regexp
	with  string
}

var rules = []rule{
	{[]string{"private key-----"},
		regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), Mark},
	{[]string{"authorization"}, regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?)(?:[a-z]+\s+)?[^\s"']+`), "${1}" + Mark},
	{[]string{"bearer", "basic"},
		regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`), "$1 " + Mark},
	// Tokens known by how they begin.
	{[]string{"sk-", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "xox", "akia", "asia", "aiza", "ya29.", "npm_", "hf_", "eyj"},
		regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{12,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|xox[a-z]-[A-Za-z0-9-]{10,}|(?:AKIA|ASIA)[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{30,}|ya29\.[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{30,}|hf_[A-Za-z0-9]{24,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*)`), Mark},
	{[]string{"hooks.slack.com"}, regexp.MustCompile(`(hooks\.slack\.com/services/)[A-Za-z0-9/_-]+`), "${1}" + Mark},
	{[]string{"api.telegram.org"}, regexp.MustCompile(`(api\.telegram\.org/bot)[0-9]+:[A-Za-z0-9_-]+`), "${1}" + Mark},
	// name=value and "name": "value"
	{[]string{"key", "pass", "secret", "credential", "token"},
		regexp.MustCompile(`(?i)(` + names + `["']?\s*[:=]\s*)` + value), "${1}" + Mark},
	{[]string{"token=", "secret=", "password=", "pass=", "key="},
		regexp.MustCompile(`((?:TOKEN|SECRET|PASSWORD|PASS|KEY)=)` + value), "${1}" + Mark},
	{[]string{"token=", "key=", "sig=", "signature=", "code="},
		regexp.MustCompile(`(?i)([?&](?:token|key|sig|signature|code)=)[^&\s"']+`), "${1}" + Mark},
	// --name value
	{[]string{"-pass", "-token", "-secret", "-api", "-access", "-private"},
		regexp.MustCompile(`(?i)(-(?:password|passwd|passphrase|pass|token|secret|api-?key|access-?key|private-?key)(?:\s+|=))` + value), "${1}" + Mark},
	{[]string{" -u", " --user"},
		regexp.MustCompile(`(\s(?:-u|--user)[\s=]+["']?[^\s:"']+:)[^\s"']*[^\s"'0-9][^\s"']*`), "${1}" + Mark},
	{[]string{"sshpass"}, regexp.MustCompile(`(\bsshpass\s+-p\s*)` + value), "${1}" + Mark},
	{[]string{"mysql"}, regexp.MustCompile(`(\bmysql(?:dump|admin)?\s(?:[^|;&]*\s)?-p)` + value), "${1}" + Mark},
}

// userinfo runs to the last @ before the path: a password can hold one.
var userinfo = regexp.MustCompile(`://[^/?#\s"']+@`)

// Secrets returns text with everything that looks like a secret replaced.
func Secrets(text string) string {
	if strings.Contains(text, "://") && strings.Contains(text, "@") {
		text = userinfo.ReplaceAllStringFunc(text, func(m string) string {
			if m == "://git@" { // the name everybody uses, and no password
				return m
			}
			return "://" + Mark + "@"
		})
	}
	lower := strings.ToLower(text)
	for _, r := range rules {
		if slices.ContainsFunc(r.hints, func(hint string) bool { return strings.Contains(lower, hint) }) {
			text = r.find.ReplaceAllString(text, r.with)
		}
	}
	return text
}
