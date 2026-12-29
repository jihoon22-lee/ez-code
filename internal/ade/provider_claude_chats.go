package ade

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// claudeChat is a session: a transcript of Claude Code's, and the process that
// works on it, if any. Only op and readMu are not guarded by claudeAdapter.mu.
type claudeChat struct {
	id, dir string

	op     sync.Mutex // held while a request changes the chat
	readMu sync.Mutex // held while its transcript is read
	reader claudeReader

	path             string // of the transcript, once there is one
	title            string // as Claude Code has it
	source, until    string // a copy to be: of which chat, up to which entry
	forked           string // the chat it was copied from
	created, updated int64
	settings         agentSettings
	metadata         obj
	permissions      []any
	granted          []string // what the user allowed for the session, as rules
	skills           []string // and the skills
	log              *claudeLog
	read             bool // the log has what the transcript had
	last             time.Time

	proc       *claudeProcess
	opening    bool // a process is being started for it
	run        *claudeRun
	delivering bool               // exactly one worker drains held
	held       []*claudeQueued    // messages the process does not have yet
	halt       context.CancelFunc // ends what is done to get the first of them there
	queue      []*claudeQueued    // sent, and not yet taken up
	asked      map[string]*claudeAsked
	step       string // the answer the last events were about
}

const claudeUntitled = "새 세션"

func (c *claudeChat) running() bool { return c.run != nil || len(c.queue) > 0 }

// working is what a process does. A run can also begin before it is there.
func (c *claudeChat) working() bool { return c.run != nil && !c.run.held || len(c.queue) > 0 }

// used is what forbids to let go of a chat.
func (c *claudeChat) used() bool { return c.busy() || c.opening || len(c.held) > 0 }

// since is when the process started that works on the chat now, or 0.
func (c *claudeChat) since() int64 {
	if c.run == nil || c.proc == nil {
		return 0
	}
	return c.proc.started
}

// busy is what keeps the process: a run, a question, or work that goes on
// after the answer.
func (c *claudeChat) busy() bool {
	if c.running() || len(c.asked) > 0 {
		return true
	}
	for _, t := range c.log.tasks {
		if t.running() {
			return true
		}
	}
	return false
}

// draft is a chat Claude Code has no file for yet.
func (c *claudeChat) draft() bool { return c.path == "" }

// where is the folder of a chat, by the name it was last listed under.
func (a *claudeAdapter) where(c *claudeChat) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return c.dir
}

func (a *claudeAdapter) nameOf(c *claudeChat) string {
	return a.store.name(c.id, cmp.Or(c.title, claudeUntitled))
}

func (a *claudeAdapter) view(c *claudeChat) obj {
	out := obj{"id": c.id, "title": a.nameOf(c), "agent": c.settings.mode, "location": obj{"directory": c.dir},
		"time": obj{"created": float64(c.created), "updated": float64(c.updated)}}
	if ref := claudeModelRef(c.settings.model, c.settings.thinking); ref != nil {
		out["model"] = ref
	}
	if c.forked != "" {
		out["fork"] = obj{"sessionID": c.forked}
	}
	if c.metadata != nil {
		out["metadata"] = c.metadata
	}
	if c.permissions != nil {
		out["permissions"] = c.permissions
	}
	return out
}

func claudeModelRef(model, effort string) obj {
	provider, id := splitModelID(model)
	if provider == "" || id == "" {
		return nil
	}
	ref := obj{"providerID": provider, "id": id}
	if effort != "" {
		ref["variant"] = effort
	}
	return ref
}

// chat makes the state of a session. Called with a.mu held.
func (a *claudeAdapter) chat(id, dir string) *claudeChat {
	c := &claudeChat{id: id, dir: dir, log: newClaudeLog(), last: time.Now(), asked: map[string]*claudeAsked{}}
	a.chats[id] = c
	return c
}

