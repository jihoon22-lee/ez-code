package tasks

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ez-code/internal/redact"
)

// oneLine makes one line of a text: what separates its words becomes a space.
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "\uFFFD"), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "")

// lines cleans a text that keeps its lines. One without a word is empty.
func lines(s string) string {
	s = lineEnds.Replace(strings.ToValidUTF8(s, "\uFFFD"))
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return s
}

// trimLines takes away the empty lines around a text. What the first line is
// indented by stays: it can be code.
func trimLines(s string) string { return strings.TrimRight(strings.TrimLeft(s, "\n"), " \t\n") }

// clip cuts a text to n runes.
func clip(s string, n int) string {
	count, end := 0, 0
	for i := range s {
		if count++; count == n {
			end = i // the last one makes room for the sign
		} else if count > n {
			return strings.TrimSpace(s[:end]) + "…"
		}
	}
	return s
}

func checkTitle(s string) (string, error) {
	s = oneLine(s)
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return "", refuse(Invalid, "제목을 적어야 합니다.", "Give a title.")
	case n > maxTitle:
		return "", refuse(Invalid, "제목은 200자까지 쓸 수 있습니다.", "Shorten the title to 200 characters and put the rest into the text.")
	}
	return s, nil
}

func checkBody(s string) (string, error) {
	s = lines(s)
	if len(s) > maxBody {
		return "", refuse(Invalid, "본문은 64KB까지 쓸 수 있습니다.", "Shorten the text to 64 KiB.")
	}
	return s, nil
}

func checkCriterion(s string) (string, error) {
	s = oneLine(s)
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return "", refuse(Invalid, "완료 조건의 내용을 적어야 합니다.", "Leave out the empty criterion or say what must hold.")
	case n > maxCriterion:
		return "", refuse(Invalid, "완료 조건은 500자까지 쓸 수 있습니다.", "Shorten each criterion to 500 characters.")
	}
	return s, nil
}

func checkComment(s string) (string, error) {
	s = trimLines(lines(s))
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return "", refuse(Invalid, "댓글의 내용을 적어야 합니다.", "Say something in the comment or leave it out.")
	case n > maxComment:
		return "", refuse(Invalid, "댓글은 4,000자까지 쓸 수 있습니다.", "Shorten the comment to 4,000 characters.")
	}
	return s, nil
}

func checkPriority(p int) error {
	if p < -1 || p > 1 {
		return refuse(Invalid, "우선순위는 높음, 보통, 낮음 가운데 하나여야 합니다.", "Use the priority low, normal or high.")
	}
	return nil
}

func checkDates(starts, due string) error {
	for _, day := range []string{starts, due} {
		if _, err := time.Parse(time.DateOnly, day); day != "" && err != nil {
			return refuse(Invalid, "날짜는 달력에 있는 날을 2026-01-31처럼 적어야 합니다.", "Write a date as YYYY-MM-DD and take a day that exists.")
		}
	}
	if starts != "" && due != "" && starts > due {
		return refuse(Invalid, "시작일은 마감일보다 늦을 수 없습니다.", "Take a start date that is not after the due date.")
	}
	return nil
}

var linkKinds = []string{LinkSession, LinkWorkspace, LinkIssue, LinkPR, LinkSchedule, LinkNote}

// check cleans a link. Its label is what somebody else called the target, so
// that one that is too long is cut and not refused.
func (l Link) check() (Link, error) {
	switch {
	case !slices.Contains(linkKinds, l.Kind) || l.Role != "" && l.Role != Assigned:
		return Link{}, refuse(Invalid, "연결의 종류가 올바르지 않습니다.", "Link a session, workspace, issue, pr, schedule or note.")
	case l.Target == "" || len(l.Target) > maxTarget || !utf8.ValidString(l.Target) || strings.ContainsRune(l.Target, 0):
		return Link{}, refuse(Invalid, "연결할 대상이 올바르지 않습니다.", "Name the target of the link in 1 to 1,024 bytes.")
	}
	l.Label = clip(oneLine(l.Label), maxLabel)
	return l, nil
}

// keyForms finds what can be a key by its form alone: a private key, also one
// that breaks off, an address that is one, and a run of the characters keys
// are made of.
var keyForms = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----(?:.*?-----END [A-Z ]*PRIVATE KEY-----|(?:\s*[A-Za-z0-9+/=]{40,})+)` +
	`|hooks\.slack\.com/services/[A-Za-z0-9/_-]+|api\.telegram\.org/bot[0-9]+:[A-Za-z0-9_-]+` +
	`|[A-Za-z0-9_.-]{15,}`)

// fromAgent cleans the texts an agent wrote before they are kept. What the
// user writes stays as it is.
//
// Keys go. redact knows their forms, but it also goes by the words around a
// value: it would take "token: see the wiki" and "basic authentication" for
// secrets. So it sees only the parts that can be a key, each by itself.
func (by Actor) fromAgent(texts ...*string) {
	if by.Kind != Agent {
		return
	}
	for _, text := range texts {
		*text = keyForms.ReplaceAllStringFunc(visible(*text), redact.Secrets)
	}
}

// visible leaves out characters nobody sees: a person would decide on
// something else than the next model reads. The two joiners stay, which
// emoji and some scripts are written with.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d' {
			return -1
		}
		return r
	}, s)
}
