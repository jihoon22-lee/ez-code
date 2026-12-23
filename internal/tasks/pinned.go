package tasks

import (
	"context"
	"fmt"
	"strings"
)

// maxPinned is what the pinned notes may take of a message, in bytes.
const maxPinned = 16 << 10

// PinnedNotes is what a session is told of the notes the user pinned.
type PinnedNotes struct {
	Count int
	Text  string // "" when none is pinned
}

// Pinned returns the pinned notes of a place as one text. The oldest comes
// first, so that the text stays the same until one of them changes. A note
// there is no room for is named with its ID instead of cut in the middle: half
// a rule can say the opposite of the whole one.
func (s *Store) Pinned(ctx context.Context, place string) (PinnedNotes, error) {
	var out PinnedNotes
	var b strings.Builder
	err := s.read(ctx, place, func(v view) error {
		return v.each(func(scan func(...any) error) error {
			var id, title, body string
			if err := scan(&id, &title, &body); err != nil {
				return err
			}
			out.Count++
			body = trimLines(body)
			if b.Len()+len(title)+len(body) > maxPinned {
				body = fmt.Sprintf("(길어서 옮기지 않았습니다. `ez_notes`로 메모 %s을 읽어 주세요.)", id)
			}
			fmt.Fprintf(&b, "\n\n## %s\n\n%s", title, body)
			return nil
		}, "SELECT id,title,body FROM notes WHERE place=? AND pinned ORDER BY created, id", v.place)
	})
	if err == nil && out.Count > 0 {
		out.Text = "# 이 프로젝트에서 늘 지킬 것\n\n사용자가 고정한 메모입니다. 이 대화에서 하는 모든 일에 적용해 주세요." + b.String() + "\n"
	}
	return out, err
}