// learn takes over what a transcript says. dir is the folder the session is
// asked for by, which may reach the transcript's own through a link. Called
// with a.mu held.
func (a *claudeAdapter) learn(id, dir, path string, f claudeFile) *claudeChat {
	c := a.chats[id]
	if c == nil {
		c = a.chat(id, dir)
	}
	c.dir, c.path, c.source, c.until = dir, path, "", ""
	c.title, c.forked = cmp.Or(f.title, c.title), cmp.Or(f.forked, c.forked)
	c.created, c.updated = max(f.created, c.log.copied), max(f.updated, c.updated)
	if c.settings.id == "" {
		if v, ok := a.store.settings.Load(id); ok && v.(agentSettings).dir == dir {
			c.settings = v.(agentSettings) // the user's choice in ez-code
		} else {
			c.settings = agentSettings{id: id, native: id, dir: dir, mode: claudeDefault}
			if model := cmp.Or(a.catalog.valueOf(f.model), a.catalog.standard); model != "" {
				c.settings.model = claudeProvider + "/" + model
			}
		}
	}
	return c
}

// list has the chats of exactly this folder, those started in a terminal
// included.
func (a *claudeAdapter) list(dir string) ([]obj, error) {
	files, err := a.transcripts(dir)
	if err != nil {
		return nil, err
	}
	real := resolveExistingPath(dir)
	out, listed := []obj{}, map[string]bool{}
	for id, path := range files {
		f, ok := a.summary(path)
		if !ok || resolveExistingPath(f.dir) != real {
			continue
		}
		a.mu.Lock()
		out = append(out, a.view(a.learn(id, dir, path, f)))
		a.mu.Unlock()
		a.begunChat(id)
		listed[id] = true
	}
	// The other sessions ez-code knows of this folder: Claude Code moves the
	// file of one that goes on in a Git worktree, and has none of an unsent one.
	var elsewhere map[string]string
	folders := map[string]string{dir: real}
	for _, s := range a.store.chats() {
		if folders[s.dir] == "" {
			folders[s.dir] = resolveExistingPath(s.dir)
		}
		if listed[s.id] || folders[s.dir] != real {
			continue
		}
		if elsewhere == nil {
			elsewhere = a.everywhere()
		}
		if f, ok := a.summary(elsewhere[s.id]); ok {
			a.mu.Lock()
			out = append(out, a.view(a.learn(s.id, dir, elsewhere[s.id], f)))
			a.mu.Unlock()
			a.begunChat(s.id)
			listed[s.id] = true
		} else if elsewhere[s.id] == "" { // else see cut
			a.unsentChat(s.id) // the next loop finds it
		}
	}
	var others []*claudeChat
	a.mu.Lock()
	for id, c := range a.chats {
		if !listed[id] && resolveExistingPath(c.dir) == real {
			others = append(others, c)
		}
	}
	a.mu.Unlock()
	for _, c := range others {
		if !a.lost(c) {
			out = append(out, a.viewOf(c))
		}
	}
	return out, nil
}

