package ade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// A message can take a while to get to Claude Code: the process has to start
// first, and hooks of the user's run then. So the chat holds it, the request
// that brought it waits only for what goes wrong at once, and from then on the
// session tells how it goes.

// claudeQueued is a message from ez-code. A chat has it in held until its
// process gets it, and then in queue until that takes it up.
type claudeQueued struct {
	uuid          string
	text, written string // written is what the user wrote; the text can have files in it
	files         []any  // the images, for the conversation
	content       []obj  // for Claude Code
	command       bool
	button        bool // ez-code's own command for a summary; an ID of a client's could look like its
	typed         bool // a command that the user wrote in the input (nativePromptOptions.Typed)
	link          *agentMessageLink

	stopped  bool       // the user does not want it sent any more
	accepted bool       // the request was told that the session has it
	fate     chan error // what the request is told
}

const (
	// The Daemon gives a request 20 seconds and does not know then whether the
	// message was sent.
	claudePatience = 5 * time.Second
	// Hooks that begin a session can fetch a repository or build it.
	claudeStartLimit = 5 * time.Minute
	// A stop that is not answered for so long will not be.
	claudeStopLimit = 10 * time.Second
	// A process reads at once, also while it works.
	claudeWriteLimit = 30 * time.Second
)

// submit hands a message over and returns what went wrong with it, as far as
// that shows soon.
func (a *claudeAdapter) submit(c *claudeChat, q *claudeQueued) error {
	q.fate = make(chan error, 1)
	a.mu.Lock()
	c.held = append(c.held, q)
	// An existing worker can have just settled its last message, but
	// still be about to pick up the next one. Hand off under the same lock.
	first := !c.delivering
	c.delivering = true
	a.mu.Unlock()
	if first {
		go a.deliver(c)
	}
	select {
	case err := <-q.fate:
		return err
	case <-time.After(a.patience):
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Contains(c.held, q) {
		return <-q.fate
	}
	if !q.accepted {
		if c.proc == nil {
			a.notice(c, "info", "Claude Code를 시작하는 중입니다. SessionStart Hook이 있으면 오래 걸릴 수 있습니다. 시작되면 메시지를 보냅니다.")
		}
		a.accept(c, q)
	}
	return nil
}

// accept answers the request before the message is sent. The Daemon expects a
// run then. Called with a.mu held.
func (a *claudeAdapter) accept(c *claudeChat, q *claudeQueued) {
	q.accepted = true
	q.fate <- nil
	a.expect(c, q)
}

// expect begins the run of a message that is still held, unless one goes on.
func (a *claudeAdapter) expect(c *claudeChat, q *claudeQueued) {
	if !c.running() {
		a.begin(c)
		c.run.held, c.run.text = true, q.text
	}
}

// deliver sends the messages of a chat, one after the other.
func (a *claudeAdapter) deliver(c *claudeChat) {
	for {
		a.mu.Lock()
		if len(c.held) == 0 {
			c.delivering = false
			a.mu.Unlock()
			return
		}
		q := c.held[0]
		if q.accepted && !q.stopped {
			a.expect(c, q)
		}
		a.mu.Unlock()
		a.settle(c, q, a.hand(c, q))
	}
}

// settle tells what became of a message: the request, if that still waits, or
// the session.
func (a *claudeAdapter) settle(c *claudeChat, q *claudeQueued, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c.held = slices.DeleteFunc(c.held, func(o *claudeQueued) bool { return o == q })
	if err != nil && (q.stopped || a.ctx.Err() != nil) {
		err = errClaudeStopped
	}
	switch {
	case !q.accepted:
		if err != nil {
			a.notice(c, "error", claudeReason(err))
		}
		q.fate <- err
		return
	case err == nil:
		return
	case q.stopped:
		a.unsent(c, q)
	case err == errClaudeDenied:
		q.stopped = true
		a.notice(c, "info", claudeReason(err)+"\n"+clippedText(q.text, 200))
	default:
		a.notice(c, "error", "메시지를 보내지 못했습니다: "+claudeReason(err)+"\n"+clippedText(q.text, 200))
	}
	if c.run == nil {
		a.begin(c)
	} else if !c.run.held {
		return // the run is about another message
	}
	c.run.stopped = q.stopped
	c.run.outcome, c.run.failure = "failed", claudeFailure("not_sent", claudeReason(err), 0)
	a.end(c)
}

func (a *claudeAdapter) unsent(c *claudeChat, q *claudeQueued) {
	a.notice(c, "info", "중단하면서 대기하던 메시지를 보내지 않았습니다.\n"+clippedText(q.text, 200))
}

// hand brings a message to the process of its chat, and that one up before.
// While a process starts, other requests can change the chat: it gets the
// settings and the rules of the moment it is ready.
func (a *claudeAdapter) hand(c *claudeChat, q *claudeQueued) error {
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.mu.Lock()
	if c.halt = cancel; q.stopped {
		a.mu.Unlock()
		return errClaudeStopped
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		c.halt = nil
		a.mu.Unlock()
	}()
	if q.command && !q.button && !q.typed {
		if err := a.permitted(ctx, c, q); err != nil {
			return err
		}
	}
	ctx, over := context.WithTimeout(ctx, a.startLimit) // from when the user has answered
	defer over()
	err := a.sync(c)
	if err == nil {
		err = a.elsewhere(ctx, c)
	}
	if err != nil {
		return claudeTooSlow(err)
	}
	c.op.Lock()
	defer c.op.Unlock()
	p, err := a.running(ctx, c)
	if p == nil && err == nil {
		c.op.Unlock()
		p, err = a.begun(ctx, c)
		c.op.Lock()
		if err == nil {
			// Nothing is sent in a mode that is not certain.
			if err = a.adjust(ctx, c, p); err != nil {
				a.close(c)
			}
		}
	}
	if err == nil {
		// Claude Code may move the file of the chat; its folder here is kept
		// with the settings, which one from a terminal has none of yet.
		a.mu.Lock()
		settings := c.settings
		a.mu.Unlock()
		if _, known := a.store.settings.Load(c.id); !known {
			err = a.store.saveSettings(ctx, settings)
		}
	}
	if err == nil && q.link != nil {
		// Text files go along as text of the message.
		err = a.store.recordLink(ctx, c.id, *q.link)
	}
	if err == nil {
		err = a.send(c, p, q)
		if err == errClaudeDeaf {
			// A partial line made this process unusable. It is stopping.
			// Do not give a retry to it while it still appears in c.proc.
			<-p.done
		}
	}
	return claudeTooSlow(err)
}

func claudeTooSlow(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errClaudeSlow
	}
	return err
}

