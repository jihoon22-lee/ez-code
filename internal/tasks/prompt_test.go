package tasks

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPrompt(t *testing.T) {
	task := Task{Row: Row{Number: 12, Title: "로그인 고치기", Links: []Link{
		{Kind: LinkSession, Target: "codex~s1", Label: "다른 세션"}, {Kind: LinkIssue, Target: "owner/name#3", Label: "로그인이 안 된다"},
		{Kind: LinkPR, Target: "owner/name#4", Label: "owner/name#4"}, {Kind: LinkNote, Target: "nte_1", Label: "시험 돌리는 법"},
		{Kind: LinkWorkspace, Target: "/home/me/project"},
	}}, Body: "\n빈 암호로 **로그인**된다.\n", Criteria: []Criterion{{ID: "c1", Text: "시험이 통과한다"}, {ID: "c3", Text: "빈 암호를 거절한다", Met: true}}}
	for _, test := range []struct {
		task  Task
		extra string
		tools bool
		want  string
	}{
		{task, " 서버부터 봐 주세요.\r\n", true, `# 작업 #12: 로그인 고치기

빈 암호로 **로그인**된다.

## 완료 조건

- [ ] c1: 시험이 통과한다
- [x] c3: 빈 암호를 거절한다

## 함께 볼 것

- 이슈 owner/name#3
- PR owner/name#4
- 메모 시험 돌리는 법 (` + "`ez_notes`" + `로 읽기, ID nte_1)

## 이번에 덧붙이는 말

 서버부터 봐 주세요.

## 진행 방법

- 조건을 만족할 때마다 ` + "`ez_task_update`" + `로 작업 12의 그 조건에 근거를 적어 표시해 주세요.
- 결정이 필요하거나 막히면 이 대화에서 물어봐 주세요.
- 모두 끝나면 상태를 ` + "`review`" + `로 바꿔 주세요. 완료 처리는 제가 확인하고 합니다.
- 이 작업 밖의 할 일을 찾으면 하지 말고 ` + "`ez_task_propose`" + `로 제안해 주세요.
- 이 도구들이 보이지 않으면 같은 내용을 답의 마지막에 적어 주세요.`},
		{Task{Row: Row{Number: 1, Title: "글"}}, "", true, `# 작업 #1: 글

## 진행 방법

- 결정이 필요하거나 막히면 이 대화에서 물어봐 주세요.
- 끝나면 ` + "`ez_task_update`" + `로 작업 1에 결과를 댓글로 남기고 상태를 ` + "`review`" + `로 바꿔 주세요. 완료 처리는 제가 확인하고 합니다.
- 이 작업 밖의 할 일을 찾으면 하지 말고 ` + "`ez_task_propose`" + `로 제안해 주세요.
- 이 도구들이 보이지 않으면 같은 내용을 답의 마지막에 적어 주세요.`},
		{Task{Row: Row{Number: 1, Title: "문서"}}, "", false, `# 작업 #1: 문서

## 진행 방법

- 결정이 필요하거나 막히면 이 대화에서 물어봐 주세요.
- 끝나면 무엇을 했고 어떻게 확인했는지 답의 마지막에 적어 주세요.
- 이 작업 밖의 할 일을 찾으면 하지 말고 답에 적어 주세요.`},
	} {
		got, err := test.task.Prompt(test.extra, test.tools)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, test.task.Title, got, test.want)
	}
	// A session without the tools is told of none.
	for _, task := range []Task{task, {Row: Row{Number: 1, Title: "문서"}, Body: strings.Repeat("가", maxBody/3)}} {
		if got, err := task.Prompt("", false); err != nil || strings.Contains(got, "ez_") {
			t.Errorf("%v: %.300s", err, got)
		}
	}
}

func TestPromptFits(t *testing.T) {
	long := Task{Row: Row{Number: 2, Title: strings.Repeat("제", maxTitle)}, Body: strings.Repeat("가", maxBody/3), Criteria: []Criterion{{ID: "c1", Text: "된다"}}}
	for _, tools := range []bool{true, false} {
		for shift := range 3 { // the cut falls on each byte of a character
			got, err := long.Prompt(strings.Repeat("x", shift), tools)
			if err != nil || len(got) > MaxPrompt || len(got) < MaxPrompt-8 || !utf8.ValidString(got) || !strings.Contains(got, "여기까지만 옮겼습니다") || !strings.Contains(got, "- [ ] c1: 된다") {
				t.Errorf("%d bytes, %v", len(got), err)
			}
		}
	}
	for range maxCriteria {
		long.Criteria = append(long.Criteria, Criterion{ID: "c9", Text: strings.Repeat("조", maxCriterion)})
	}
	for _, body := range []string{"", "본문"} {
		long.Body = body
		_, err := long.Prompt(strings.Repeat("말", 1500), true)
		refused(t, err, Limit, "Shorten the criteria or what is added.")
	}
}
