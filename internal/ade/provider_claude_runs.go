package ade

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// claudeArgs is how every `claude` is started.
var claudeArgs = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
	"--include-partial-messages", "--permission-prompt-tool", "stdio"}

// claudeProcess is one `claude` and the protocol on its pipes: a JSON message
// on each line, among them requests that either side makes of the other.
type claudeProcess struct {
	sub     *gatedSubprocess
	chat    *claudeChat // nil for one that only answers questions
	hello   obj         // what it said of itself
	words   *nativeLogBuffer
	started int64
	done    chan struct{} // closed when all it said was dealt with

	writeLimit time.Duration
	writing    sync.Mutex
	broken     bool // a partial line was written, guarded by writing

	mu      sync.Mutex
	next    int
	waiting map[string]chan claudeReply   // nil once the process has gone
	calls   map[string]context.CancelFunc // of ez-code's tools
	refusal string                        // why it would not start, in its own words

	// Guarded by claudeAdapter.mu.
	shells   map[string]*claudeStarted // the commands that have not ended, by their call
	sending  chan struct{}             // non-nil until the pending prompt write is settled
	launch   claudeLaunch              // what it runs with now
	standard string                    // the mode the process began with, and for a chat that of the user's own settings
	cost     float64                   // so far, those before it included
	greeted  bool                      // its first turn has begun
	unlike   bool                      // it runs with something else than the user's settings say
	guards   []string                  // the tools that rules of others than ez-code ask about, nil when not known
	halted   bool                      // it did not answer a stop
	planned  bool                      // the user was told where to plan what repeats
}

type claudeReply struct {
	body obj
	err  error
}

// claudeFrame is what every message has. Its other fields depend on the type.
type claudeFrame struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Request   obj    `json:"request"`
	Response  struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
		Response  obj    `json:"response"`
		Error     string `json:"error"`
	} `json:"response"`
}

// start runs a `claude` and waits until it answers.
func (a *claudeAdapter) start(ctx context.Context, dir string, args []string, chat *claudeChat) (*claudeProcess, error) {
	p := &claudeProcess{chat: chat, words: &nativeLogBuffer{max: 4 << 10}, started: time.Now().UnixMilli(), writeLimit: a.writeLimit,
		done: make(chan struct{}), waiting: map[string]chan claudeReply{}, calls: map[string]context.CancelFunc{}, shells: map[string]*claudeStarted{}}
	sub, err := a.spawn(append(slices.Clone(claudeArgs), args...), dir, io.MultiWriter(a.logs, p.words))
	if err != nil {
		return nil, err
	}
	p.sub = sub
	go a.read(p)
	hello, err := p.request(ctx, obj{"subtype": "initialize", "hooks": claudeHooks}) // answered after those for the start
	if err != nil {
		sub.stop()
		<-p.done
		if why := p.lastWords(); why != "" && errors.Is(err, errClaudeGone) {
			err = claudeRefusal("Claude Code: " + why)
		}
		return nil, err
	}
	delete(hello, "account") // who is signed in is not ez-code's business
	p.hello, p.standard = hello, cmp.Or(str(hello["current_permission_mode"]), claudeMode(claudeManual))
	return p, nil
}

// lastWords is why the process ended, as far as it said.
func (p *claudeProcess) lastWords() string {
	p.mu.Lock()
	why := p.refusal
	p.mu.Unlock()
	if why == "" {
		lines := strings.Split(strings.TrimSpace(terminalText(p.words.Text())), "\n")
		why = strings.TrimSpace(lines[len(lines)-1])
	}
	return clippedText(strings.TrimPrefix(why, "Error: "), 500)
}