func (a *claudeAdapter) send(c *claudeChat, p *claudeProcess, q *claudeQueued) error {
	message := obj{"type": "user", "uuid": q.uuid, "session_id": c.id, "parent_tool_use_id": nil, "origin": obj{"kind": "human"},
		"message": obj{"role": "user", "content": q.content}}
	if !q.command {
		// As it was written: "/" at the start is no command and "@" no file.
		message["client_composed"] = true
	}
	a.mu.Lock()
	if q.stopped {
		a.mu.Unlock()
		return errClaudeStopped
	}
	if c.proc != p || p.ended() {
		a.mu.Unlock()
		return errClaudeGone
	}
	// Claude can acknowledge a line before Write returns. Publish the
	// queue entry now, but let gone wait for the outcome of this write.
	p.sending = make(chan struct{})
	c.queue = append(c.queue, q)
	c.last = time.Now()
	a.mu.Unlock()
	err := p.write(message)
	a.mu.Lock()
	defer a.mu.Unlock()
	close(p.sending)
	p.sending = nil
	if err != nil {
		c.queue = slices.DeleteFunc(c.queue, func(o *claudeQueued) bool { return o == q })
	} else if c.title == "" && !q.button {
		c.title = claudeTitle(q.text)
		a.titled(c)
	}
	return err
}

func (a *claudeAdapter) prompt(w http.ResponseWriter, r *http.Request, command bool) {
	c := a.session(w, r)
	if c == nil {
		return
	}
	var body obj
	if err := decodeBodyJSON(r, &body); err != nil {
		claudeSay(w, http.StatusBadRequest, "invalid json")
		return
	}
	id := str(body["id"])
	uuid := claudeUUID(id)
	if id == "" {
		uuid = claudeNewID()
	}
	text, files, err := agentPrompt(body, command, agentMedia{Image: true}, false)
	if err == nil && uuid == "" {
		err = errNativeInput
	}
	if err == nil && command {
		if name := claudeNamed(text); name == claudeLoop {
			err = claudeRefusal("반복 작업은 ez-code의 예약으로 만드세요. Claude Code의 /loop는 세션을 닫으면 알리지 않고 멈춥니다.")
		} else if slices.Contains(claudeHidden, name) {
			err = claudeRefusal("/" + name + " 명령은 터미널의 Claude Code에서 실행하세요.")
		}
	}
	if err != nil {
		claudeSay(w, http.StatusBadRequest, claudeReason(err))
		return
	}
	if !a.settingsOf(c).matches(body) {
		rejectAgentSelection(w)
		return
	}
	q := &claudeQueued{uuid: uuid, text: text, written: str(body["text"]), command: command, typed: command && body["typed"] == true}
	if text != "" {
		q.content = append(q.content, obj{"type": "text", "text": text})
	}
	for i, f := range files {
		q.content = append(q.content, obj{"type": "image", "source": obj{"type": "base64", "media_type": f["mimeType"], "data": f["data"]}})
		q.files = append(q.files, obj{"type": "image", "id": fmt.Sprintf("%s-file-%d", uuid, i), "name": "image", "mime": f["mimeType"]})
	}
	if summary := attachmentSummary(body); summary != "" && id != "" {
		q.link = &agentMessageLink{public: id, native: id, attachments: summary, digest: handoffDigest(strings.TrimSpace(text)), sent: time.Now().UnixMilli()}
	}
	if err := a.submit(c, q); err != nil {
		// Nothing was sent. A conflict or a server error would leave that open.
		claudeSay(w, http.StatusBadRequest, claudeReason(err))
		return
	}
	writeAgentAccepted(w, c.id, body)
}

