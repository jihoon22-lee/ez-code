package tasks

import (
	"strings"
	"testing"
)

func TestPinned(t *testing.T) {
	s := newStore(t)
	equal(t, "none", must(s.Pinned(ctx, here))(t), PinnedNotes{})
	s.note(user, NoteDraft{Title: "고정하지 않음", Body: "빠진다"})
	first := s.note(user, NoteDraft{Title: "실행 방법", Body: "`make test`로 확인한다.\n", Pinned: true})
	s.note(user, NoteDraft{Title: "긴 규칙", Body: strings.Repeat("가", maxPinned/3), Pinned: true})
	s.note(user, NoteDraft{Title: "말투", Body: "존댓말로 쓴다.", Pinned: true})

	got := must(s.Pinned(ctx, here))(t)
	const head = "# 이 프로젝트에서 늘 지킬 것\n\n사용자가 고정한 메모입니다. 이 대화에서 하는 모든 일에 적용해 주세요."
	if got.Count != 3 || !strings.HasPrefix(got.Text, head+"\n\n## 실행 방법\n\n`make test`로 확인한다.\n\n## 긴 규칙\n\n(길어서 옮기지 않았습니다.") ||
		!strings.HasSuffix(got.Text, "\n\n## 말투\n\n존댓말로 쓴다.\n") || strings.Contains(got.Text, "빠진다") || len(got.Text) > maxPinned {
		t.Errorf("%d notes, %d bytes:\n%.600s", got.Count, len(got.Text), got.Text)
	}
	// A change that is not one of the text leaves it as it was.
	must(s.UpdateNote(ctx, here, first.ID, user, 0, NoteChange{Pinned: ptr(false)}))(t)
	must(s.UpdateNote(ctx, here, first.ID, user, 0, NoteChange{Pinned: ptr(true)}))(t)
	equal(t, "pinned again", must(s.Pinned(ctx, here))(t), got)
}
