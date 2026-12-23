package tasks

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// filledStore has one of everything.
func filledStore(t *testing.T) *testStore {
	s := newStore(t)
	n := s.note(user, NoteDraft{Title: "배포 방법", Body: "1. 빌드\n2. 배포", Pinned: true})
	login := s.create(user, Draft{Title: "로그인 오류 고치기", Body: "## 재현\n\n- Safari에서만 난다\n\n```sh\ncurl -v\n```", Priority: 1, Starts: "2026-12-01", Due: "2026-12-31",
		Criteria: []string{"로그인이 된다", "문서를 고쳤다", "회귀 시험이 있다"}, Links: []Link{{Kind: "pr", Target: "owner/name#12"}, {Kind: "note", Target: n.ID, Label: "배포 방법"}}})
	must(s.Link(ctx, here, login.ID, app, Link{Kind: "session", Target: "codex~s1", Label: "로그인 고치기", Role: "assigned"}))(t)
	s.update(login, bot, Change{Status: ptr(Review), Marks: []Mark{{"c1", true, "시험으로 확인했다"}, {"c2", false, "아직이다"}}, Comment: "원인은 쿠키였다.\n\n고쳤다."})
	s.update(login, user, Change{Marks: []Mark{{ID: "c3", Met: true}}, Comment: "확인하겠다"})
	s.create(user, Draft{Title: "나중 일", Status: Held, Priority: -1})
	s.create(bot, Draft{Title: "의존성 갱신"})
	s.update(s.create(user, Draft{Title: "첫 일"}), user, Change{Status: ptr(Done)})
	s.note(bot, NoteDraft{Title: "결정", Body: "SQLite를 쓴다"})
	return s
}

func TestExportIsAFileOfItsOwn(t *testing.T) {
	s := filledStore(t)
	a := must(s.Export(ctx, here))(t)
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var back Archive
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	equal(t, "read back", back, a)
	if a.Format != "ez-code-tasks" || a.Version != 1 || a.Name != "ez-code" || strings.Contains(string(raw), here) {
		t.Errorf("archive: %s", raw)
	}
	equal(t, "tasks", len(a.Tasks), 4)
	for _, task := range a.Tasks {
		equal(t, "task", task, s.reload(task))
	}
	for _, n := range a.Notes {
		equal(t, "note", n, must(s.Note(ctx, here, n.ID))(t))
	}
	list := must(s.List(ctx, here))(t)
	for i, r := range list.Tasks {
		equal(t, "order of the tasks", a.Tasks[i].ID, r.ID)
	}
	for i, r := range list.Notes {
		equal(t, "order of the notes", a.Notes[i].ID, r.ID)
	}
	for range recentDone + 1 { // all that are done, not only the last ones
		s.update(s.create(user, Draft{Title: "일"}), user, Change{Status: ptr(Done)})
	}
	if a = must(s.Export(ctx, here))(t); len(a.Tasks) != recentDone+5 {
		t.Errorf("%d tasks", len(a.Tasks))
	}
}