// lost forgets a chat whose transcript has been removed, as Claude Code does
// with old ones, unless something is being done with it. One that was moved is
// not lost.
func (a *claudeAdapter) lost(c *claudeChat) bool {
	if !c.op.TryLock() {
		return false
	}
	defer c.op.Unlock()
	a.mu.Lock()
	path, used := c.path, c.proc != nil || c.used()
	a.mu.Unlock()
	if path == "" || used {
		return false
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	moved := a.transcript(c.id)
	a.mu.Lock()
	defer a.mu.Unlock()
	if moved != "" {
		c.path = moved
		return false
	}
	delete(a.chats, c.id)
	return true
}

// find is the session with this ID.
func (a *claudeAdapter) find(id string) *claudeChat {
	a.mu.Lock()
	c := a.chats[id]
	a.mu.Unlock()
	if c != nil {
		return c
	}
	path := a.transcript(id)
	if path == "" {
		return a.unsentChat(id)
	}
	f, ok := a.summary(path)
	if !ok {
		return nil
	}
	if v, known := a.store.settings.Load(id); known {
		f.dir = v.(agentSettings).dir // it may have moved since
	}
	defer a.begunChat(id)
	a.mu.Lock()
	defer a.mu.Unlock()
	if c = a.chats[id]; c != nil {
		return c
	}
	return a.learn(id, f.dir, path, f)
}

// unsentChat is a session of an earlier Daemon that nothing was sent in yet, or
// nil.
func (a *claudeAdapter) unsentChat(id string) *claudeChat {
	v, known := a.store.settings.Load(id)
	a.mu.Lock()
	defer a.mu.Unlock()
	draft, unsent := a.drafts[id]
	if c := a.chats[id]; c != nil || !known || !unsent {
		return c
	}
	c := a.chat(id, v.(agentSettings).dir)
	c.settings, c.read = v.(agentSettings), draft.source == ""
	c.source, c.until, c.forked = draft.source, draft.until, draft.source
	c.created, c.updated = draft.created, draft.created
	return c
}

// begunChat forgets what was kept of a session until Claude Code had a file of
// it. Without that a session whose file it has removed would come back empty.
func (a *claudeAdapter) begunChat(id string) {
	a.mu.Lock()
	_, unsent := a.drafts[id]
	delete(a.drafts, id)
	a.mu.Unlock()
	if unsent {
		if err := a.store.forgetDraft(a.ctx, id); err != nil && a.ctx.Err() == nil {
			a.log("unsent session: %v", err)
		}
	}
}

// create makes a session that only ez-code knows. Claude Code writes its file
// with the first message, and a copy of another chat only then too.
func (a *claudeAdapter) create(ctx context.Context, dir string, want agentSettings, source *claudeChat) (*claudeChat, error) {
	id := claudeNewID()
	want.id, want.native, want.dir = id, id, dir
	draft := claudeBlank{created: time.Now().UnixMilli()}
	if source != nil {
		a.mu.Lock()
		draft.source, draft.until = source.id, source.log.end()
		a.mu.Unlock()
	}
	if err := a.store.saveSettings(ctx, want); err != nil {
		return nil, err
	}
	if err := a.store.saveDraft(ctx, id, draft); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.drafts[id] = draft
	a.mu.Unlock()
	c := a.unsentChat(id)
	if source != nil {
		a.mu.Lock()
		c.permissions, c.metadata = source.permissions, source.metadata
		a.mu.Unlock()
	}
	return c, nil
}

// sync reads what was written into the transcript since the last time. What
// the process has reported and not yet written stays.
func (a *claudeAdapter) sync(c *claudeChat) error {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	a.mu.Lock()
	path, source, until, read := c.path, c.source, c.until, c.read
	a.mu.Unlock()
	copied := false
	if path != "" {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			path = cmp.Or(a.transcript(c.id), path) // it was moved
		}
	} else {
		if path = a.transcript(c.id); source != "" && !claudeCopied(path, until) {
			// Until the first message a copy shows the chat it is made from.
			if path = a.transcript(source); path == "" {
				return errClaudeSource
			}
			copied = true
		}
		if path == "" {
			return nil // nothing was written yet
		}
	}
	lines, again, err := c.reader.next(path)
	if err != nil {
		return err
	}
	var costs map[string]float64
	if !read {
		costs = a.store.claudeCosts(c.id)
	}
	defer func() {
		a.mu.Lock()
		begun := !c.draft()
		a.mu.Unlock()
		if begun {
			a.begunChat(c.id)
		}
	}()
	a.mu.Lock()
	defer a.mu.Unlock()
	old, was := c.log, c.log.moved
	if again {
		c.log = newClaudeLog()
		c.log.usage, c.log.stops, c.log.costs, c.log.tasks, c.log.draft = old.usage, old.stops, old.costs, old.tasks, old.draft
	}
	for id, cost := range costs {
		c.log.costs[id] = cost
	}
	for _, line := range lines {
		if copied && (line.UUID != "" || line.Moved != "") && c.log.byID[until] != nil {
			continue // the source went on after the copy was made
		}
		c.log.add(line, false)
	}
	if again {
		c.log.keep(old)
	}
	if now := c.log.moved; read && now != was {
		a.toldFolder(c)
	}
	c.read = true
	if !copied {
		c.path, c.source, c.until = path, "", ""
	}
	if title := cmp.Or(c.log.title, c.log.aiTitle); title != "" && !copied {
		c.title = title
	}
	return nil
}