func (a *claudeAdapter) read(p *claudeProcess) {
	defer close(p.done)
	in := bufio.NewReaderSize(p.sub.stdout, 256<<10)
	garbage := false
	for {
		line, _, _, err := claudeReadLine(in)
		if len(line) > 0 {
			var f claudeFrame
			if claudeDecode(line, &f) == nil && f.Type != "" {
				a.frame(p, &f, line)
			} else if !garbage {
				garbage = true
				a.log("wrote a line that is not a message")
			}
		}
		if err != nil {
			break
		}
	}
	p.mu.Lock()
	for _, ch := range p.waiting {
		close(ch)
	}
	p.waiting = nil
	for _, stop := range p.calls {
		stop()
	}
	clear(p.calls)
	p.mu.Unlock()
	if p.chat == nil {
		return
	}
	<-p.sub.exited
	a.gone(p)
}

func (a *claudeAdapter) frame(p *claudeProcess, f *claudeFrame, line []byte) {
	switch f.Type {
	case "control_response":
		p.mu.Lock()
		ch := p.waiting[f.Response.RequestID]
		delete(p.waiting, f.Response.RequestID)
		p.mu.Unlock()
		if ch == nil {
			return
		}
		reply := claudeReply{body: f.Response.Response}
		if f.Response.Subtype == "error" {
			reply.err = claudeRefusal("Claude Code: " + f.Response.Error)
		}
		ch <- reply
	case "control_request":
		// Some come while initialize is still waiting for its answer.
		a.request(p, f.RequestID, f.Request)
	case "control_cancel_request":
		a.withdraw(p, f.RequestID)
	case "keep_alive":
	default:
		if f.Type == "result" {
			p.refused(line)
		}
		if p.chat != nil {
			a.event(p, f, line)
			if f.Type == "user" { // it can tell of a command that failed
				a.asksAgain(p)
			}
		}
	}
}

// refused keeps the reason of a process that ends instead of answering.
func (p *claudeProcess) refused(line []byte) {
	var r struct {
		Startup string   `json:"startup_failure_reason"`
		Errors  []string `json:"errors"`
	}
	if claudeDecode(line, &r) == nil && r.Startup != "" {
		p.mu.Lock()
		p.refusal = cmp.Or(strings.Join(r.Errors, " "), r.Startup)
		p.mu.Unlock()
	}
}

// ended reports that nothing more comes from the process.
func (p *claudeProcess) ended() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waiting == nil
}

func (p *claudeProcess) write(message obj) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	p.writing.Lock()
	defer p.writing.Unlock()
	if p.broken {
		return errClaudeGone
	}
	if in, ok := p.sub.stdin.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = in.SetWriteDeadline(time.Now().Add(p.writeLimit))
	}
	if _, err = p.sub.stdin.Write(append(raw, '\n')); errors.Is(err, os.ErrDeadlineExceeded) {
		// It has a part of the line. Nothing that follows could be read.
		p.broken = true
		go p.sub.stop()
		return errClaudeDeaf
	} else if err != nil {
		return errClaudeGone
	}
	return nil
}

// ask makes a request that a process answers at once, whatever it does.
func (p *claudeProcess) ask(ctx context.Context, request obj) (obj, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return p.request(ctx, request)
}