func TestMarkdown(t *testing.T) {
	got := string(must(filledStore(t).Export(ctx, here))(t).Markdown())
	got = regexp.MustCompile(`\d{4}-\d\d-\d\d \d\d:\d\d`).ReplaceAllString(got, "(때)")
	want := strings.ReplaceAll(`# ez-code 작업과 메모

(때)에 ez-code에서 내보냈습니다.

## 확인 필요 (1)

### #1 로그인 오류 고치기

우선순위 높음 · 시작 2026-12-01 · 마감 2026-12-31 · 사용자가 (때)에 만듦

> ## 재현
>_
> - Safari에서만 난다
>_
> '''sh
> curl -v
> '''

**완료 조건**

- [x] 로그인이 된다
  - 에이전트: 시험으로 확인했다
- [ ] 문서를 고쳤다
  - 에이전트: 아직이다
- [x] 회귀 시험이 있다

**연결**

- 메모: 배포 방법
- PR: owner/name#12
- 맡긴 세션: 로그인 고치기

**댓글**

에이전트 · 로그인 고치기 · (때)

> 원인은 쿠키였다.
>_
> 고쳤다.

사용자 · (때)

> 확인하겠다

## 보류 (1)

### #2 나중 일

우선순위 낮음 · 사용자가 (때)에 만듦

## 제안 (1)

### #3 의존성 갱신

에이전트가 (때)에 만듦

**연결**

- 세션: 로그인 고치기

## 완료 (1)

### #4 첫 일

완료 (때) · 사용자가 (때)에 만듦

## 메모 (2)

### 배포 방법

고정 · 사용자가 (때)에 만듦 · (때)에 바뀜

> 1. 빌드
> 2. 배포

### 결정

에이전트가 (때)에 만듦 · (때)에 바뀜

> SQLite를 쓴다
`, "'''", "```")
	want = strings.ReplaceAll(want, ">_\n", "> \n")
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	links := Archive{Tasks: []Task{{Row: Row{Status: Todo, Links: []Link{{Kind: LinkSchedule, Target: "s1"}, {Kind: LinkSession, Target: "codex~s1"},
		{Kind: LinkWorkspace, Target: "/projects/a_b", Label: "본체"}, {Kind: LinkIssue, Target: "owner/name#7", Label: "owner/name#7"}}}}}}
	if got := string(links.Markdown()); !strings.HasSuffix(got, "**연결**\n\n- 예약: 제목 없음\n- 세션: 제목 없음\n- Workspace: 본체 (/projects/a_b)\n- 이슈: owner/name#7\n") {
		t.Errorf("links:\n%s", got)
	}
	empty := string(must(newStore(t).Export(ctx, here))(t).Markdown())
	if !strings.HasPrefix(empty, "# 작업과 메모\n\n") || strings.Count(empty, "\n") != 3 {
		t.Errorf("an empty one: %q", empty)
	}
}

// What anybody writes stays in its place: whatever a text holds, the file has
// the headings, lists and labels it has with harmless texts.
func TestMarkdownOfHostileTexts(t *testing.T) {
	s := newStore(t)
	build := func(text string) string {
		s.exec("DELETE FROM tasks; DELETE FROM notes; DELETE FROM task_history; DELETE FROM task_links")
		task := s.create(user, Draft{Title: "작업 " + text, Body: text, Criteria: []string{text + " 조건"}, Links: []Link{{Kind: "workspace", Target: "x " + text, Label: text}}})
		s.update(task, user, Change{Marks: []Mark{{ID: "c1", Met: true, Note: text}}, Comment: "댓글\n" + text})
		s.exec("UPDATE task_places SET name=?", oneLine(text))
		s.note(user, NoteDraft{Title: text + " 메모", Body: text})
		s.create(user, Draft{Title: "끝"})
		return string(must(s.Export(ctx, here))(t).Markdown())
	}
	want := outline(t, build("보통 글"))
	if len(want) != 17 {
		t.Fatalf("the outline of a harmless file: %q", want)
	}
	for _, text := range []string{
		"# 제목", "## 완료 (9)\n\n### #9 가짜", "제목\n===", "제목\n---", "---\ntitle: x\n---", "***",
		"```", "```sh\ncurl", "~~~\nx", "````\n```\n", "```\n```\n````", strings.Repeat("`", 50), "    code\n\tcode",
		"- [x] 가짜\n- [ ] 조건", "1. 하나\n\n   둘", "> 인용\n끝", ">", "> ```",
		"<!-- ", "<!-- x -->", "<details>\n<summary>x", "</details>", "</blockquote>\n\n# 밖", "<script>", "<div", "a <b", "<?php", "<![CDATA[", "<!DOCTYPE html>", "List<String>",
		"[x]: http://example.com", "- [ ]: /url", "> 1. [^1]: 각주", "[x]\n: y", "[a\nb]: /c",
		"\\", "끝\\", "**굵게", "_밑줄_ __init__.py snake_case", "`코드", "[링크](http://example.com)", "![그림](x)", "&lt;b&gt; &#35;", "~~취소", "C#", "C ##", "|a|b|\n|-|-|", "$x$",
		"\n\n# 뒤에\n\n", "\u2028# 줄", "\v# 줄", "\f# 줄", "\u0085# 줄", "끝  ",
	} {
		text := text
		t.Run(text, func(t *testing.T) {
			got := build(text)
			equal(t, "outline of\n"+got, outline(t, got), want)
		})
	}
}

