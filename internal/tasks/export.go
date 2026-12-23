package tasks

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Archive is all that a place holds, as the file a user takes away. It names
// the Project and not the place, which says nothing elsewhere.
type Archive struct {
	Format   string `json:"format"` // ez-code-tasks
	Version  int    `json:"version"`
	Name     string `json:"name"` // of the Project when something was last created
	Exported int64  `json:"exported"`
	Tasks    []Task `json:"tasks"` // in the order of a List, with all that are done
	Notes    []Note `json:"notes"`
}

// Export reads everything a place holds, with the history.
func (s *Store) Export(ctx context.Context, place string) (Archive, error) {
	a := Archive{Format: "ez-code-tasks", Version: 1, Exported: s.now().UnixMilli(), Tasks: []Task{}, Notes: []Note{}}
	err := s.read(ctx, place, func(v view) error {
		if err := v.each(func(scan func(...any) error) error { return scan(&a.Name) },
			"SELECT name FROM task_places WHERE place=?", place); err != nil {
			return err
		}
		var ids []string
		for _, condition := range []string{openTasks, "status='done' ORDER BY closed DESC"} {
			if err := v.each(func(scan func(...any) error) error {
				var t Task
				row, list, err := scanRow(scan, &t.Body)
				t.Row, t.Criteria = row, list.Items
				a.Tasks, ids = append(a.Tasks, t), append(ids, t.ID)
				return err
			}, "SELECT "+rowColumns+",body FROM tasks WHERE place=? AND "+condition, place); err != nil {
				return err
			}
		}
		if err := v.each(func(scan func(...any) error) error {
			var n Note
			row, err := scanNote(scan, &n.Body)
			n.NoteRow = row
			a.Notes, ids = append(a.Notes, n), append(ids, n.ID)
			return err
		}, "SELECT "+noteColumns+",body FROM notes WHERE place=? ORDER BY pinned DESC, updated DESC, id", place); err != nil {
			return err
		}
		links, err := v.links(ids...)
		if err != nil {
			return err
		}
		history, err := v.history(ids...)
		for i := range a.Tasks {
			t := &a.Tasks[i]
			t.Links, t.History = orNone(links[t.ID]), orNone(history[t.ID])
		}
		for i := range a.Notes {
			n := &a.Notes[i]
			n.Links, n.History = orNone(links[n.ID]), orNone(history[n.ID])
		}
		return err
	})
	return a, err
}

// Markdown is the archive for a person to read. Of the history it has the
// comments; all of it is in the JSON.
func (a Archive) Markdown() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# %s\n\n%s에 ez-code에서 내보냈습니다.\n\n", strings.TrimSpace(inline(a.Name)+" 작업과 메모"), minute(a.Exported))
	for _, group := range []struct{ status, name string }{
		{Review, "확인 필요"}, {Doing, "진행 중"}, {Todo, "할 일"}, {Held, "보류"}, {Proposed, "제안"}, {Done, "완료"},
	} {
		list := slices.DeleteFunc(slices.Clone(a.Tasks), func(t Task) bool { return t.Status != group.status })
		if len(list) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s (%d)\n\n", group.name, len(list))
		for _, t := range list {
			t.markdown(&b)
		}
	}
	if len(a.Notes) > 0 {
		fmt.Fprintf(&b, "## 메모 (%d)\n\n", len(a.Notes))
	}
	for _, n := range a.Notes {
		n.markdown(&b)
	}
	return append(bytes.TrimRight(b.Bytes(), "\n"), '\n')
}

