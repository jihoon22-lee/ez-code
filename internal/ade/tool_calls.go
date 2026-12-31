package ade

import (
	"cmp"
	"context"
	"slices"
	"sync"
)

// toolCall names one use of a tool, as a question about it does.
type toolCall struct{ session, message, id string }

// calledTool is what is known of one: its name, the file it is given or the
// command and the folder that starts in, all of which a question gives in parts
// only, and what the user let it do this once.
type calledTool struct {
	tool, path       string
	command, workdir string
	agent            string // whose model used it (calledBy)
	read             bool
	// once are the Projects it may use, "" for folders nobody can tell. One call
	// can lead to more than one question: for the folder it starts in, and for
	// the command.
	once []string
}

// callMemory keeps the latest uses of tools that led to a question. All views
// of a Provider share it. Its methods can be called on nil.
type callMemory struct {
	mu    sync.Mutex
	calls map[toolCall]calledTool
	order []toolCall
}

const callsKept = 512

func (m *callMemory) get(call toolCall) calledTool {
	if m == nil {
		return calledTool{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	known := m.calls[call]
	known.once = slices.Clone(known.once)
	return known
}

func (m *callMemory) change(call toolCall, change func(*calledTool)) {
	if m == nil || call.id == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	known, found := m.calls[call]
	if !found {
		if m.calls == nil {
			m.calls = map[toolCall]calledTool{}
		}
		m.order = append(m.order, call)
		if len(m.order) > callsKept {
			delete(m.calls, m.order[0])
			m.order = slices.Delete(m.order, 0, 1)
		}
	}
	change(&known)
	m.calls[call] = known
}

// know keeps the command of a call of the shell tool.
func (m *callMemory) know(call toolCall, command, workdir string) {
	m.change(call, func(known *calledTool) {
		known.tool, known.command, known.workdir, known.read = "shell", command, workdir, true
	})
}

// allow lets one call use what the user was just asked about, besides what it
// may already. undo takes that back.
func (m *callMemory) allow(call toolCall, once ...string) (undo func()) {
	var added []string
	m.change(call, func(known *calledTool) {
		for _, target := range once {
			if !slices.Contains(known.once, target) {
				added = append(added, target)
			}
		}
		known.once = slices.Concat(known.once, added)
	})
	return func() {
		m.change(call, func(known *calledTool) {
			known.once = slices.DeleteFunc(slices.Clone(known.once), func(target string) bool { return slices.Contains(added, target) })
		})
	}
}

// calledWith is what a tool was called with. The plugin sends the command of a
// shell tool with its question. All else, and that without the plugin or after a
// restart, is in the message, which Native has written by the time it asks.
func (p *Provider) calledWith(ctx context.Context, call toolCall) calledTool {
	known := p.calls.get(call)
	if known.read || p.Protocol != protocolOpenCodeV2 || call.id == "" || !historyMessageID(call.message) {
		return known
	}
	message, err := p.nativeMessage(ctx, call.session, call.message)
	if err != nil {
		return known
	}
	p.calls.change(call, func(known *calledTool) { known.agent = str(message["agent"]) })
	for _, value := range rows(message["content"]) {
		part := object(value)
		if part["type"] != "tool" || str(part["id"]) != call.id {
			continue
		}
		// A tool of someone else's can have a "command" or a "path" too, and mean
		// another thing by it.
		name, input := str(part["name"]), object(object(part["state"])["input"])
		switch name {
		case "shell", "bash":
			if command := str(input["command"]); command != "" {
				p.calls.know(call, command, str(input["workdir"]))
			}
		case "read", "write", "edit", "glob", "grep", "list":
			path, other := str(input["path"]), str(input["filePath"])
			if path != "" && other != "" && path != other {
				break // nobody here knows which one it takes
			}
			p.calls.change(call, func(known *calledTool) {
				known.tool, known.path = name, cmp.Or(path, other)
				known.read = known.path != ""
			})
		}
	}
	return p.calls.get(call)
}

// shown is a call for a card, or nil when it cannot be shown as it is.
func (known calledTool) shown() *attentionCall {
	input := cmp.Or(known.command, known.path)
	if input == "" || !attentionText(input) || !attentionText(known.workdir) {
		return nil
	}
	return &attentionCall{known.tool, visibleText(input), visibleText(known.workdir)}
}
