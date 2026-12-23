package ade

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"ez-code/internal/tasks"
)

// The session is told the pinned notes with its first message, when they
// changed, and after its conversation was cut down to a summary.
func TestPinnedNotesGoWithAMessage(t *testing.T) {
	f := newAssignFixture(t)
	key := f.chat.Key
	place, err := f.s.tasks.place(t.Context(), "home")
	if err != nil {
		t.Fatal(err)
	}
	me := tasks.Actor{Kind: tasks.User}
	turn := 0
	// told sends a message and returns the notes that went with it.
	told := func(row Session, files ...promptAttachment) string {
		t.Helper()
		turn++
		rec, err := f.s.submitIdentifiedPrompt(t.Context(), f.p.inWorkspace("home", f.home.Workspaces[0]), row, managedRequestID(turn), "계속해 주세요", files...)
		if err != nil || rec.Status != "accepted" {
			t.Fatal(rec, err)
		}
		f.s.mu.Lock()
		delete(f.s.submitting, key) // the turn ended
		f.s.mu.Unlock()
		f.native.mu.Lock()
		defer f.native.mu.Unlock()
		sent := rows(f.native.stored[rec.Message]["files"])
		if len(sent) == len(files) {
			return ""
		}
		file := object(sent[len(sent)-1])
		_, data, _ := parseDataURI(str(file["uri"]))
		text, err := base64.StdEncoding.DecodeString(data)
		if err != nil || file["name"] != pinnedNotesFile || len(sent) != len(files)+1 {
			t.Fatal(sent, err)
		}
		return string(text)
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
	time.Sleep(2 * time.Millisecond)
	f.s.mu.Lock()
	r := f.s.progressOf(f.chat, 1)
	r.tracker.Apply("session.compaction.ended", obj{"reason": "auto"}, time.Now().UnixMilli())
	kept := r.tracker.Save()
	r.tracker.Restore(kept) // the Daemon was started again meanwhile
	f.s.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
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
		if notes, _, err := f.s.pinnedNotes(t.Context(), row); notes != nil || err != nil {
			t.Errorf("%s is told %v, %v", what, notes, err)
		}
	}
}
