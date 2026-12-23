package tasks

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxPrompt is what a message to a session may hold.
const MaxPrompt = 48000 // bytes

// Prompt is the message a task is given to a session with. It stands in the
// conversation as the user's, so it is written as they would write it. extra
// is what the user adds this time. tools says whether the session can report
// through the tools: without them it says in its answer what they would tell.
func (t Task) Prompt(extra string, tools bool) (string, error) {
	var b strings.Builder
	if len(t.Criteria) > 0 {
		b.WriteString("\n\n## 완료 조건\n")
	}
	for _, c := range t.Criteria {
		box := " "
		if c.Met {
			box = "x"
		}
		fmt.Fprintf(&b, "\n- [%s] %s: %s", box, c.ID, c.Text)
	}
	head := false
	for _, l := range t.Links {
		line := l.oneToSee(tools)
		if line == "" {
			continue
		}
		if !head {
			b.WriteString("\n\n## 함께 볼 것\n")
			head = true
		}
		b.WriteString("\n- " + line)
	}
	if extra = trimLines(lines(extra)); extra != "" {
		b.WriteString("\n\n## 이번에 덧붙이는 말\n\n" + extra)
	}
	b.WriteString("\n\n## 진행 방법\n")
	for _, line := range t.howTo(tools) {
		b.WriteString("\n- " + line)
	}
	title, body, rest := fmt.Sprintf("# 작업 #%d: %s", t.Number, t.Title), trimLines(t.Body), b.String()
	if len(title)+len(rest) > MaxPrompt {
		return "", tooLong()
	}
	if body == "" {
		return title + rest, nil
	}
	const cut = "\n\n(본문이 길어 여기까지만 옮겼습니다.)"
	const more = "\n\n(본문이 길어 여기까지만 옮겼습니다. 나머지는 `ez_tasks`로 읽어 주세요.)"
	room := MaxPrompt - len(title) - len(rest) - len("\n\n")
	if len(body) > room {
		end := cut
		if tools {
			end = more
		}
		room -= len(end)
		if room < 0 {
			return "", tooLong()
		}
		for room > 0 && !utf8.RuneStart(body[room]) {
			room--
		}
		body = strings.TrimSpace(body[:room]) + end
	}
	return title + "\n\n" + body + rest, nil
}

func tooLong() error {
	return refuse(Limit, "완료 조건과 덧붙인 말이 길어 한 번에 보낼 수 없습니다.", "Shorten the criteria or what is added.")
}

func (t Task) howTo(tools bool) []string {
	const ask = "결정이 필요하거나 막히면 이 대화에서 물어봐 주세요."
	// A session can be older than the tools: it keeps those it began with.
	const without = "이 도구들이 보이지 않으면 같은 내용을 답의 마지막에 적어 주세요."
	switch {
	case tools && len(t.Criteria) > 0:
		return []string{
			fmt.Sprintf("조건을 만족할 때마다 `ez_task_update`로 작업 %d의 그 조건에 근거를 적어 표시해 주세요.", t.Number),
			ask,
			"모두 끝나면 상태를 `review`로 바꿔 주세요. 완료 처리는 제가 확인하고 합니다.",
			"이 작업 밖의 할 일을 찾으면 하지 말고 `ez_task_propose`로 제안해 주세요.",
			without,
		}
	case tools:
		return []string{
			ask,
			fmt.Sprintf("끝나면 `ez_task_update`로 작업 %d에 결과를 댓글로 남기고 상태를 `review`로 바꿔 주세요. 완료 처리는 제가 확인하고 합니다.", t.Number),
			"이 작업 밖의 할 일을 찾으면 하지 말고 `ez_task_propose`로 제안해 주세요.",
			without,
		}
	case len(t.Criteria) > 0:
		return []string{ask, "끝나면 조건마다 만족했는지와 그 근거를 답의 마지막에 적어 주세요.", "이 작업 밖의 할 일을 찾으면 하지 말고 답에 적어 주세요."}
	}
	return []string{ask, "끝나면 무엇을 했고 어떻게 확인했는지 답의 마지막에 적어 주세요.", "이 작업 밖의 할 일을 찾으면 하지 말고 답에 적어 주세요."}
}

// oneToSee names what a link leads to, when that is of use for the work. The
// title of an issue or a pull request stays out: whoever opened it wrote it,
// and here it would read as the user's words.
func (l Link) oneToSee(tools bool) string {
	switch l.Kind {
	case LinkIssue:
		return "이슈 " + l.Target
	case LinkPR:
		return "PR " + l.Target
	case LinkNote:
		if tools {
			return strings.TrimSpace("메모 "+l.Label) + " (`ez_notes`로 읽기, ID " + l.Target + ")"
		}
	}
	return ""
}