// toldFolder tells that a session works in another folder than that of its
// Workspace, or no longer does. An agent can move it into a Git worktree without
// a question. Called with a.mu held.
func (a *claudeAdapter) toldFolder(c *claudeChat) {
	if to := c.log.moved; resolveExistingPath(to) != resolveExistingPath(c.dir) {
		a.notice(c, "warning", "이 세션은 이제 Workspace 폴더가 아니라 ‘"+visibleText(to)+"’에서 작업합니다. Claude Code가 Git Worktree로 옮겼습니다.")
	} else {
		a.notice(c, "info", "이 세션은 다시 Workspace 폴더에서 작업합니다.")
	}
}

// claudeCopied reports whether the file of a copy has the conversation in it.
// Claude Code begins it with notes of its own, and until names the last answer
// that comes after them.
func claudeCopied(path, until string) bool {
	raw, err := os.ReadFile(path)
	return err == nil && bytes.Contains(raw, []byte(cmp.Or(until, `"parentUuid"`)))
}

// keep takes over what was reported and is not in the transcript yet.
func (l *claudeLog) keep(old *claudeLog) {
	for _, e := range old.entries {
		if known := l.byID[e.id]; known != nil {
			known.live = known.live || e.live
		}
	}
	for _, e := range old.fresh {
		if known := cmp.Or(l.byID[e.id], l.said[e.message]); known != nil {
			known.live = true
			continue
		}
		l.take(e)
		for _, p := range e.parts {
			if p.call != nil {
				l.calls[p.call.id] = p.call
			}
		}
	}
	for id, c := range l.calls {
		if was := old.calls[id]; was != nil && was != c {
			if c.result == nil {
				c.result, c.ended = was.result, was.ended
			}
			c.report = cmp.Or(c.report, was.report)
		}
	}
}

// chats are the sessions whose settings are kept.
func (a *agentSessions) chats() (all []agentSettings) {
	a.settings.Range(func(_, v any) bool {
		all = append(all, v.(agentSettings))
		return true
	})
	return all
}

// claudeBlank is what is kept, besides its settings, of a session nothing was
// sent in yet: which chat it is a copy of, and up to which entry.
type claudeBlank struct {
	source, until string
	created       int64
}

func (a *agentSessions) drafts() (map[string]claudeBlank, error) {
	out := map[string]claudeBlank{}
	if a.db == nil {
		return out, nil
	}
	prefix := a.cfg.storedKey(a.cfg.ID + "~")
	found, err := a.db.Query(`SELECT session,source,until,created FROM claude_drafts WHERE instr(session,?)=1`, prefix)
	if err != nil {
		return nil, err
	}
	defer found.Close()
	for found.Next() {
		var id string
		var d claudeBlank
		if err := found.Scan(&id, &d.source, &d.until, &d.created); err != nil {
			return nil, err
		}
		out[strings.TrimPrefix(id, prefix)] = d
	}
	return out, found.Err()
}

