package ade

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ez-code/internal/acp"
)

// acpTranscripts is the history of an agent whose sessions can only be asked
// for: session/list names them, and session/load repeats a conversation from
// its start. What has been read, and what runs here, is kept in memory. Such
// an agent is one whose files are its own business (see plainACP).
type acpTranscripts struct {
	a  *acpAdapter
	mu sync.Mutex
	// By the agent's session ID. order lists them, the latest one last.
	open  map[string]*transcript
	order []string
	lists map[string]*acpList // by folder
}

// acpList is the last list of a folder, and the question for a new one.
type acpList struct {
	sessions []agentSessionSummary
	known    bool
	err      error         // of the last question
	asked    chan struct{} // closed with the answer; nil while nothing is asked
	late     bool          // the answer has been waited for long enough
}

// Conversations kept beside those the agent has open.
const keptTranscripts = 8

// The Daemon reads what runs and what asks for the user after the list, so the
// answer is waited for only this long, and has some more time to come.
var acpListPatience = 2 * time.Second

const acpListTimeout = 15 * time.Second

var errACPList = errors.New("the agent has not listed its sessions yet")

func newACPTranscripts(a *acpAdapter) acpHistory {
	return &acpTranscripts{a: a, open: map[string]*transcript{}, lists: map[string]*acpList{}}
}

func (h *acpTranscripts) list(ctx context.Context, dir string) ([]agentSessionSummary, error) {
	sessions, _, err := h.listed(ctx, dir)
	return sessions, err
}

