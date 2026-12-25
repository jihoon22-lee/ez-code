package tasks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Store keeps tasks and notes in the tables of Schema. It is safe for
// concurrent use.
type Store struct {
	db      *sql.DB
	now     func() time.Time
	changed func(place string)
	// turn is held by the one change under way. The others wait here and not
	// in SQLite, where each would keep a connection from the rest of ez-code.
	turn  chan struct{}
	cache snapshots
}

// New returns the store in db, which the caller has given the tables of Schema
// and opened with _txlock=immediate. changed is told the place of every change
// after its transaction. No lock is held then, so it may use the store.
func New(db *sql.DB, now func() time.Time, changed func(place string)) *Store {
	return &Store{db: db, now: now, changed: changed, turn: make(chan struct{}, 1)}
}

// querier is a transaction or a connection.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// view reads one place while nothing in it changes.
type view struct {
	ctx   context.Context
	q     querier
	place string
}

// each hands every row of a query to f.
func (v view) each(f func(scan func(...any) error) error, query string, args ...any) error {
	rows, err := v.q.QueryContext(v.ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := f(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// number is the one number a query returns.
func (v view) number(query string, args ...any) (n int64, err error) {
	err = v.q.QueryRowContext(v.ctx, query, args...).Scan(&n)
	return n, err
}

// read runs f on one connection that sees one state of the file. A BeginTx
// would take the write lock, also one that says it only reads.
func (s *Store) read(ctx context.Context, place string, f func(view) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The end of ctx must not leave the connection with an open transaction:
	// the next one to get it would fail.
	always := context.WithoutCancel(ctx)
	if _, err := conn.ExecContext(always, "BEGIN"); err != nil {
		return err
	}
	defer func() {
		if _, err := conn.ExecContext(always, "ROLLBACK"); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return f(view{ctx, conn, place})
}

// txn is one change of a place by one actor. All of it has the same time.
type txn struct {
	view
	tx *sql.Tx
	by Actor
	at int64
}

func (w *txn) exec(query string, args ...any) error {
	_, err := w.tx.ExecContext(w.ctx, query, args...)
	return err
}

// write runs f in one transaction and then tells that the place has changed.
// f reports whether anything did; if not, and if it fails, nothing is stored
// and nobody is told.
func (s *Store) write(ctx context.Context, place string, by Actor, f func(*txn) (bool, error)) error {
	if place == "" {
		// All Projects whose place is not known would share it.
		return errors.New("a change needs the place it is made in")
	}
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	changed, err := s.transact(ctx, place, by, f)
	if err != nil {
		return err
	}
	if changed && s.changed != nil {
		s.changed(place)
	}
	return nil
}

func (s *Store) transact(ctx context.Context, place string, by Actor, f func(*txn) (bool, error)) (bool, error) {
	defer func() { <-s.turn }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed, err := f(&txn{view: view{ctx, tx, place}, tx: tx, by: by, at: s.now().UnixMilli()})
	if err != nil || !changed {
		return false, err
	}
	return true, tx.Commit()
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // never fails
	return prefix + hex.EncodeToString(b[:])
}

// detail is the part of an Entry that is stored as JSON.
type detail struct {
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
	Text  string `json:"text,omitempty"`
	Label string `json:"label,omitempty"`
}

// record adds to an item's history. When it is full, the oldest entries make
// room, but nobody pushes out what counts for more than their own: ez-code,
// which writes often and by itself, only its own entries, an agent those and
// what agents left, the user in the end their own, the comments last. How the
// item began always stays.
func (w *txn) record(item string, entries ...Entry) error {
	stored, err := w.number("SELECT count(*) FROM task_history WHERE item=?", item)
	if err != nil {
		return err
	}
	if over := int(stored) + len(entries) - maxHistory; over > 0 {
		reach := map[string]int{App: 0, Agent: 1, User: 3}[w.by.Kind]
		gone, err := w.tx.ExecContext(w.ctx, `DELETE FROM task_history WHERE id IN (SELECT id FROM
			(SELECT id, CASE actor WHEN 'app' THEN 0 WHEN 'agent' THEN 1 ELSE 2+(kind='comment') END AS rank
				FROM task_history WHERE item=? AND kind NOT IN ('created','proposed'))
			WHERE rank<=? ORDER BY rank, id LIMIT ?)`, item, reach, over)
		if err != nil {
			return err
		}
		n, err := gone.RowsAffected()
		if err != nil {
			return err
		}
		switch short := over - int(n); {
		case short <= 0:
		case w.by.Kind == Agent:
			return refuse(Limit, "이력이 사용자의 기록으로 가득 차서 에이전트는 더 남길 수 없습니다.",
				"The history of this item is full of what the user did, which an agent cannot push out. Say it in your answer to the user instead.")
		default:
			// What ez-code does for the user must not fail for want of a line.
			entries = entries[:max(0, len(entries)-short)]
		}
	}
	label := clip(oneLine(w.by.Label), maxLabel)
	for _, e := range entries {
		raw, err := json.Marshal(detail{From: e.From, To: e.To, Text: e.Text, Label: label})
		if err != nil {
			return err
		}
		if err := w.exec("INSERT INTO task_history(item,at,actor,session,kind,detail) VALUES(?,?,?,?,?,?)",
			item, w.at, w.by.Kind, w.by.Session, e.Kind, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

// history reads the entries of the items, oldest first.
func (v view) history(items ...string) (map[string][]Entry, error) {
	ids, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	out := map[string][]Entry{}
	err = v.each(func(scan func(...any) error) error {
		var item, raw string
		var e Entry
		if err := scan(&item, &e.ID, &e.At, &e.Actor, &e.Session, &e.Kind, &raw); err != nil {
			return err
		}
		var d detail
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			return err
		}
		e.From, e.To, e.Text, e.Label = d.From, d.To, d.Text, d.Label
		out[item] = append(out[item], e)
		return nil
	}, "SELECT item,id,at,actor,session,kind,detail FROM task_history WHERE item IN (SELECT value FROM json_each(?)) ORDER BY id", string(ids))
	return out, err
}

// links reads the links of the items in the order they were made.
func (v view) links(items ...string) (map[string][]Link, error) {
	ids, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	out := map[string][]Link{}
	err = v.each(func(scan func(...any) error) error {
		var item string
		var l Link
		if err := scan(&item, &l.Kind, &l.Target, &l.Label, &l.Role, &l.Created); err != nil {
			return err
		}
		out[item] = append(out[item], l)
		return nil
	}, "SELECT item,kind,target,label,role,created FROM task_links WHERE item IN (SELECT value FROM json_each(?)) ORDER BY created,kind,target", string(ids))
	return out, err
}

// setLinks adds links to an item. One it has already gets the new label and
// role. Of a session the task is given to, only the runs from now on count.
func (w *txn) setLinks(item string, links ...Link) error {
	for _, l := range links {
		if err := w.exec(`INSERT INTO task_links(item,kind,target,label,role,created,heard) VALUES(?1,?2,?3,?4,?5,?6,?6)
			ON CONFLICT(item,kind,target) DO UPDATE SET label=excluded.label, role=excluded.role,
			created=CASE WHEN role=excluded.role THEN created ELSE excluded.created END,
			heard=CASE WHEN role=excluded.role THEN heard ELSE excluded.heard END`,
			item, l.Kind, l.Target, l.Label, l.Role, w.at); err != nil {
			return err
		}
	}
	return nil
}

func checkLinks(links []Link) ([]Link, error) {
	if len(links) > maxLinks {
		return nil, tooManyLinks()
	}
	out := make([]Link, 0, len(links))
	for _, l := range links {
		l, err := l.check()
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func tooManyLinks() error {
	return refuse(Limit, "연결은 50개까지 둘 수 있습니다.", "Take away a link first: there can be 50.")
}

// enter notes what the Project of a place is called now.
func (w *txn) enter(name string) error {
	return w.exec(`INSERT INTO task_places(place,name,next) VALUES(?,?,1)
		ON CONFLICT(place) DO UPDATE SET name=excluded.name`, w.place, clip(oneLine(name), maxTitle))
}

// orNone is a slice the web can loop over: a nil one would be null in JSON.
func orNone[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// remove deletes a row of tasks or notes with what belongs to it, and the
// links of others to it.
func (w *txn) remove(table, id string) error {
	if err := w.exec("DELETE FROM "+table+" WHERE place=? AND id=?", w.place, id); err != nil {
		return err
	}
	if err := w.exec("DELETE FROM task_links WHERE item=?1 OR kind=?2 AND target=?1", id, LinkNote); err != nil {
		return err
	}
	return w.exec("DELETE FROM task_history WHERE item=?", id)
}