func (p *claudeProcess) request(ctx context.Context, request obj) (obj, error) {
	ch := make(chan claudeReply, 1)
	p.mu.Lock()
	if p.waiting == nil {
		p.mu.Unlock()
		return nil, errClaudeGone
	}
	p.next++
	id := fmt.Sprintf("ez_%d", p.next)
	p.waiting[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiting, id)
		p.mu.Unlock()
	}()
	if err := p.write(obj{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return nil, err
	}
	select {
	case reply, ok := <-ch:
		if !ok {
			return nil, errClaudeGone
		}
		return reply.body, reply.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// answer replies to a request of the process.
func (p *claudeProcess) answer(id string, body obj) {
	_ = p.write(obj{"type": "control_response", "response": obj{"subtype": "success", "request_id": id, "response": body}})
}

func (p *claudeProcess) refuse(id, why string) {
	_ = p.write(obj{"type": "control_response", "response": obj{"subtype": "error", "request_id": id, "error": why}})
}

// claudeLaunch is what the user chose for a chat, as a process gets it.
type claudeLaunch struct {
	model, effort, mode string
	rules               string // permission rules for this process alone, as JSON
}

// Called with a.mu held.
func (a *claudeAdapter) wants(c *claudeChat) claudeLaunch {
	_, model := splitModelID(c.settings.model)
	return claudeLaunch{model: model, effort: c.settings.thinking, mode: c.settings.mode}
}

// running is the process of a chat, ready to go on with its settings, or nil
// when one has to be started. Called with c.op held.
func (a *claudeAdapter) running(ctx context.Context, c *claudeChat) (*claudeProcess, error) {
	if err := a.sync(c); err != nil {
		return nil, err
	}
	a.mu.Lock()
	p, busy := c.proc, c.busy()
	// Somebody may have gone on with the chat elsewhere, which this process does
	// not know. It would take up where it was itself, and the rest be lost.
	stale := p != nil && (p.unlike || c.log.continued(p.started))
	a.mu.Unlock()
	if p == nil {
		return nil, nil
	}
	if !stale || busy {
		err := a.adjust(ctx, c, p)
		if err == nil || busy {
			return p, err
		}
	}
	a.close(c) // what cannot be changed in it, a new one starts with
	return nil, nil
}

// begun starts a process for a chat that has none. It knows all of the
// transcript, but not yet the settings (adjust).
func (a *claudeAdapter) begun(ctx context.Context, c *claudeChat) (*claudeProcess, error) {
	if problem := a.signedOut(); problem != "" {
		if a.checkSignIn(ctx); a.signedOut() != "" {
			return nil, claudeRefusal(problem)
		}
	}
	if err := claudeFolder(a.where(c)); err != nil {
		return nil, err
	}
	if a.cut(c) {
		return nil, errClaudeCut
	}
	if err := a.makeRoom(c); err != nil {
		return nil, err
	}
	defer func() {
		a.mu.Lock()
		c.opening = false
		a.mu.Unlock()
	}()
	return a.launch(ctx, c)
}

// cut reports whether a process ended before it wrote down the first message.
// Claude Code then takes the ID of the chat neither for a new nor for an old one.
func (a *claudeAdapter) cut(c *claudeChat) bool {
	begun := a.transcript(c.id) != ""
	a.mu.Lock()
	defer a.mu.Unlock()
	return begun && (c.draft() || len(c.log.entries) == 0)
}

// continued reports whether another program has written into the transcript
// since then.
func (l *claudeLog) continued(since int64) bool {
	return slices.ContainsFunc(l.entries, func(e *claudeEntry) bool {
		return !e.live && e.at > since && (e.kind == claudeAnswer || e.kind == claudeUser)
	})
}

// launch starts the process of a chat. Of the settings it gets only the model.
// The mode is not given, so that the process says which one it would have by
// itself, and rules given at the start cannot be taken back.
func (a *claudeAdapter) launch(ctx context.Context, c *claudeChat) (*claudeProcess, error) {
	a.mu.Lock()
	want, resumed := a.wants(c), c.source != "" || !c.draft()
	var args []string
	switch {
	case c.source != "":
		args = append(args, "--resume="+c.source, "--fork-session", "--session-id="+c.id)
		if c.until != "" {
			args = append(args, "--resume-session-at="+c.until)
		}
	case c.draft():
		args = append(args, "--session-id="+c.id)
	default:
		args = append(args, "--resume="+c.id)
	}
	cost, known := c.log.spent, a.catalog.mode
	a.mu.Unlock()
	if want.model != "" {
		args = append(args, "--model="+want.model)
	}
	if !useProjectConfig(a.cfg) {
		args = append(args, "--setting-sources=user")
	}
	// Another chat gets no work done here. Its user asks here for that.
	args = append(args, "--settings", `{"crossSessionInbound":"refuse"}`, "--disallowedTools="+strings.Join(claudePlanners, ","))
	if a.bridge != nil {
		args = append(args, "--mcp-config", claudeToolsConfig)
	}
	dir := a.where(c)
	p, err := a.start(ctx, dir, args, c)
	if err != nil {
		return nil, err
	}
	if err := a.ruled(ctx, c, p); err != nil {
		p.sub.stop()
		return nil, err
	}
	// It may begin in another mode than the user's own settings say: that of the
	// repository, or the one for plans, which comes back with a chat. And the
	// user may have changed them since they were read: only of a mode that lets
	// nothing happen unasked is what was read then enough to call it the user's.
	user := ""
	if known == p.standard && (known == claudeMode(claudeManual) || known == claudePlan) {
		user = known
	}
	if want.mode != claudeDefault {
		user = ""
	} else if user == "" && !resumed { // for the others adjust does it
		if user, err = a.userMode(ctx); err != nil {
			user = "" // then the mode is shown as what it is
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.ended() {
		return nil, errClaudeGone
	}
	p.launch.model, p.launch.mode, p.standard = want.model, claudeModeName(p.standard, user), user
	a.commands[dir] = claudeCommandsOf(p.hello)
	c.proc, p.cost = p, cost
	if c.last = time.Now(); !resumed && c.settings.mode == claudeDefault && p.launch.mode != claudeDefault {
		a.stays(c, p)
	}
	if v := str(p.hello["claude_code_version"]); v != a.version && a.told != v {
		a.told = v
		a.notice(c, "warning", "Claude Code가 "+v+"(으)로 바뀌었습니다. 버전 확인 상태를 갱신하려면 Provider를 다시 시작하세요.")
	}
	return p, nil
}

// stays keeps the mode that the process of a new chat has by itself, and shows
// it. Called with a.mu held.
func (a *claudeAdapter) stays(c *claudeChat, p *claudeProcess) {
	mode := p.launch.mode
	a.notice(c, "warning", "Claude Code가 이 폴더에서 ‘"+cmp.Or(claudeModeTexts[mode], mode)+"’ 모드로 시작했습니다. "+claudeModeEffects[mode])
	a.shift(c, mode)
}

// userMode reads the mode of the user's own settings again. What was read
// before must not decide what a chat may do: the user may have changed it.
func (a *claudeAdapter) userMode(ctx context.Context) (string, error) {
	a.probing.Lock()
	defer a.probing.Unlock()
	p, err := a.start(ctx, a.neutral, claudeQuiet, nil)
	if err != nil {
		a.log("the user's mode: %v", err)
		return "", errClaudeMode
	}
	p.sub.stop()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.catalog.mode = p.standard
	return p.standard, nil
}

// ruled gives a process the permission rules of its chat, and asks for those of
// others.
func (a *claudeAdapter) ruled(ctx context.Context, c *claudeChat, p *claudeProcess) error {
	a.mu.Lock()
	raw, _ := json.Marshal(c.rules(a.bridge != nil))
	rules, have := string(raw), p.launch.rules
	a.mu.Unlock()
	if rules != have {
		if _, err := p.ask(ctx, obj{"subtype": "apply_flag_settings", "settings": obj{"permissions": json.RawMessage(raw)}}); err != nil {
			return err
		}
	}
	// Whatever keeps it from telling, the turn goes on. Then a question that
	// ez-code's own rule leads to may have another reason as well.
	telling, enough := context.WithTimeout(ctx, 3*time.Second)
	defer enough()
	settings, _ := p.ask(telling, obj{"subtype": "get_settings"})
	a.mu.Lock()
	p.launch.rules, p.guards = rules, claudeGuards(settings)
	a.mu.Unlock()
	return nil
}

// adjust gives a running process what changed since. The rules come first: they
// are to hold whatever becomes of the rest.
func (a *claudeAdapter) adjust(ctx context.Context, c *claudeChat, p *claudeProcess) error {
	if err := a.ruled(ctx, c, p); err != nil {
		return err
	}
	a.mu.Lock()
	want, have := a.wants(c), p.launch
	a.mu.Unlock()
	if want.mode == claudeDefault && have.mode != claudeDefault {
		mode, err := a.userMode(ctx)
		if err != nil {
			return err
		}
		a.mu.Lock()
		p.standard = mode
		a.mu.Unlock()
	}
	if want.rules = have.rules; want == have {
		return nil
	}
	if want.model != have.model {
		if _, err := p.ask(ctx, obj{"subtype": "set_model", "model": cmp.Or[any](want.model, "default")}); err != nil {
			return err
		}
	}
	if want.mode != have.mode {
		if _, err := p.ask(ctx, obj{"subtype": "set_permission_mode", "mode": p.mode(want.mode)}); err != nil {
			return err
		}
	}
	if want.effort != have.effort {
		settings := obj{"effortLevel": nil}
		if want.effort != "" {
			settings["effortLevel"] = want.effort
		}
		if _, err := p.ask(ctx, obj{"subtype": "apply_flag_settings", "settings": settings}); err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if want.mode == have.mode {
		want.mode = p.launch.mode // Claude Code may have changed it meanwhile
	}
	if want.effort == "" && have.effort != "" {
		p.unlike = true // now it is that of the model, whatever the user has set
	}
	p.launch = want
	return nil
}

// mode is a mode in Claude Code's words, as it is for this process.
func (p *claudeProcess) mode(name string) string { return cmp.Or(claudeMode(name), p.standard) }

// elsewhere refuses a chat that another Claude Code has open, as the user's
// terminal. Both would write on from the same place, and whoever continues the
// chat later finds only what one of them did. The chat's own process is on the
// list as well, by its number or that of a program it started.
func (a *claudeAdapter) elsewhere(ctx context.Context, c *claudeChat) error {
	a.mu.Lock()
	draft, own := c.draft(), 0
	if c.proc != nil {
		own = c.proc.sub.pid
	}
	a.mu.Unlock()
	if draft {
		return nil
	}
	raw, err := a.run(ctx, "agents", "--json")
	var open []struct {
		PID     int    `json:"pid"`
		Session string `json:"sessionId"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &open)
	}
	if err != nil {
		a.log("list of running sessions: %v", err)
		return ctx.Err()
	}
	for _, other := range open {
		if other.Session != c.id {
			continue
		}
		if group, err := syscall.Getpgid(other.PID); own == 0 || err != nil || group != own {
			return errClaudeElsewhere
		}
	}
	return nil
}

// How long a process may take to end by itself: the user's hooks for the end
// of a session run then.
const claudeGrace = 10 * time.Second

// close ends the process of a chat and waits for it. Called with c.op held.
func (a *claudeAdapter) close(c *claudeChat) {
	a.mu.Lock()
	p := c.proc
	a.mu.Unlock()
	if p == nil {
		return
	}
	_ = p.sub.stdin.Close()
	select {
	case <-p.sub.exited:
	case <-time.After(claudeGrace):
	}
	p.sub.stop()
	<-p.done
}

func claudeNewID() string {
	hex := token()
	return hex[:8] + "-" + hex[8:12] + "-4" + hex[13:16] + "-a" + hex[17:20] + "-" + hex[20:32]
}

// gone settles what a process left when it ended, for whatever reason.
func (a *claudeAdapter) gone(p *claudeProcess) {
	a.mu.Lock()
	// read has marked the process ended, so no new send can start.
	// A refused write is reported to its caller. Only messages actually
	// delivered to this process can leave a failed execution behind.
	if pending := p.sending; pending != nil {
		a.mu.Unlock()
		<-pending
		a.mu.Lock()
	}
	defer a.mu.Unlock()
	c := p.chat
	for id, q := range c.asked {
		if q.p == p {
			a.drop(c, id)
		}
	}
	if c.proc != p {
		return
	}
	c.proc = nil
	for _, t := range c.log.tasks {
		if t.ended == 0 {
			t.finish("killed", "")
			a.tell(c, t)
		}
	}
	working := c.working()
	c.queue = nil
	if working {
		a.begin(c)
		c.run.stopped = c.run.stopped || p.halted
		text := "실행 중에 Claude Code가 종료되었습니다."
		if why := p.lastWords(); why != "" {
			text += "\n" + why
		}
		c.run.outcome, c.run.failure = "failed", claudeFailure("process_exited", text, 0)
		a.end(c)
	}
}