// listed is the list of a folder, or the last one (old) from an agent that does
// not answer in time or fails.
func (h *acpTranscripts) listed(ctx context.Context, dir string) (sessions []agentSessionSummary, old bool, err error) {
	if dir == "" || !h.a.can.LoadSession {
		return nil, false, nil
	}
	if h.a.can.Session.List == nil {
		return h.created(dir), false, nil
	}
	h.mu.Lock()
	l := h.lists[dir]
	if l == nil {
		l = &acpList{}
		h.lists[dir] = l
	}
	if l.asked == nil {
		l.asked, l.late = make(chan struct{}), false
		go h.ask(l, dir)
	}
	asked, late := l.asked, l.late
	h.mu.Unlock()
	if !late {
		select {
		case <-asked:
		case <-time.After(acpListPatience):
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.asked == asked {
		l.late, err = true, errACPList
	} else {
		err = l.err
	}
	if l.known {
		return slices.Clone(l.sessions), err != nil, nil
	}
	return nil, false, err
}

func (h *acpTranscripts) ask(l *acpList, dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), acpListTimeout)
	defer cancel()
	sessions, err := h.fetch(ctx, dir)
	if err != nil {
		h.a.log("session/list failed: " + agentWords(err))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.err = err; err == nil {
		l.sessions, l.known = sessions, true
	}
	close(l.asked)
	l.asked = nil
}

// fetch asks only for one folder and takes only its sessions: Antigravity
// reports old conversations without a folder under the one it runs in.
func (h *acpTranscripts) fetch(ctx context.Context, dir string) ([]agentSessionSummary, error) {
	folder, out := resolveExistingPath(dir), []agentSessionSummary{}
	for cursor, pages := "", 0; pages < 50; pages++ {
		var page acp.ListResult
		if err := h.a.call(ctx, "session/list", acp.ListParams{Cwd: dir, Cursor: cursor}, &page); err != nil {
			return nil, err
		}
		for _, s := range page.Sessions {
			if !nativeID(s.SessionID) || s.Cwd != dir && (s.Cwd == "" || resolveExistingPath(s.Cwd) != folder) {
				continue
			}
			at := parseISOOrMs(s.UpdatedAt)
			out = append(out, agentSessionSummary{ID: s.SessionID, CWD: dir, Title: s.Title, CreatedMs: at, UpdatedMs: at})
		}
		if page.Next == "" || page.Next == cursor {
			break
		}
		cursor = page.Next
	}
	return out, nil
}

// created are the sessions opened here before, for an agent that lists none.
func (h *acpTranscripts) created(dir string) (out []agentSessionSummary) {
	h.a.store.settings.Range(func(id, value any) bool {
		if s := value.(agentSettings); id == s.native && s.dir == dir {
			out = append(out, agentSessionSummary{ID: s.native, CWD: dir, Title: s.about.title, CreatedMs: s.about.created, UpdatedMs: s.about.updated})
		}
		return true
	})
	return out
}

// find knows the folder of a session, and so where to look, only from the
// choices once saved for it.
func (h *acpTranscripts) find(id string) (agentSessionSummary, bool) {
	saved, ok := h.a.store.settings.Load(id)
	if !ok {
		return agentSessionSummary{}, false
	}
	dir := saved.(agentSettings).dir
	sessions, old, err := h.listed(context.Background(), dir)
	i := slices.IndexFunc(sessions, func(s agentSessionSummary) bool { return s.ID == id })
	if i >= 0 {
		return sessions[i], true
	}
	// An agent that does not answer has not lost the session.
	return agentSessionSummary{ID: id, CWD: dir}, old || err != nil
}

// opened begins the conversation of a new session. That of a forked one is a
// copy of its source's.
func (h *acpTranscripts) opened(s, from *acpSession) {
	t := &transcript{}
	h.mu.Lock()
	defer h.mu.Unlock()
	if from != nil {
		if source := h.open[from.nativeID()]; source != nil {
			t = source.copy()
		}
	}
	h.keep(s.nativeID(), t)
}

// replay takes in the conversation the agent repeats, until the returned
// function is called with the outcome.
func (h *acpTranscripts) replay(id string) func(error) {
	t := &transcript{replaying: true, sent: h.sent(id)}
	latest := 0
	for _, p := range t.sent {
		latest = max(latest, p.turn)
	}
	h.mu.Lock()
	h.keep(id, t)
	h.mu.Unlock()
	return func(err error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		t.prompted()
		t.end(0)
		t.turns = max(t.turns, latest) // the agent may have left out some
		t.replaying = false
		if err != nil && h.open[id] == t {
			h.drop(id)
		}
	}
}

// A sentPrompt is one that was sent from here, and the turn it began.
type sentPrompt struct {
	turn   int
	digest string
}

// sent are the prompts of a session, and of those it was forked from, in order.
func (h *acpTranscripts) sent(id string) (out []sentPrompt) {
	h.a.mu.Lock()
	if s := h.a.sessions[id]; s != nil {
		id = s.ID
	}
	h.a.mu.Unlock()
	h.a.store.linksMu.Lock()
	defer h.a.store.linksMu.Unlock()
	until := int64(math.MaxInt64)
	for range 8 {
		links, err := h.a.store.messageLinks(context.Background(), id)
		if err != nil {
			h.a.log("could not read the prompts of a session: " + err.Error())
			return out
		}
		var own []sentPrompt
		for _, link := range links {
			turn, _ := strconv.Atoi(strings.TrimPrefix(link.native, "turn-"))
			if link.turn == "" && turn > 0 && link.sent <= until {
				own = append(own, sentPrompt{turn, link.digest})
			}
		}
		out = append(own, out...)
		saved, _ := h.a.store.settings.Load(id)
		about := agentRecord{}
		if s, ok := saved.(agentSettings); ok {
			about = s.about
		}
		if id, until = about.fork, min(until, about.created); id == "" {
			break
		}
	}
	return out
}

// drop is called with mu held. What is in order is in open as well.
func (h *acpTranscripts) drop(id string) {
	delete(h.open, id)
	h.order = slices.DeleteFunc(h.order, func(old string) bool { return old == id })
}

// keep is called with mu held.
func (h *acpTranscripts) keep(id string, t *transcript) {
	h.open[id] = t
	h.order = append(slices.DeleteFunc(h.order, func(old string) bool { return old == id }), id)
	h.a.mu.Lock()
	defer h.a.mu.Unlock()
	idle := 0
	for _, old := range slices.Backward(slices.Clone(h.order)) {
		s, t := h.a.sessions[old], h.open[old]
		if old == id || s != nil && s.Loaded || t != nil && t.replaying {
			continue
		}
		if idle++; t == nil || idle > keptTranscripts {
			h.drop(old)
		}
	}
}

// followed tells whether the session has had a run here. Of a conversation that
// the agent only repeats, neither times nor usage are known, so whoever looks
// for those need not have it loaded.
func (p *Provider) followed(native string) bool {
	if p.acp == nil {
		return true
	}
	h, ok := p.acp.history.(*acpTranscripts)
	if !ok {
		return true
	}
	h.a.mu.Lock()
	s := h.a.sessions[native]
	if s != nil {
		native = s.nativeID()
	}
	h.a.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.open[native]
	return t != nil && t.followed
}

func (h *acpTranscripts) messages(ctx context.Context, s *acpSession) ([]obj, error) {
	h.mu.Lock()
	t := h.open[s.nativeID()]
	fresh := t != nil && !t.replaying && (s.Loaded || t.read >= s.UpdatedMs)
	h.mu.Unlock()
	if !fresh {
		if err := h.a.openSession(ctx, s, false); err != nil {
			return nil, err
		}
		h.mu.Lock()
		t = h.open[s.nativeID()]
		h.mu.Unlock()
		if t == nil {
			return nil, errors.New("the conversation is gone")
		}
	}
	if err := h.date(ctx, s, t); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return t.messages(), nil
}

// date gives the messages sent and seen here their times: a replay has none.
func (h *acpTranscripts) date(ctx context.Context, s *acpSession, t *transcript) error {
	h.mu.Lock()
	dated := t.dated
	h.mu.Unlock()
	if dated {
		return nil
	}
	h.a.store.linksMu.Lock()
	links, err := h.a.store.messageLinks(ctx, s.ID)
	h.a.store.linksMu.Unlock()
	if err != nil {
		return err
	}
	sent := map[string]int64{}
	for _, link := range links {
		sent[link.native] = link.sent
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t.dated, t.read = true, s.UpdatedMs
	for _, m := range t.items {
		if m.created == 0 {
			m.created = sent[m.id]
		}
	}
	return nil
}

func (h *acpTranscripts) remove(ctx context.Context, s *acpSession) error {
	if err := h.a.call(ctx, "session/delete", acp.SessionID{SessionID: s.nativeID()}, nil); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop(s.nativeID())
	delete(h.lists, s.Directory) // it names the session, as may the answer to come
	return nil
}

// forget leaves nothing of the session behind, where the agent lets it.
func (h *acpTranscripts) forget(ctx context.Context, id string) {
	if h.a.can.Session.Delete != nil {
		_ = h.a.call(ctx, "session/delete", acp.SessionID{SessionID: id}, nil)
	}
}

func (h *acpTranscripts) begin(ctx context.Context, s *acpSession, id, text string, input obj) error {
	by := s.settings()
	h.a.mu.Lock()
	if live := h.a.sessions[s.ID]; live != nil {
		by = live.settings() // what loading the session has confirmed
	}
	h.a.mu.Unlock()
	h.mu.Lock()
	t := h.open[s.nativeID()]
	if t == nil {
		h.mu.Unlock()
		return errors.New("the session is not open")
	}
	t.ask(text, time.Now().UnixMilli())
	t.by, t.running, t.followed = by, true, true
	native := t.last().id
	h.mu.Unlock()
	if id == "" {
		return nil
	}
	link := promptLink(id, text, input)
	link.native = native
	return h.a.store.recordLink(ctx, s.ID, link)
}

func (h *acpTranscripts) end(s *acpSession, failure *agentFailure) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.open[s.nativeID()]; t != nil {
		now := time.Now().UnixMilli()
		if failure != nil {
			// A run without an answer has none that could carry the reason.
			t.answer("", false, now).failure = failure
		}
		t.end(now)
	}
}

// entry adds the update to the conversation. The agent need not name the
// message, so the update gets the name it has in the conversation.
func (h *acpTranscripts) entry(s *acpSession, u *acp.Update) storedMessage {
	h.a.mu.Lock()
	active := s.Active
	h.a.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.open[s.nativeID()]
	if t == nil || !t.replaying && !active {
		return storedMessage{}
	}
	now := time.Now().UnixMilli()
	if t.replaying {
		now = 0
	}
	u.MessageID = t.add(u, now)
	if u.Kind == acp.UsageUpdate && h.a.cli.usage != nil {
		if usage, ok := h.a.cli.usage(u.Meta); ok {
			t.count(usage)
		}
	}
	entry := storedMessage{id: u.MessageID}
	if p := t.call(u.ID); p != nil {
		entry.diff = p.diff
	}
	return entry
}

// transcript is one conversation. Its messages are named after their place in
// it, turn-2 for a prompt and turn-2-1 for the first answer to it, so that the
// same conversation read again has the same names.
type transcript struct {
	items     []*transcriptMessage
	turns     int
	answers   int // in the latest turn
	spoken    string
	asking    bool         // the last update was a part of a prompt
	asked     string       // the agent's own name of that prompt
	sent      []sentPrompt // those a replay may still repeat
	replaying bool
	running   bool
	followed  bool // a run of it was seen here
	dated     bool
	read      int64         // the session's last change when it was read
	by        agentSettings // what answers the running turn
	used      acpUsage      // of the latest turn, so far
	counted   acpUsage      // as much of it as the messages have
}

type transcriptMessage struct {
	id, role           string
	created, completed int64
	by                 agentSettings
	usage              acpUsage
	failure            *agentFailure
	parts              []*transcriptPart
}

type transcriptPart struct {
	kind string // text, reasoning or tool
	text strings.Builder

	// of a tool call
	message, call, name, status, diff string
	files                             []any // that the diff is about
	input                             any
	started, ended                    int64
}

// acpUsage counts tokens. Input leaves out those read from the cache.
type acpUsage struct{ Input, Output, Reasoning, CacheRead, CacheWrite int64 }

func (u acpUsage) plus(o acpUsage, sign int64) acpUsage {
	return acpUsage{u.Input + sign*o.Input, u.Output + sign*o.Output, u.Reasoning + sign*o.Reasoning, u.CacheRead + sign*o.CacheRead, u.CacheWrite + sign*o.CacheWrite}
}

func (t *transcript) last() *transcriptMessage {
	if len(t.items) == 0 {
		return nil
	}
	return t.items[len(t.items)-1]
}

func (t *transcript) copy() *transcript {
	out := &transcript{turns: t.turns, answers: t.answers, dated: t.dated, read: t.read}
	for _, m := range t.items {
		message := *m
		message.parts = nil
		for _, p := range m.parts {
			part := &transcriptPart{kind: p.kind, message: p.message, call: p.call, name: p.name, status: p.status, diff: p.diff, input: p.input, started: p.started, ended: p.ended}
			part.text.WriteString(p.text.String())
			message.parts = append(message.parts, part)
		}
		out.items = append(out.items, &message)
	}
	return out
}

// ask begins a turn.
func (t *transcript) ask(text string, now int64) {
	if t.running || t.replaying {
		t.end(now) // when an earlier turn ended is known then, or not at all
	}
	t.turns++
	t.answers, t.spoken, t.used, t.counted = 0, "", acpUsage{}, acpUsage{}
	m := &transcriptMessage{id: "turn-" + strconv.Itoa(t.turns), role: "user", created: now}
	m.write("text", text)
	t.items = append(t.items, m)
}

// repeated finds a text among the prompts still to be repeated.
func (t *transcript) repeated(text string) int {
	digest := handoffDigest(strings.TrimSpace(text))
	return slices.IndexFunc(t.sent, func(p sentPrompt) bool { return p.turn >= t.turns && p.digest == digest })
}

// prompted is called when a repeated prompt is complete. One that was sent from
// here gets its old name, which the agent's leaving out others does not change.
func (t *transcript) prompted() {
	if !t.replaying || !t.asking {
		return
	}
	t.asking = false
	if i := t.repeated(t.last().text()); i >= 0 {
		t.turns = t.sent[i].turn
		t.last().id = "turn-" + strconv.Itoa(t.turns)
		t.sent = t.sent[i+1:]
	}
}

func (t *transcript) end(now int64) {
	t.running = false
	m := t.last()
	if m == nil || m.role != "assistant" || m.completed != 0 {
		return
	}
	m.completed = now
	for _, p := range m.parts {
		if p.kind == "tool" && p.ended == 0 && p.status != "completed" {
			p.status, p.ended = "failed", now
		}
	}
}

// answer is the assistant message that goes on. Text after a tool call starts
// another one, as does another name of the agent's own.
func (t *transcript) answer(name string, talks bool, now int64) *transcriptMessage {
	m := t.last()
	if m != nil && m.role == "assistant" {
		called := m.parts != nil && m.parts[len(m.parts)-1].kind == "tool"
		if !talks || !called && (name == "" || t.spoken == "" || name == t.spoken) {
			return m
		}
		m.completed = now
	}
	t.answers++
	next := &transcriptMessage{id: fmt.Sprintf("turn-%d-%d", t.turns, t.answers), role: "assistant", created: now, by: t.by}
	if m != nil && m.role == "user" && m.created != 0 {
		// The agent has been at it since the prompt. Its first word is not when
		// it began, or the time to that word would always be none.
		next.created = m.created
	}
	t.items = append(t.items, next)
	t.count(t.used)
	return next
}

// count gives the latest message what the turn used since the one before it.
func (t *transcript) count(used acpUsage) {
	t.used = used
	if m := t.last(); m != nil && m.role == "assistant" {
		m.usage = m.usage.plus(used, 1).plus(t.counted, -1)
		t.counted = used
	}
}

// add returns the name of the message the update belongs to.
func (t *transcript) add(u *acp.Update, now int64) string {
	switch u.Kind {
	case acp.UserChunk:
		if !t.replaying {
			return "" // the prompt that was just sent
		}
		text := u.Content.Text()
		// A prompt that was stopped before any answer is followed by the next.
		// An agent that names neither leaves only the text to tell them apart.
		if t.asking && (u.MessageID != t.asked || u.MessageID == "" && text != "" && t.repeated(t.last().text()) >= 0) {
			t.prompted()
		}
		if !t.asking {
			t.ask("", 0)
			t.asking, t.asked = true, u.MessageID
		}
		t.last().write("text", text)
		return ""
	case acp.ThoughtChunk, acp.MessageChunk, acp.ToolStart:
		t.prompted()
	}
	switch u.Kind {
	case acp.ThoughtChunk, acp.MessageChunk:
		text := u.Content.Text()
		if text == "" {
			return ""
		}
		kind := "text"
		if u.Kind == acp.ThoughtChunk {
			kind = "reasoning"
		}
		m := t.answer(u.MessageID, true, now)
		t.spoken = u.MessageID
		m.write(kind, text)
		return m.id
	case acp.ToolStart:
		m := t.answer("", false, now)
		p := &transcriptPart{kind: "tool", message: m.id, call: u.ID, name: acpToolName(u), started: now}
		m.parts = append(m.parts, p)
		p.report(u, now)
		return m.id
	case acp.ToolUpdate:
		if p := t.call(u.ID); p != nil {
			p.report(u, now)
			return p.message
		}
	}
	return ""
}

// call is the tool call of that ID in the latest turn.
func (t *transcript) call(id string) *transcriptPart {
	for _, m := range slices.Backward(t.items) {
		for _, p := range m.parts {
			if id != "" && p.call == id {
				return p
			}
		}
		if m.role == "user" {
			break
		}
	}
	return nil
}

func (m *transcriptMessage) text() (out string) {
	for _, p := range m.parts {
		if p.kind == "text" {
			out += p.text.String()
		}
	}
	return out
}

func (m *transcriptMessage) write(kind, text string) {
	if len(m.parts) == 0 || m.parts[len(m.parts)-1].kind != kind {
		m.parts = append(m.parts, &transcriptPart{kind: kind})
	}
	m.parts[len(m.parts)-1].text.WriteString(text)
}

// report takes over what an update says. It leaves out what did not change.
func (p *transcriptPart) report(u *acp.Update, now int64) {
	if u.RawInput != nil {
		p.input = u.RawInput
	}
	if u.Status != "" {
		p.status = u.Status
	}
	if text := acpToolText(u); text != "" {
		p.text.Reset()
		p.text.WriteString(text)
	}
	if diff := contentDiff(u.Content); diff != "" {
		p.diff, p.files = diff, contentFiles(u.Content)
	}
	if p.status == "completed" || p.status == "failed" {
		p.ended = now
	}
}

// messages are the ones an OpenCode server would answer with.
func (t *transcript) messages() []obj {
	out := []obj{}
	for _, m := range t.items {
		content := []any{}
		for i, p := range m.parts {
			if p.kind != "tool" {
				content = append(content, obj{"type": p.kind, "id": fmt.Sprintf("%s-part-%d", m.id, i), "text": p.text.String()})
				continue
			}
			state := obj{"input": p.input, "status": "running"}
			switch p.status {
			case "completed":
				state["status"], state["output"] = "completed", p.text.String()
			case "failed":
				state["status"], state["error"] = "error", p.text.String()
			default:
				if text := p.text.String(); text != "" {
					state["output"] = text
				}
			}
			if p.diff != "" {
				state["metadata"] = obj{"diff": p.diff, "files": p.files}
			}
			if times := acpTimes("start", p.started, "end", p.ended); len(times) > 0 {
				state["time"] = times
			}
			content = append(content, obj{"type": "tool", "id": p.call, "name": p.name, "state": state})
		}
		item := obj{"id": m.id, "type": m.role, "text": "", "content": content, "time": acpTimes("created", m.created, "completed", m.completed)}
		if m.role == "assistant" {
			if provider, id := splitModelID(m.by.model); provider != "" {
				item["model"] = obj{"providerID": provider, "id": id, "variant": m.by.thinking}
			}
			if m.by.mode != "" {
				item["agent"] = m.by.mode
			}
			if m.failure != nil {
				item["finish"], item["error"] = m.failure.finish, m.failure.obj()
			} else if !t.running || t.last() != m {
				item["finish"] = "stop"
			}
			if u := m.usage; u != (acpUsage{}) {
				item["tokens"] = obj{"input": u.Input, "output": u.Output, "reasoning": u.Reasoning,
					"cache": obj{"read": u.CacheRead, "write": u.CacheWrite}, "total": u.Input + u.Output + u.Reasoning + u.CacheRead + u.CacheWrite}
			}
		}
		out = append(out, item)
	}
	return out
}

func acpTimes(from string, start int64, to string, end int64) obj {
	times := obj{}
	if start > 0 {
		times[from] = start
	}
	if end > 0 {
		times[to] = end
	}
	return times
}

// contentDiff writes the changed files of a tool call as a unified diff.
func contentDiff(content acp.Content) string {
	var out strings.Builder
	for _, item := range content {
		if item.IsDiff() && item.OldText != item.NewText {
			out.WriteString(fileDiff(item.Path, item.OldText, item.NewText, 3))
		}
	}
	return out.String()
}

// contentFiles are the files that a tool call changes. ACP has the two texts of
// each and no count of lines.
func contentFiles(content acp.Content) (out []any) {
	for _, item := range content {
		if !item.IsDiff() || item.OldText == item.NewText {
			continue
		}
		file := changedFile{Path: item.Path, What: fileChanged}
		if item.OldText == "" {
			file.What = fileAdded
		}
		before, after := textLines(item.OldText), textLines(item.NewText)
		if same, ok := commonLines(before, after); ok {
			file.count(len(after)-same, len(before)-same)
		}
		out = append(out, file.native())
	}
	return out
}

// commonLines is how many lines two texts have in common, in their order. ok is
// false when it would take too long to tell.
func commonLines(a, b []string) (n int, ok bool) {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b, n = a[1:], b[1:], n+1
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b, n = a[:len(a)-1], b[:len(b)-1], n+1
	}
	if len(a)*len(b) > 1<<20 {
		return 0, false
	}
	row := make([]int, len(b)+1) // the answer for a so far and the first lines of b
	for _, x := range a {
		corner := 0
		for j, y := range b {
			above := row[j+1]
			if row[j+1] = max(above, row[j]); x == y {
				row[j+1] = corner + 1
			}
			corner = above
		}
	}
	return n + row[len(b)], true
}

// fileDiff shows everything between the first and the last changed line as one
// hunk, with up to so many lines around it.
func fileDiff(path, before, after string, around int) string {
	lines := func(text string) []string {
		if text == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	a, b := lines(before), lines(after)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	from, rest := max(0, head-around), min(around, tail)
	span := func(total int) string {
		n := total - tail + rest - from
		if n == 0 {
			return "0,0"
		}
		return fmt.Sprintf("%d,%d", from+1, n)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n@@ -%s +%s @@\n", path, path, span(len(a)), span(len(b)))
	for _, part := range []struct {
		mark  string
		lines []string
	}{{" ", a[from:head]}, {"-", a[head : len(a)-tail]}, {"+", b[head : len(b)-tail]}, {" ", a[len(a)-tail : len(a)-tail+rest]}} {
		for _, line := range part.lines {
			out.WriteString(part.mark + line + "\n")
		}
	}
	return out.String()
}
