package ade

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// The files a message takes along that the user did not attach to it: the role
// the session was opened with and the pinned notes of its Project. The web
// shows files of these names as what they are.
const (
	roleFile        = "role-instructions.md"
	pinnedNotesFile = "project-notes.md"
)

// briefingNames is what an export calls them, as the web does (attachmentName).
var briefingNames = map[string]string{roleFile: "역할 지침", pinnedNotesFile: "고정 메모"}

// briefing returns what a session is to be told with the message that is about
// to go to it, and what to call once that has arrived. It is told with its first
// message, again when what it was told has changed, and again after its
// conversation was cut down to a summary, which may have left it out.
//
// Not told: a read-only review, which is given its diff and nothing else, and
// an agent another session sent out, whose words are that session's.
func (s *State) briefing(ctx context.Context, row Session) (files []promptAttachment, told func(), err error) {
	if row.ReadOnlyReview || row.ParentNative != "" {
		return nil, nil, nil
	}
	s.mu.Lock()
	var compacted int64
	if r := s.progress[row.Key]; r != nil {
		compacted = r.tracker.Compacted()
	}
	s.mu.Unlock()
	var sent []func(ctx context.Context, at int64)
	for _, part := range []func(context.Context, Session, int64) (string, string, func(context.Context, int64), error){s.roleOf, s.pinnedNotes} {
		name, text, arrived, err := part(ctx, row, compacted)
		if err != nil {
			return nil, nil, err
		}
		if text != "" {
			files = append(files, promptAttachment{Name: name, Mime: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte(text))})
			sent = append(sent, arrived)
		}
	}
	return files, func() {
		for _, arrived := range sent {
			// A row that is not written costs no more than telling it once more.
			arrived(context.WithoutCancel(ctx), time.Now().UnixMilli())
		}
	}, nil
}

// roleOf is the role a session has to be told, "" when it knows it or has none.
func (s *State) roleOf(ctx context.Context, row Session, compacted int64) (name, text string, arrived func(context.Context, int64), err error) {
	db, key := s.registry.db, row.storedKey()
	var title string
	var sent int64
	err = db.QueryRowContext(ctx, "SELECT name,text,sent FROM session_roles WHERE session=?", key).Scan(&title, &text, &sent)
	if errors.Is(err, sql.ErrNoRows) || err == nil && sent > compacted {
		return "", "", nil, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	text = fmt.Sprintf("# 이 세션의 역할: %s\n\n사용자가 이 세션을 열며 정한 역할과 지침입니다. 이 대화에서 하는 모든 일에 적용해 주세요.\n\n%s\n", title, text)
	return roleFile, text, func(ctx context.Context, at int64) {
		_, _ = db.ExecContext(ctx, "UPDATE session_roles SET sent=? WHERE session=?", at, key)
	}, nil
}

// pinnedNotes is what a session has to be told of the notes the user pinned.
func (s *State) pinnedNotes(ctx context.Context, row Session, compacted int64) (name, text string, arrived func(context.Context, int64), err error) {
	if s.tasks == nil {
		return "", "", nil, nil
	}
	place, err := s.tasks.place(ctx, row.Project)
	if err != nil {
		return "", "", nil, err
	}
	notes, err := s.tasks.store.Pinned(ctx, place)
	if err != nil || notes.Count == 0 {
		return "", "", nil, err
	}
	db, key, digest := s.registry.db, row.storedKey(), handoffDigest(notes.Text)
	var told string
	var sent int64
	err = db.QueryRowContext(ctx, "SELECT digest,sent FROM note_deliveries WHERE session=?", key).Scan(&told, &sent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, err
	}
	if told == digest && sent > compacted {
		return "", "", nil, nil
	}
	return pinnedNotesFile, notes.Text, func(ctx context.Context, at int64) {
		_, _ = db.ExecContext(ctx, `INSERT INTO note_deliveries(session,digest,sent) VALUES(?,?,?)
			ON CONFLICT(session) DO UPDATE SET digest=excluded.digest,sent=excluded.sent`, key, digest, at)
	}, nil
}
