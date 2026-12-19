package ade

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"
)

// usageRecord is one assistant message's token usage as Native reported it.
// Native has no total; it is the sum of the five token counts.
type usageRecord struct {
	Message      string
	Parent       string // the user message it answers, when Native says
	Model        string
	Variant      string
	Agent        string
	Created      int64
	Completed    int64
	FirstTokenAt int64
	FirstTextAt  int64
	ToolMs       int64
	TimingSource string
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
	itemType := str(item["type"])
	role := str(item["role"])
	isAssistant := itemType == "assistant" || role == "assistant"
	isExtraUsage := itemType == "usage" || itemType == "compaction" || itemType == "branch_summary"
	if !isAssistant && !isExtraUsage {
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
	if isExtraUsage && usage.Total == 0 && usage.Cost == 0 {
		return usageRecord{}, false
	}
	model := nativeModel(item)
	if model == "" && str(item["providerID"]) != "" && str(item["modelID"]) != "" {
		model = str(item["providerID"]) + "/" + str(item["modelID"])
	}
	return usageRecord{
		Message: id, Parent: nativeParentMessage(item), Model: model, Variant: str(object(item["model"])["variant"]), Agent: str(item["agent"]),
		Created: int64(created), Completed: int64(completed), ToolMs: extractNativeToolMs(item, int64(created), int64(completed)), messageUsage: usage,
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
// whose user message is on an earlier page is left without (see
// usageParents, and a row that has one keeps it).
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
//
// The user message a response answers names its turn in the usage export,
// so once known it stays: a later read cannot move the response to another
// turn. A response the export already sent without one (by a release that
// sent such responses) stays the turn it was sent as, its own.
func (l *usageLedger) save(ctx context.Context, row Session, progress *usageProgress, records []usageRecord) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	fork := l.forkState(row.storedKey())
	if progress != nil {
		fork = progress.Fork
	}
	if fork.Of != "" {
		// Copies stored before the session was known to be a fork.
		if _, err = tx.Exec("DELETE FROM usage_ledger WHERE session=? AND created<?", row.storedKey(), fork.At); err != nil {
			return err
		}
	}
	for _, r := range records {
		if !fork.keep(r) {
			continue
		}
		ft, ftx, source := normalizeStepTimestamps(r.Created, r.Completed, r.FirstTokenAt, r.FirstTextAt, r.TimingSource)
		_, err = tx.Exec(`INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,parent_native,
			model,variant,agent,created,completed,input,output,reasoning,cache_read,cache_write,cost,parent_message,
			first_token_at,first_text_at,tool_ms,timing_source)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session,message_id) DO UPDATE SET
			project=excluded.project,workspace=excluded.workspace,provider=excluded.provider,native=excluded.native,
			parent_native=excluded.parent_native,model=excluded.model,variant=excluded.variant,agent=excluded.agent,
			created=excluded.created,completed=excluded.completed,input=excluded.input,output=excluded.output,
			reasoning=excluded.reasoning,cache_read=excluded.cache_read,cache_write=excluded.cache_write,cost=excluded.cost,
			parent_message=CASE WHEN usage_ledger.parent_message<>'' OR excluded.parent_message='' THEN usage_ledger.parent_message
				WHEN EXISTS (SELECT 1 FROM usage_export e WHERE e.session=usage_ledger.session AND e.message_id=usage_ledger.message_id)
				THEN usage_ledger.message_id ELSE excluded.parent_message END,
			first_token_at=CASE WHEN usage_ledger.first_token_at>0 THEN usage_ledger.first_token_at ELSE excluded.first_token_at END,
			first_text_at=CASE WHEN usage_ledger.first_text_at>0 THEN usage_ledger.first_text_at ELSE excluded.first_text_at END,
			tool_ms=CASE WHEN excluded.tool_ms>0 THEN excluded.tool_ms ELSE usage_ledger.tool_ms END,
			timing_source=CASE WHEN usage_ledger.timing_source='live' THEN 'live' ELSE excluded.timing_source END
			WHERE usage_ledger.completed=0 OR excluded.completed>0`,
			row.storedKey(), r.Message, row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative,
			r.Model, r.Variant, r.Agent, r.Created, r.Completed, r.Input, r.Output, r.Reasoning, r.CacheRead, r.CacheWrite, r.Cost, r.Parent,
			ft, ftx, r.ToolMs, source)
		if err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	if progress == nil {
		_, err = tx.Exec(`INSERT INTO usage_sessions(session,project,workspace,provider,native,parent_native,title,ingested)
			VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET project=excluded.project,workspace=excluded.workspace,
			provider=excluded.provider,native=excluded.native,parent_native=excluded.parent_native,title=excluded.title,ingested=excluded.ingested`,
			row.storedKey(), row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative, row.Title, now)
	} else {
		progress.Ingested = now
		_, err = tx.Exec(`INSERT OR REPLACE INTO usage_sessions(session,project,workspace,provider,native,parent_native,title,
			owner,updated,cursor,anchor,newest,stop_at,complete,ingested,fork_known,fork_of,fork_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			row.storedKey(), row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative, row.Title,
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
		l.forks[row.storedKey()] = progress.Fork
		l.mu.Unlock()
	}
	return nil
}

// knownParent is the user message one of the session's stored responses
// among messages answers, or "" when none is stored with one. A response
// stored as its own turn names none.
func (l *usageLedger) knownParent(ctx context.Context, session string, messages []string) (string, error) {
	if len(messages) == 0 {
		return "", nil
	}
	args := make([]any, 0, len(messages)+1)
	args = append(args, session)
	for _, message := range messages {
		args = append(args, message)
	}
	var parent string
	err := l.db.QueryRowContext(ctx, `SELECT parent_message FROM usage_ledger WHERE session=? AND parent_message<>''
		AND parent_message<>message_id AND message_id IN (?`+strings.Repeat(",?", len(messages)-1)+`) LIMIT 1`, args...).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return parent, err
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
		row.storedKey(), row.Project, row.Workspace, row.Provider, row.Native, row.ParentNative, row.Title, fork.Known, fork.Of, fork.At)
	if err == nil && fork.Of != "" {
		_, err = tx.Exec("DELETE FROM usage_ledger WHERE session=? AND created<?", row.storedKey(), fork.At)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err == nil {
		l.mu.Lock()
		l.forks[row.storedKey()] = fork
		l.mu.Unlock()
	}
	return err
}

type storedMessageTiming struct {
	FirstTokenAt int64
	FirstTextAt  int64
	ToolMs       int64
	TimingSource string
}

// loadMessageTimings reads stored per-message timing metadata for a page of
// history messages so the chat timeline shows persisted live TTFT/tok/s even
// after browser reloads and Daemon restarts.
func (l *usageLedger) loadMessageTimings(ctx context.Context, session string, messageIDs []string) (map[string]storedMessageTiming, error) {
	if l == nil || len(messageIDs) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(messageIDs)+1)
	args = append(args, session)
	for _, id := range messageIDs {
		args = append(args, id)
	}
	rows, err := l.db.QueryContext(ctx, `SELECT message_id,first_token_at,first_text_at,tool_ms,timing_source
		FROM usage_ledger WHERE session=? AND message_id IN (?`+strings.Repeat(",?", len(messageIDs)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]storedMessageTiming, len(messageIDs))
	for rows.Next() {
		var id string
		var t storedMessageTiming
		if err := rows.Scan(&id, &t.FirstTokenAt, &t.FirstTextAt, &t.ToolMs, &t.TimingSource); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}
