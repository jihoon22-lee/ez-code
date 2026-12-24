package tasks

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
)

const maxExcerpt = 160 // runes

// An excerpt is made from the first characters of the text: some more than it
// has, for the spaces and line ends that become one.
const noteColumns = "id,title,pinned,author,editor,revision,created,updated,substr(body,1,400)"

// scanNote reads noteColumns, and more columns behind them.
func scanNote(scan func(...any) error, more ...any) (NoteRow, error) {
	n := NoteRow{Links: []Link{}}
	var begin string
	err := scan(append([]any{&n.ID, &n.Title, &n.Pinned, &n.Author, &n.Editor, &n.Revision, &n.Created, &n.Updated, &begin}, more...)...)
	n.Excerpt = clip(oneLine(begin), maxExcerpt)
	return n, err
}

func (v view) note(id string) (Note, error) {
	var n Note
	var err error
	row := v.q.QueryRowContext(v.ctx, "SELECT "+noteColumns+",body FROM notes WHERE place=? AND id=?", v.place, id)
	if n.NoteRow, err = scanNote(row.Scan, &n.Body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return Note{}, err
	}
	links, err := v.links(id)
	if err != nil {
		return Note{}, err
	}
	history, err := v.history(id)
	if err != nil {
		return Note{}, err
	}
	n.Links, n.History = orNone(links[id]), orNone(history[id])
	return n, nil
}

// Note reads one note.
func (s *Store) Note(ctx context.Context, place, id string) (n Note, err error) {
	err = s.read(ctx, place, func(v view) (err error) {
		n, err = v.note(id)
		return err
	})
	return n, err
}

// CreateNote makes a note. name is what the Project is called now, for the
// export.
func (s *Store) CreateNote(ctx context.Context, place, name string, by Actor, in NoteDraft) (Note, error) {
	var out Note
	err := s.WriteWith(ctx, place, by, func(a *Writer, _ *sql.Tx) (bool, error) {
		var err error
		out, err = a.CreateNote(name, in)
		return true, err
	})
	if err != nil {
		return Note{}, err
	}
	return out, nil
}

func (a *Writer) CreateNote(name string, in NoteDraft) (Note, error) {
	return a.createNote(name, newID("nte_"), in)
}

// KeepNote also finds a note made by an older Daemon before a retry.
func (a *Writer) KeepNote(name, request string, in NoteDraft, alreadyQueued bool) (Note, error) {
	sum := sha256.Sum256([]byte(request))
	id := "nte_" + hex.EncodeToString(sum[:8])
	n, err := a.w.note(id)
	if err == nil {
		// A note from an earlier version must belong to the same session.
		if len(in.Links) != 1 || !slices.ContainsFunc(n.Links, func(l Link) bool {
			return l.Kind == LinkSession && l.Target == in.Links[0].Target
		}) {
			return Note{}, ErrConflict
		}
		return n, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Note{}, err
	}
	if alreadyQueued {
		// A legacy queue entry without the matching note is not a retry.
		return Note{}, ErrConflict
	}
	return a.createNote(name, id, in)
}

func (a *Writer) createNote(name, id string, in NoteDraft) (Note, error) {
	w := a.w
	by := w.by
	in, err := in.check(by)
	if err != nil {
		return Note{}, err
	}
	if count, err := w.number("SELECT count(*) FROM notes WHERE place=?", w.place); err != nil {
		return Note{}, err
	} else if count >= maxNotes {
		return Note{}, refuse(Limit, "한 프로젝트에 메모는 500개까지 둘 수 있습니다.",
			"This project has 500 notes and takes no more. Add to one that fits, or tell the user, who can delete some.")
	}
	if err := w.enter(name); err != nil {
		return Note{}, err
	}
	if err := w.exec("INSERT INTO notes(id,place,title,pinned,revision,author,editor,created,updated,body) VALUES(?,?,?,?,1,?,?,?,?,?)",
		id, w.place, in.Title, in.Pinned, by.Kind, by.Kind, w.at, w.at, in.Body); err != nil {
		return Note{}, err
	}
	if err := w.setLinks(id, in.Links...); err != nil {
		return Note{}, err
	}
	if err := w.record(id, Entry{Kind: "created"}); err != nil {
		return Note{}, err
	}

	return w.note(id)
}

// check cleans a draft and refuses what by may not create.
func (in NoteDraft) check(by Actor) (NoteDraft, error) {
	switch {
	case by.Kind != User && by.Kind != Agent:
		return in, refuse(Forbidden, "메모는 사용자와 에이전트만 만들 수 있습니다.", "Only the user and agents create notes.")
	case by.Kind == Agent && in.Pinned:
		return in, onlyUserPins()
	case by.Kind == Agent && len(in.Links) > 0:
		return in, refuse(Forbidden, "메모의 연결은 사용자만 정할 수 있습니다.", "Leave out the links, only the user sets them.")
	}
	by.fromAgent(&in.Title, &in.Body)
	var err error
	if in.Body, err = checkBody(in.Body); err != nil {
		return in, err
	}
	if oneLine(in.Title) == "" {
		in.Title = titleOf(in.Body)
	}
	if in.Title, err = checkTitle(in.Title); err != nil {
		return in, err
	}
	in.Links, err = checkLinks(in.Links)
	return in, err
}