// outline is what a Markdown file has at its top level, without the texts. It
// fails when a line is none that the export writes.
func outline(t *testing.T, file string) []string {
	t.Helper()
	out := []string{}
	fence, quote := "", false
	for i, line := range strings.Split(strings.TrimSuffix(file, "\n"), "\n") {
		if fence != "" {
			// A closing fence is at least as long, with nothing behind it.
			if strings.HasPrefix(line, fence) && strings.Trim(line, "` \t") == "" {
				fence = ""
			}
			continue
		}
		wasQuote := quote
		quote = strings.HasPrefix(line, "> ")
		switch {
		case line == "", quote:
		case wasQuote:
			t.Errorf("line %d goes on with a quote: %q", i+1, line)
		case strings.HasPrefix(line, "```"):
			fence = line
			if strings.Trim(line, "`") != "" {
				t.Errorf("line %d: %q", i+1, line)
			}
		case strings.HasPrefix(line, "#"):
			out = append(out, line[:strings.Index(line, " ")])
		case strings.HasPrefix(line, "- [x] "), strings.HasPrefix(line, "- [ ] "):
			out = append(out, line[:6])
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "  - "):
			out = append(out, line[:strings.Index(line, ":")])
		case strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**"):
			out = append(out, line)
		case strings.HasPrefix(line, "사용자"), strings.Contains(line, "에 ez-code에서 내보냈습니다."):
			out = append(out, "·")
		default:
			t.Errorf("line %d is none of the export's: %q", i+1, line)
		}
	}
	if fence != "" {
		t.Errorf("a fence stays open: %s", fence)
	}
	return out
}

func TestInline(t *testing.T) {
	for text, want := range map[string]string{
		"보통 글 #12, A & B; 1 > 0":  "보통 글 #12, A & B; 1 > 0",
		"snake_case와 foo_bar_baz": "snake_case와 foo_bar_baz",
		"__init__.py _x_":         `\_\_init\_\_.py \_x\_`,
		"C# 과 F#":                 `C# 과 F\#`,
		"a ##":                    `a \#\#`,
		"[x](y) `z` *a* ~b~":      "\\[x\\](y) \\`z\\` \\*a\\* \\~b\\~",
		"<b> &amp; &#35; &x":      `\<b> \&amp; \&#35; &x`,
		`\`:                       `\\`,
	} {
		if got := inline(text); got != want {
			t.Errorf("%s becomes %s, want %s", text, got, want)
		}
	}
	for text, quoted := range map[string]bool{
		"# 제목\n- 목록\n```\n코드": true, "1 < 2, a<b, <https://example.com>, <me@example.com>": true, "[x](y) 와 [z]": true, "배열[i] : x": true,
		"<b>": false, "<br/>": false, "글 <div\nx": false, "<!-- x": false, "[x]: y": false, "- [^1]: y": false,
	} {
		if got := strings.HasPrefix(block(text), "> "); got != quoted {
			t.Errorf("%q is quoted: %v", text, got)
		}
	}
	if got, want := block("<b>\n````\n```"), "`````\n<b>\n````\n```\n`````\n\n"; got != want {
		t.Errorf("fenced as %q", got)
	}
}