// claudeNamed is the name of a command that is written like this.
func claudeNamed(text string) string {
	if fields := strings.Fields(text); len(fields) > 0 {
		return strings.TrimPrefix(fields[0], "/")
	}
	return ""
}

// permitted asks the user before a command goes out that they did not write
// themselves. Claude Code asks about none that is sent to it. Its own, which have
// no file, let nothing run unasked.
func (a *claudeAdapter) permitted(ctx context.Context, c *claudeChat, q *claudeQueued) error {
	name, dir := claudeNamed(q.text), a.where(c)
	list, over := context.WithTimeout(ctx, time.Minute)
	a.commandsIn(list, dir) // so that it is known which are its own
	over()
	files, builtin := a.skillFiles(dir, name)
	a.mu.Lock()
	allowed := builtin || slices.Contains(c.skills, name)
	a.mu.Unlock()
	if allowed {
		return nil
	}
	card, payload := &claudeCard{on: []any{claudeRunning(visibleText(clippedText(q.text, 2000)))}}, obj{"action": "스킬 실행"}
	card.add("스킬 실행", "/"+name)
	card.add("보내는 내용", q.text)
	card.skill(files)
	payload["save"] = claudeSkillWords(name)
	if card.into(payload); card.problem != "" {
		return claudeRefusal("/" + name + " 명령을 보내지 않았습니다: " + card.problem + ".")
	}
	asked := &claudeAsked{id: "claude-" + token()[:16], kind: "permission"}
	asked.reply = func(answer pendingAttentionAnswer) obj {
		if allowed = answer.Action == "once" || answer.Action == "always"; answer.Action == "always" {
			c.skills = append(c.skills, name)
		}
		return nil
	}
	a.mu.Lock()
	if !q.accepted {
		a.accept(c, q)
	}
	a.open(c, asked.id, asked, payload)
	a.mu.Unlock()
	defer context.AfterFunc(ctx, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.drop(c, asked.id)
	})()
	if a.await(c, asked.id, asked); !allowed {
		return errClaudeDenied
	}
	return nil
}

const claudeCompact = "/compact"

// compact has the conversation summarized, as the command does.
func (a *claudeAdapter) compact(c *claudeChat) error {
	if err := a.idle(c); err != nil {
		return err
	}
	if err := a.sync(c); err != nil {
		return err
	}
	a.mu.Lock()
	empty := c.draft() && c.source == ""
	a.mu.Unlock()
	if empty {
		return errClaudeEmpty
	}
	return a.submit(c, &claudeQueued{uuid: claudeNewID()[:32] + claudeMark, text: claudeCompact, written: claudeCompact, command: true, button: true,
		content: []obj{{"type": "text", "text": claudeCompact}}})
}

// interrupt stops the run and what waits behind it, a start included.
func (a *claudeAdapter) interrupt(c *claudeChat) error {
	a.mu.Lock()
	p, working := c.proc, c.working()
	for _, q := range c.held {
		q.stopped = true
	}
	if c.halt != nil {
		c.halt()
	}
	if working && c.run != nil {
		c.run.stopped = true
	}
	a.mu.Unlock()
	if p == nil || !working {
		return nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, a.stopLimit)
	defer cancel()
	answered := make(chan error, 1)
	go func() { // it can also be stuck in what is written to it
		_, err := p.ask(ctx, obj{"subtype": "interrupt", "cancel_queued": true})
		answered <- err
	}()
	select {
	case err := <-answered:
		if err == nil || errors.Is(err, errClaudeGone) {
			return nil
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
	case <-ctx.Done():
	}
	a.mu.Lock()
	p.halted = true
	a.notice(c, "warning", "Claude Code가 중단 요청에 답하지 않아 프로세스를 종료했습니다. 대화는 남아 있으며, 다음 메시지를 보내면 이어 갑니다.")
	a.mu.Unlock()
	p.sub.stop()
	<-p.done
	return nil
}
