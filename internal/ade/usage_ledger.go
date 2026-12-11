package ade

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"
)

// usageRecord is one assistant message's token usage as Native reported it.
// Native has no total; it is the sum of the five token counts.
type usageRecord struct {
	Message   string
	Parent    string // the user message it answers, when Native says
	Model     string
	Variant   string
	Agent     string
	Created   int64
	Completed int64
	messageUsage
}

// usageLedger persists per-message usage so totals survive restarts and can be
// bucketed by date. Rows are kept after a session is deleted: the tokens were
// spent. The tables are additive; older releases ignore them.
type usageLedger struct {
	db    *sql.DB
	ctx   context.Context // the Daemon's; browser-read writes stop with it
	mu    sync.Mutex
	dirty map[string]bool
	// failed tracks sessions whose reads fail, for a per-session back-off.
	// Memory only: a restart tries every session again.
	failed map[string]usageFailure
	// forks caches each session's fork state as stored in usage_sessions.
	forks map[string]usageFork
	wake  chan struct{}
	reads chan struct{}
	// onSave, when set, is told that rows were written (the exporter).
	onSave func()
	// onUnreadable, when set, is told of a session whose reads have just
	// failed usageUnreadableAfter times in a row.
	onUnreadable func(key string)
}

type usageProgress struct {
	Owner          string
	Updated        int64
	Cursor         historyCursor
	Newest, StopAt string
	Complete       bool
	Ingested       int64
	Fork           usageFork
}

// usageFork is what Native says about a session's origin. A fork repeats its
// source's history under new message IDs with the source's tokens, cost and
// time.created (checked on 2.2.5 and 2.4.3), so only messages created at or
// after the fork itself are the fork's own spending.
type usageFork struct {
	Known bool   // the session info was read
	Of    string // source session's native ID; empty when not a fork
	At    int64  // the fork session's time.created
}

// keep reports whether a message belongs to the session rather than being a
// copy of its fork source's history.
func (f usageFork) keep(r usageRecord) bool {
	return f.Of == "" || r.Created >= f.At
}