// titleOf takes the title of a note that has none from the first line that
// says something, without the signs that make it a heading or a list.
func titleOf(body string) string {
	for line := range strings.Lines(body) {
		if title := oneLine(strings.TrimLeft(line, "#>*- \t")); title != "" {
			return clip(title, 80)
		}
	}
	return ""
}

func onlyUserPins() error {
	return refuse(Forbidden, "메모를 고정하거나 고정을 푸는 것은 사용자만 할 수 있습니다.", "Only the user pins notes. Leave it as it is.")
}

// UpdateNote changes a note. revision is the one the change was made from, as
// in Update. An agent never takes away what the user wrote: it only adds to
// such a note, and the note stays the user's. A pinned one it leaves alone:
// every new session is told what stands there (Store.Pinned).
func (s *Store) UpdateNote(ctx context.Context, place, id string, by Actor, revision int64, in NoteChange) (Note, error) {
	in, err := in.check(by)
	if err != nil {
		return Note{}, err
	}
	var out Note
	err = s.write(ctx, place, by, func(w *txn) (bool, error) {
		n, err := w.note(id)
		if err != nil {
			return false, err
		}
		if revision != 0 && revision != n.Revision {
			return false, ErrConflict
		}
		changed, err := w.updateNote(n, in)
		if err != nil {
			return false, err
		}
		out, err = w.note(id)
		return changed, err
	})
	if err != nil {
		return Note{}, err
	}
	return out, nil
}

// check cleans a change and refuses what by may not do to any note.
func (in NoteChange) check(by Actor) (NoteChange, error) {
	by.fromAgent(&in.Append)
	in.Append = trimLines(lines(in.Append))
	switch {
	case by.Kind != User && by.Kind != Agent:
		return in, refuse(Forbidden, "메모는 사용자와 에이전트만 바꿀 수 있습니다.", "Only the user and agents change notes.")
	case by.Kind == Agent && in.Pinned != nil:
		return in, onlyUserPins()
	case in.Body != nil && in.Append != "":
		return in, refuse(Invalid, "내용을 바꾸면서 덧붙일 수 없습니다.", "Either replace the text or add to it.")
	}
	if in.Title != nil {
		title := *in.Title
		by.fromAgent(&title)
		title, err := checkTitle(title)
		if err != nil {
			return in, err
		}
		in.Title = &title
	}
	if in.Body != nil {
		body := *in.Body
		by.fromAgent(&body)
		body, err := checkBody(body)
		if err != nil {
			return in, err
		}
		in.Body = &body
	}
	return in, nil
}

func (w *txn) updateNote(n Note, in NoteChange) (bool, error) {
	if w.by.Kind == Agent {
		replaces := in.Title != nil && *in.Title != n.Title || in.Body != nil && *in.Body != n.Body
		if err := agentMay(n, replaces); err != nil && (replaces || in.Append != "") {
			return false, err
		}
	}
	if in.Append != "" {
		body, err := checkBody(withEnd(n.Body, in.Append))
		if err != nil {
			return false, refuse(Invalid, "메모는 64KB까지 쓸 수 있어서 더 덧붙일 수 없습니다.", "This note is full. Create a new one for the rest.")
		}
		in.Body = &body
	}
	var fields []string
	if in.Title != nil && *in.Title != n.Title {
		n.Title, fields = *in.Title, append(fields, "title")
	}
	if in.Body != nil && *in.Body != n.Body {
		n.Body, fields = *in.Body, append(fields, "body")
	}
	if w.by.Kind == User && len(fields) > 0 {
		n.Editor = User
	}
	if in.Pinned != nil && *in.Pinned != n.Pinned {
		n.Pinned, fields = *in.Pinned, append(fields, "pinned")
	}
	if len(fields) == 0 {
		return false, nil
	}
	if err := w.exec("UPDATE notes SET title=?,body=?,pinned=?,editor=?,revision=revision+1,updated=? WHERE place=? AND id=?",
		n.Title, n.Body, n.Pinned, n.Editor, w.at, w.place, n.ID); err != nil {
		return false, err
	}
	return true, w.record(n.ID, Entry{Kind: "edited", Text: strings.Join(fields, ",")})
}

// agentMay refuses an agent any change of a pinned note, and another title or
// text for one the user wrote.
func agentMay(n Note, replace bool) error {
	switch {
	case n.Pinned:
		return refuse(Forbidden, "고정한 메모는 사용자만 바꿀 수 있습니다.",
			"The user pinned this note, and only the user changes it. Create a new note instead.")
	case replace && n.Editor != Agent:
		return refuse(Forbidden, "사용자가 쓴 메모에 에이전트는 덧붙일 수만 있습니다.",
			"The user wrote this note. Add to its end with append and without a title, or create a new note.")
	}
	return nil
}

// withEnd puts a paragraph behind a text and leaves the text as it is.
func withEnd(body, text string) string {
	for body != "" && !strings.HasSuffix(body, "\n\n") {
		body += "\n"
	}
	return body + text
}

// DeleteNote removes a note with its links and its history, and the links of
// tasks to it.
func (s *Store) DeleteNote(ctx context.Context, place, id string, by Actor) error {
	if by.Kind != User {
		return refuse(Forbidden, "메모는 사용자만 지울 수 있습니다.", "Only the user deletes notes. Tell the user which one is out of date.")
	}
	return s.write(ctx, place, by, func(w *txn) (bool, error) {
		if _, err := w.note(id); err != nil {
			return false, err
		}
		return true, w.remove("notes", id)
	})
}
