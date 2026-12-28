package tasks

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ez-code/internal/githubhost"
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

// repoItem is an issue or a pull request on GitHub, owner/name#12. It becomes
// part of an address, so that no name is . or .. in it.
var repoItem = regexp.MustCompile(`^[\w-][\w.-]*/[.]*[\w-][\w.-]*#[1-9][0-9]{0,9}$`)

func validRepoItem(target string) bool {
	host, item := githubhost.Split(target)
	domain, err := githubhost.Domain(host)
	return err == nil && host == domain && repoItem.MatchString(item)
}

// check cleans a link. Its label is what somebody else called the target, so
// that one that is too long is cut and not refused.
func (l Link) check() (Link, error) {
	switch {
	case !slices.Contains(linkKinds, l.Kind) || l.Role != "" && l.Role != Assigned:
		return Link{}, refuse(Invalid, "연결의 종류가 올바르지 않습니다.", "Link a session, workspace, issue, pr, schedule or note.")
	case l.Target == "" || len(l.Target) > maxTarget || !utf8.ValidString(l.Target) || strings.ContainsRune(l.Target, 0):
		return Link{}, refuse(Invalid, "연결할 대상이 올바르지 않습니다.", "Name the target of the link in 1 to 1,024 bytes.")
	case (l.Kind == LinkIssue || l.Kind == LinkPR) && !validRepoItem(l.Target):
		return Link{}, refuse(Invalid, "이슈와 PR은 owner/name#12 또는 도메인/owner/name#12처럼 적어야 합니다.", "Write an issue or a pull request as [host/]owner/name#12.")
	}
	l.Label = clip(oneLine(l.Label), maxLabel)
	return l, nil
}

// fromAgent cleans the texts an agent wrote before they are kept. What the
// user writes stays as it is.
//
// What nobody sees goes first and the secrets after it. The other way round a
// key with such a character in it would pass and then be whole: nothing that
// is done to the text later takes a character out of its middle.
func (by Actor) fromAgent(texts ...*string) {
	if by.Kind != Agent {
		return
	}
	for _, text := range texts {
		*text = Cleaned(*text)
	}
}

// Cleaned is a text as the store keeps it when an agent wrote it.
func Cleaned(text string) string { return redact.Prose(visible(lines(text))) }

// visible leaves out what nobody sees: control characters and those that are
// drawn as nothing. A person would decide on something else than the next model
// reads. What emoji and some scripts are written with stays where it does
// something: one sign that says how to draw the symbol before it, and one
// joiner between two characters. In an English or Korean word a joiner does
// nothing but hide the word from redact.
func visible(s string) string {
	var out strings.Builder
	last := ' '                    // the one that was kept last
	text := append([]rune(s), ' ') // so that something stands behind each
	for i, r := range text[:len(text)-1] {
		next, keep := text[i+1], !hidden(r)
		switch r {
		case '\ufe0e', '\ufe0f': // five emoji are no symbols to Unicode, and a digit is one only in a keycap
			keep = last > unicode.MaxASCII && unicode.Is(unicode.S, last) || strings.ContainsRune("‼⁉ℹ〰〽", last) ||
				strings.ContainsRune("0123456789#*", last) && next == '\u20e3'
		case '\u200c', '\u200d':
			keep = !unicode.IsSpace(last) && !unicode.IsSpace(next) && !hidden(next) && (joined(last) || joined(next))
		}
		if keep {
			out.WriteRune(r)
			last = r
		}
	}
	return out.String()
}

func hidden(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t' ||
		unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

func joined(r rune) bool { return r > unicode.MaxASCII && !unicode.Is(unicode.Hangul, r) }