func initUsageLedger(db *sql.DB) (*usageLedger, error) {
	if db == nil {
		return nil, nil
	}
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS usage_ledger(
			session TEXT NOT NULL, message_id TEXT NOT NULL,
			project TEXT NOT NULL, workspace TEXT NOT NULL, provider TEXT NOT NULL,
			native TEXT NOT NULL, parent_native TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '', variant TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '',
			created INTEGER NOT NULL, completed INTEGER NOT NULL DEFAULT 0,
			input INTEGER NOT NULL DEFAULT 0, output INTEGER NOT NULL DEFAULT 0,
			reasoning INTEGER NOT NULL DEFAULT 0, cache_read INTEGER NOT NULL DEFAULT 0,
			cache_write INTEGER NOT NULL DEFAULT 0, cost REAL NOT NULL DEFAULT 0,
			PRIMARY KEY(session, message_id)
		);
		CREATE INDEX IF NOT EXISTS idx_usage_ledger_created ON usage_ledger(created);
		CREATE INDEX IF NOT EXISTS idx_usage_ledger_project_created ON usage_ledger(project, created);
		CREATE INDEX IF NOT EXISTS idx_usage_ledger_session_created ON usage_ledger(session, created);
		CREATE TABLE IF NOT EXISTS usage_sessions(
			session TEXT PRIMARY KEY,
			project TEXT NOT NULL, workspace TEXT NOT NULL, provider TEXT NOT NULL,
			native TEXT NOT NULL, parent_native TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			owner TEXT NOT NULL DEFAULT '', updated INTEGER NOT NULL DEFAULT 0,
			cursor TEXT NOT NULL DEFAULT '', anchor TEXT NOT NULL DEFAULT '',
			newest TEXT NOT NULL DEFAULT '', stop_at TEXT NOT NULL DEFAULT '',
			complete INTEGER NOT NULL DEFAULT 0, ingested INTEGER NOT NULL DEFAULT 0,
			fork_known INTEGER NOT NULL DEFAULT 0, fork_of TEXT NOT NULL DEFAULT '', fork_at INTEGER NOT NULL DEFAULT 0
		);
	`)
	if err != nil {
		return nil, err
	}
	// Development databases created before the fork columns existed.
	for _, column := range []string{"fork_known INTEGER NOT NULL DEFAULT 0", "fork_of TEXT NOT NULL DEFAULT ''", "fork_at INTEGER NOT NULL DEFAULT 0"} {
		var n int
		name := column[:strings.IndexByte(column, ' ')]
		if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('usage_sessions') WHERE name=?", name).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			if _, err := db.Exec("ALTER TABLE usage_sessions ADD COLUMN " + column); err != nil {
				return nil, err
			}
		}
	}
	// v0.8.0: the user message a response answers, which names its turn in
	// exported traces; and an index for the exporter's "completed since".
	var n int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('usage_ledger') WHERE name='parent_message'").Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		if _, err := db.Exec("ALTER TABLE usage_ledger ADD COLUMN parent_message TEXT NOT NULL DEFAULT ''"); err != nil {
			return nil, err
		}
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_usage_ledger_completed ON usage_ledger(completed)"); err != nil {
		return nil, err
	}
	return &usageLedger{db: db, ctx: context.Background(), dirty: map[string]bool{}, failed: map[string]usageFailure{}, forks: map[string]usageFork{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 1)}, nil
}

// markDirty asks the sweep to re-read a session's newest page soon. It never
// blocks, so callers may hold State.mu.
func (l *usageLedger) markDirty(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.dirty[key] = true
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

type usageFailure struct {
	count int
	until time.Time
}

// usageRetryBase is the first retry delay after a failed read; it doubles per
// consecutive failure up to usageRetryMax.
var usageRetryBase = 2 * time.Second

const (
	usageRetryMax = 10 * time.Minute
	// usageUnreadableAfter consecutive failures report a session as
	// unreadable in coverage. It is still retried at the back-off pace.
	usageUnreadableAfter = 3
)

func (l *usageLedger) retryLater(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Before(l.failed[key].until)
}

func (l *usageLedger) noteResult(key string, err error) {
	l.mu.Lock()
	if err == nil {
		delete(l.failed, key)
		l.mu.Unlock()
		return
	}
	f := l.failed[key]
	f.count++
	f.until = time.Now().Add(min(usageRetryMax, usageRetryBase<<min(f.count-1, 20)))
	l.failed[key] = f
	unreadable := l.onUnreadable
	l.mu.Unlock()
	if f.count == usageUnreadableAfter && unreadable != nil {
		unreadable(key)
	}
}

// unreadable lists sessions whose reads keep failing.
func (l *usageLedger) unreadable() map[string]bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]bool{}
	for key, f := range l.failed {
		if f.count >= usageUnreadableAfter {
			out[key] = true
		}
	}
	return out
}

// caughtUp reports that no read of the session is owed: none asked for and
// none failing. A read already taken is not seen; the exporter's settle
// covers it.
func (l *usageLedger) caughtUp(key string) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, failing := l.failed[key]
	return !l.dirty[key] && !failing
}

func (l *usageLedger) takeDirty() map[string]bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.dirty
	l.dirty = map[string]bool{}
	return out
}

func nativeUsageRecord(item obj) (usageRecord, bool) {
	if str(item["type"]) != "assistant" && str(item["role"]) != "assistant" {
		return usageRecord{}, false
	}
	id := str(item["id"])
	times := object(item["time"])
	created, _ := times["created"].(float64)
	if !historyMessageID(id) || created <= 0 {
		return usageRecord{}, false
	}
	completed, _ := times["completed"].(float64)
	// A message without tokens or cost is kept as a zero row, so a later read
	// with usage updates it in place; queries skip zero rows (usageTurnSQL).
	usage, _ := readMessageUsage(item)
	model := nativeModel(item)
	if model == "" && str(item["providerID"]) != "" && str(item["modelID"]) != "" {
		model = str(item["providerID"]) + "/" + str(item["modelID"])
	}
	return usageRecord{
		Message: id, Parent: nativeParentMessage(item), Model: model, Variant: str(object(item["model"])["variant"]), Agent: str(item["agent"]),
		Created: int64(created), Completed: int64(completed), messageUsage: usage,
	}, true
}

// nativeParentMessage is the user message an assistant message answers,
// when Native names it. The V2 messages of 2.2.5 and 2.4.3 do not;
// nativeUsageRecords takes it from the order of the history instead.
func nativeParentMessage(item obj) string {
	if parent := str(item["parentID"]); historyMessageID(parent) {
		return parent
	}
	return ""
}

// nativeUsageRecords reads a page of history in its order, oldest first. An
// assistant message answers the user message before it on the page; one
// whose user message is on an earlier page is left without (and a row that
// has one keeps it).
func nativeUsageRecords(items []obj) []usageRecord {
	out := make([]usageRecord, 0, len(items))
	positions := map[string]int{}
	turn := ""
	for _, item := range items {
		if str(item["type"]) == "user" || str(item["role"]) == "user" {
			if id := str(item["id"]); historyMessageID(id) {
				turn = id
			}
			continue
		}
		record, ok := nativeUsageRecord(item)
		if !ok {
			continue
		}
		if record.Parent == "" {
			record.Parent = turn
		}
		if i, found := positions[record.Message]; found {
			out[i] = record
			continue
		}
		positions[record.Message] = len(out)
		out = append(out, record)
	}
	return out
}

func (l *usageLedger) loadProgress(ctx context.Context) (map[string]usageProgress, error) {
	rows, err := l.db.QueryContext(ctx, "SELECT session,owner,updated,cursor,anchor,newest,stop_at,complete,ingested,fork_known,fork_of,fork_at FROM usage_sessions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	progress := map[string]usageProgress{}
	for rows.Next() {
		var key string
		var p usageProgress
		if err := rows.Scan(&key, &p.Owner, &p.Updated, &p.Cursor.Native, &p.Cursor.Anchor, &p.Newest, &p.StopAt, &p.Complete, &p.Ingested,
			&p.Fork.Known, &p.Fork.Of, &p.Fork.At); err != nil {
			return nil, err
		}
		progress[key] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	for key, p := range progress {
		if p.Fork.Known {
			l.forks[key] = p.Fork
		}
	}
	l.mu.Unlock()
	return progress, nil
}

// save upserts records by (session, message id), so a page read twice, or a
// message that was still running when first read, is never double counted.
// An observation without time.completed never replaces a completed one: a
// browser read that started during the run may commit after the final read.
// A nil progress leaves the walk position untouched (head re-reads).
func (l *usageLedger) save(ctx context.Context, row Session, progress *usageProgress, records []usageRecord) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	fork := l.forkState(row.Key)
	if progress != nil {
		fork = progress.Fork
	}
	if fork.Of != "" {
		// Copies stored before the session was known to be a fork.
		if _, err = tx.Exec("DELETE FROM usage_ledger WHERE session=? AND created<?", row.Key, fork.At); err != nil {
			return err
		}
	}
	for _, r := range records {
		if !fork.keep(r) {
			continue
		}
		_, err = tx.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,parent_native,
			model,variant,agent,created,completed,input,output,reasoning,cache_read,cache_write,cost,parent_message)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session,message_id) DO UPDATE SET
			project=excluded.project,workspace=excluded.workspace,provider=excluded.provider,native=excluded.native,
			parent_native=excluded.parent_native,model=excluded.model,variant=excluded.variant,agent=excluded.agent,
			created=excluded.created,completed=excluded.completed,input=excluded.input,output=excluded.output,
			reasoning=excluded.reasoning,cache_read=excluded.cache_read,cache_write=excluded.cache_write,cost=excluded.cost,
			parent_message=CASE WHEN excluded.parent_message<>'' THEN excluded.parent_message ELSE usage_ledger.parent_message END
			WHERE usage_ledger.completed=0 OR excluded.completed>0`,
			row.Key, r.Message, row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative,
			r.Model, r.Variant, r.Agent, r.Created, r.Completed, r.Input, r.Output, r.Reasoning, r.CacheRead, r.CacheWrite, r.Cost, r.Parent)
		if err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	if progress == nil {
		_, err = tx.Exec(`INSERT INTO usage_sessions(session,project,workspace,provider,native,parent_native,title,ingested)
			VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET project=excluded.project,workspace=excluded.workspace,
			provider=excluded.provider,native=excluded.native,parent_native=excluded.parent_native,title=excluded.title,ingested=excluded.ingested`,
			row.Key, row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative, row.Title, now)
	} else {
		progress.Ingested = now
		_, err = tx.Exec(`INSERT OR REPLACE INTO usage_sessions(session,project,workspace,provider,native,parent_native,title,
			owner,updated,cursor,anchor,newest,stop_at,complete,ingested,fork_known,fork_of,fork_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			row.Key, row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative, row.Title,
			progress.Owner, progress.Updated, progress.Cursor.Native, progress.Cursor.Anchor, progress.Newest, progress.StopAt, progress.Complete, now,
			progress.Fork.Known, progress.Fork.Of, progress.Fork.At)
	}
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if l.onSave != nil && len(records) > 0 {
		l.onSave()
	}
	if progress != nil && progress.Fork.Known {
		l.mu.Lock()
		l.forks[row.Key] = progress.Fork
		l.mu.Unlock()
	}
	return nil
}

// forkState is the session's fork state as last read from Native; Known is
// false until the sweep or a head re-read has read the session info.
func (l *usageLedger) forkState(key string) usageFork {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.forks[key]
}

// setFork stores a session's fork state outside a walk (head re-reads).
func (l *usageLedger) setFork(ctx context.Context, row Session, fork usageFork) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO usage_sessions(session,project,workspace,provider,native,parent_native,title,fork_known,fork_of,fork_at)
		VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET fork_known=excluded.fork_known,fork_of=excluded.fork_of,fork_at=excluded.fork_at`,
		row.Key, row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative, row.Title, fork.Known, fork.Of, fork.At)
	if err == nil && fork.Of != "" {
		_, err = tx.Exec("DELETE FROM usage_ledger WHERE session=? AND created<?", row.Key, fork.At)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		l.mu.Lock()
		l.forks[row.Key] = fork
		l.mu.Unlock()
	}
	return err
}