func (t Task) markdown(b *bytes.Buffer) {
	fmt.Fprintf(b, "### #%d %s\n\n", t.Number, inline(t.Title))
	about(b, map[int]string{1: "우선순위 높음", -1: "우선순위 낮음"}[t.Priority], when("시작 ", t.Starts, ""), when("마감 ", t.Due, ""),
		when("완료 ", minute(t.Closed), ""), when(person(t.Author)+"가 ", minute(t.Created), "에 만듦"))
	b.WriteString(block(t.Body))
	if len(t.Criteria) > 0 {
		b.WriteString("**완료 조건**\n\n")
	}
	for _, c := range t.Criteria {
		box := " "
		if c.Met {
			box = "x"
		}
		fmt.Fprintf(b, "- [%s] %s\n", box, inline(c.Text))
		if c.Note != "" {
			fmt.Fprintf(b, "  - %s: %s\n", person(c.By), inline(c.Note))
		}
	}
	if len(t.Criteria) > 0 {
		b.WriteString("\n")
	}
	linksMarkdown(b, t.Links)
	comments := slices.DeleteFunc(slices.Clone(t.History), func(e Entry) bool { return e.Kind != "comment" })
	if len(comments) > 0 {
		b.WriteString("**댓글**\n\n")
	}
	for _, e := range comments {
		about(b, person(e.Actor), inline(e.Label), minute(e.At))
		b.WriteString(block(e.Text))
	}
}

func (n Note) markdown(b *bytes.Buffer) {
	fmt.Fprintf(b, "### %s\n\n", inline(n.Title))
	about(b, map[bool]string{true: "고정"}[n.Pinned], when(person(n.Author)+"가 ", minute(n.Created), "에 만듦"), when("", minute(n.Updated), "에 바뀜"))
	b.WriteString(block(n.Body))
	linksMarkdown(b, n.Links)
}

// linksMarkdown lists links by what a person knows them by. The key of a
// session or a schedule and the ID of a note are not that.
func linksMarkdown(b *bytes.Buffer, links []Link) {
	if len(links) == 0 {
		return
	}
	b.WriteString("**연결**\n\n")
	for _, l := range links {
		kind := map[string]string{LinkSession: "세션", LinkWorkspace: "Workspace", LinkIssue: "이슈", LinkPR: "PR", LinkSchedule: "예약", LinkNote: "메모"}[l.Kind]
		if l.Role == Assigned {
			kind = "맡긴 " + kind
		}
		name := l.Label
		switch l.Kind {
		case LinkWorkspace, LinkIssue, LinkPR:
			if name = oneLine(l.Target); l.Label != "" && l.Label != name {
				name = l.Label + " (" + name + ")"
			}
		}
		if name == "" {
			name = "제목 없음"
		}
		fmt.Fprintf(b, "- %s: %s\n", kind, inline(name))
	}
	b.WriteString("\n")
}

// about writes the line below a heading, of the facts there are.
func about(b *bytes.Buffer, facts ...string) {
	facts = slices.DeleteFunc(facts, func(s string) bool { return s == "" })
	b.WriteString(strings.Join(facts, " · ") + "\n\n")
}

func when(before, day, after string) string {
	if day == "" {
		return ""
	}
	return before + day + after
}

func person(kind string) string {
	if kind == Agent {
		return "에이전트"
	}
	return "사용자"
}

// minute is a time where ez-code runs, "" for none.
func minute(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

// beyond finds what in a Markdown text reaches further than the quote it
// stands in: HTML, where a "<!--" hides the rest of the file, and what a link
// or a footnote of the same name stands for anywhere.
var beyond = regexp.MustCompile(`(?m)<(?:[/!?]|[A-Za-z][A-Za-z0-9-]*(?:[\s/>]|$))|^[\s>*+\-0-9.)]*\[[^\]]+\]:`)

// block sets a text of the user or of an agent, which is Markdown itself, off
// from the rest of the file. In a quote it still reads as Markdown, and
// whatever begins there ends there: a heading, a list, a fence nobody closed.
// A text that reaches further is shown as it was written, in a fence that is
// longer than any in it.
func block(text string) string {
	if text == "" {
		return ""
	}
	if !beyond.MatchString(text) {
		return "> " + strings.ReplaceAll(text, "\n", "\n> ") + "\n\n"
	}
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + "\n" + text + "\n" + fence + "\n\n"
}

// signs finds what Markdown would not show as it is within a line.
var signs = regexp.MustCompile("[\\\\`*\\[\\]<~]|&#?[A-Za-z0-9]+;|\\b_+|_+\\b|#+$")

// inline makes a line show what it says.
func inline(s string) string {
	return signs.ReplaceAllStringFunc(s, func(sign string) string {
		if sign[0] == '&' {
			return `\` + sign
		}
		return `\` + strings.Join(strings.Split(sign, ""), `\`)
	})
}