func (a *agentSessions) saveDraft(ctx context.Context, sid string, d claudeBlank) error {
	if a.db == nil {
		return nil
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO claude_drafts(session,source,until,created) VALUES(?,?,?,?)`,
		a.cfg.storedKey(a.cfg.ID+"~"+sid), d.source, d.until, d.created)
	return err
}

func (a *agentSessions) forgetDraft(ctx context.Context, sid string) error {
	if a.db == nil {
		return nil
	}
	_, err := a.db.ExecContext(ctx, `DELETE FROM claude_drafts WHERE session=?`, a.cfg.storedKey(a.cfg.ID+"~"+sid))
	return err
}

// claudeCosts are the costs of the runs ez-code has already counted. The
// transcript does not say what a run has cost.
func (a *agentSessions) claudeCosts(sid string) map[string]float64 {
	out := map[string]float64{}
	if a.db == nil {
		return out
	}
	found, err := a.db.Query(`SELECT message_id,cost FROM usage_ledger WHERE session=? AND cost>0`, a.cfg.storedKey(a.cfg.ID+"~"+sid))
	if err != nil {
		return out
	}
	defer found.Close()
	for found.Next() {
		var id string
		var cost float64
		if found.Scan(&id, &cost) == nil {
			out[id] = cost
		}
	}
	return out
}

func (a *claudeAdapter) history(ctx context.Context, c *claudeChat) ([]obj, error) {
	if err := a.sync(c); err != nil {
		return nil, err
	}
	a.mu.Lock()
	items := c.log.messages(c.since())
	c.last = time.Now()
	a.mu.Unlock()
	return items, a.store.resolveLinks(ctx, c.id, items)
}

// latest are the last answers of a chat that nobody has open, or nil. The Daemon
// asks for them for every session when it starts, to know what runs: reading and
// keeping all of every transcript for that took it long.
func (a *claudeAdapter) latest(c *claudeChat, answers int) []obj {
	a.mu.Lock()
	path, open := c.path, c.read || c.proc != nil || c.used()
	a.mu.Unlock()
	if path == "" || open {
		return nil
	}
	items, err := claudeLatest(path, answers, a.store.claudeCosts(c.id))
	if err != nil {
		return nil // whatever it is, the usual way tells
	}
	return items
}

// How long a chat nobody uses keeps its process, and how many may run at once.
const (
	claudeIdle  = 10 * time.Minute
	claudeLimit = 8
)

// tend closes processes nobody uses and notices a sign-in made in a terminal.
func (a *claudeAdapter) tend() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		}
		if a.signedOut() != "" {
			a.checkSignIn(a.ctx)
		}
		a.release(time.Now().Add(-claudeIdle), "")
	}
}

// release lets go of chats that were not used since then: of their processes
// and of what was read. An empty dir means every folder.
func (a *claudeAdapter) release(before time.Time, dir string) {
	a.mu.Lock()
	var idle []*claudeChat
	for _, c := range a.chats {
		if c.last.Before(before) && !c.used() && (dir == "" || resolveExistingPath(c.dir) == resolveExistingPath(dir)) {
			idle = append(idle, c)
		}
	}
	a.mu.Unlock()
	for _, c := range idle {
		if !c.op.TryLock() {
			continue
		}
		a.letGo(c, before)
		c.op.Unlock()
	}
}

// letGo is called with c.op held.
func (a *claudeAdapter) letGo(c *claudeChat, before time.Time) {
	a.mu.Lock()
	still := c.last.Before(before) && !c.used()
	a.mu.Unlock()
	if !still {
		return
	}
	a.close(c)
	c.readMu.Lock()
	defer c.readMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !c.draft() {
		c.reader, c.log, c.read = claudeReader{}, newClaudeLog(), false
	}
}

// stop ends every process, as the Provider stops.
func (a *claudeAdapter) stop() {
	a.mu.Lock()
	var procs []*claudeProcess
	for _, c := range a.chats {
		if c.proc != nil {
			procs = append(procs, c.proc)
		}
	}
	a.mu.Unlock()
	var all sync.WaitGroup
	for _, p := range procs {
		all.Add(1)
		go func() {
			defer all.Done()
			p.sub.stop()
		}()
	}
	all.Wait()
}

// makeRoom lets a process start for a chat: it closes the one that has been
// idle for the longest time when there are as many as may be.
func (a *claudeAdapter) makeRoom(chat *claudeChat) error {
	for {
		a.mu.Lock()
		running := 0
		var idle []*claudeChat
		for _, c := range a.chats {
			if c.proc != nil || c.opening {
				running++
				if c.proc != nil && !c.used() {
					idle = append(idle, c)
				}
			}
		}
		chat.opening = running < claudeLimit
		slices.SortFunc(idle, func(x, y *claudeChat) int { return x.last.Compare(y.last) })
		a.mu.Unlock()
		if running < claudeLimit {
			return nil
		}
		closed := false
		for _, c := range idle {
			if c.op.TryLock() {
				a.mu.Lock()
				still := !c.used()
				a.mu.Unlock()
				if still {
					a.close(c)
					closed = true
				}
				c.op.Unlock()
				if closed {
					break
				}
			}
		}
		if !closed {
			return errClaudeFull
		}
	}
}

func claudeFolder(dir string) error {
	if info, err := os.Stat(dir); !filepath.IsAbs(dir) || err != nil || !info.IsDir() {
		return errClaudeFolder
	}
	return nil
}
