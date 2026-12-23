package ade

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"ez-code/internal/tasks"
)

// briefed sends a message with files of the user's and returns what else went
// with it, by name.
func (f *assignFixture) briefed(t *testing.T, row Session, files ...promptAttachment) map[string]string {
	t.Helper()
	rec, err := f.s.submitIdentifiedPrompt(t.Context(), f.p.inWorkspace("home", f.home.Workspaces[0]), row, token()[:32], "계속해 주세요", files...)
	if err != nil || rec.Status != "accepted" {
		t.Fatal(rec, err)
	}
	f.s.mu.Lock()
	delete(f.s.submitting, row.Key) // the turn ended
	f.s.mu.Unlock()
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	out := map[string]string{}
	for _, sent := range rows(f.native.stored[rec.Message]["files"])[len(files):] {
		file := object(sent)
		_, data, _ := parseDataURI(str(file["uri"]))
		text, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			t.Fatal(err)
		}
		out[str(file["name"])] = string(text)
	}
	return out
}

// compacts has the conversation cut down to a summary, and the Daemon started
// again after that.
func (f *assignFixture) compacts() {
	time.Sleep(2 * time.Millisecond)
	f.s.mu.Lock()
	r := f.s.progressOf(f.chat, 1)
	r.tracker.Apply("session.compaction.ended", obj{"reason": "auto"}, time.Now().UnixMilli())
	r.tracker.Restore(r.tracker.Save())
	f.s.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
}

// The session is told the pinned notes with its first message, when they
// changed, and after its conversation was cut down to a summary.
func TestPinnedNotesGoWithAMessage(t *testing.T) {
	f := newAssignFixture(t)
	place, err := f.s.tasks.place(t.Context(), "home")
	if err != nil {
		t.Fatal(err)
	}
	me := tasks.Actor{Kind: tasks.User}
	// told sends a message and returns the notes that went with it.
	told := func(row Session, files ...promptAttachment) string {
		t.Helper()
		got := f.briefed(t, row, files...)
		if _, ok := got[pinnedNotesFile]; len(got) > 1 || len(got) == 1 && !ok {
			t.Fatal(got)
		}
		return got[pinnedNotesFile]
	}
	if got := told(f.chat); got != "" {
		t.Errorf("without a pinned note: %s", got)
	}
	note, err := f.s.tasks.store.CreateNote(t.Context(), place, "home", me, tasks.NoteDraft{Title: "말투", Body: "존댓말로 쓴다.", Pinned: true})
	if err != nil {
		t.Fatal(err)
	}
	mine := promptAttachment{Name: "a.txt", Mime: "text/plain", Data: "YQ=="}
	if got := told(f.chat, mine); !strings.Contains(got, "존댓말로 쓴다.") {
		t.Errorf("the first message after the note was pinned has %q", got)
	}
	if got := told(f.chat); got != "" {
		t.Errorf("told twice: %s", got)
	}
	text := "반말로 쓴다."
	if _, err = f.s.tasks.store.UpdateNote(t.Context(), place, note.ID, me, 0, tasks.NoteChange{Body: &text}); err != nil {
		t.Fatal(err)
	}
	if got := told(f.chat); !strings.Contains(got, text) {
		t.Errorf("after the note was changed: %q", got)
	}
	f.compacts()
	if got := told(f.chat); !strings.Contains(got, text) {
		t.Errorf("after a compaction: %q", got)
	}
	if got := told(f.chat); got != "" {
		t.Errorf("told twice after a compaction: %s", got)
	}

	agent := f.chat
	agent.ParentNative = "ses_parent"
	review := f.chat
	review.ReadOnlyReview = true
	if _, err = f.db.Exec("DELETE FROM note_deliveries"); err != nil {
		t.Fatal(err)
	}
	for what, row := range map[string]Session{"an agent of another session": agent, "a read-only review": review} {
		if files, _, err := f.s.briefing(t.Context(), row); files != nil || err != nil {
			t.Errorf("%s is told %v, %v", what, files, err)
		}
	}
}
