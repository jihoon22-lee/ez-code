package ade

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"
)

// pinnedNotesFile is the name the pinned notes are attached under. The web
// shows a file of this name as what it is.
const pinnedNotesFile = "project-notes.md"

// pinnedNotes returns the pinned notes of a session's Project as a file for the
// message that is about to go to it, and what to call once it has arrived. The
// session is told them with its first message, again when the user changed them,
// and again after its conversation was cut down to a summary, which may have
// left them out. nil: it has them, or there are none.
//
// Not told: a read-only review, which is given its diff and nothing else, and
// an agent another session sent out, whose words are that session's.
func (s *State) pinnedNotes(ctx context.Context, row Session) (*promptAttachment, func(), error) {
	if s.tasks == nil || row.ReadOnlyReview || row.ParentNative != "" {
		return nil, nil, nil
	}
	place, err := s.tasks.place(ctx, row.Project)
	if err != nil {
		return nil, nil, err
	}
	notes, err := s.tasks.store.Pinned(ctx, place)
	if err != nil || notes.Count == 0 {
		return nil, nil, err
	}
	db, key, digest := s.registry.db, row.storedKey(), handoffDigest(notes.Text)
	var told string
	var at int64
	err = db.QueryRowContext(ctx, "SELECT digest,sent FROM note_deliveries WHERE session=?", key).Scan(&told, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	s.mu.Lock()
	var compacted int64
	if r := s.progress[row.Key]; r != nil {
		compacted = r.tracker.Compacted()
	}
	s.mu.Unlock()
	if told == digest && at > compacted {
		return nil, nil, nil
	}
	file := &promptAttachment{Name: pinnedNotesFile, Mime: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte(notes.Text))}
	return file, func() {
		// A row that is not written costs no more than telling it once more.
		_, _ = db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO note_deliveries(session,digest,sent) VALUES(?,?,?)
			ON CONFLICT(session) DO UPDATE SET digest=excluded.digest,sent=excluded.sent`, key, digest, time.Now().UnixMilli())
	}, nil
}
