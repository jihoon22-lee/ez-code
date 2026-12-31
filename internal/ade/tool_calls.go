package ade

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// toolCall names one use of a tool, as a question about it does.
type toolCall struct{ session, message, id string }

// calledTool is what is known of one: its name, the file it is given or the
// command, the folder that starts in, all of which a question gives in parts
// only, and what the user let it do this once.
type calledTool struct {
	tool, path       string
	command, workdir string
	texts            []string // in the input of a tool that nobody here knows
	cut              bool     // what it was given is not all in here
	agent            string   // whose model used it (calledBy)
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

// calledWith is what a tool was called with, and by which agent. The plugin sends
// the command of a shell tool with its question. All else, and that without the
// plugin or after a restart, is in the message, which Native has written by the
// time it asks. With an error Native did not tell this time.
func (p *Provider) calledWith(ctx context.Context, call toolCall) (calledTool, error) {
	known := p.calls.get(call)
	if known.read && known.agent != "" || p.Protocol != protocolOpenCodeV2 || call.id == "" || !historyMessageID(call.message) {
		return known, nil
	}
	message, err := p.nativeMessage(ctx, call.session, call.message)
	if nativeStatus(err) == http.StatusNotFound {
		return known, nil // nor will it the next time
	} else if err != nil {
		return known, err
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
			either := path != "" && other != "" && path != other
			if either {
				path, other = "", "" // nobody here knows which one it takes
			}
			p.calls.change(call, func(known *calledTool) {
				known.tool, known.path, known.cut, known.read = name, cmp.Or(path, other), either, input != nil
			})
		default:
			texts, whole := textsIn(input)
			p.calls.change(call, func(known *calledTool) {
				known.tool, known.texts, known.workdir, known.cut, known.read = name, texts, startIn(input), !whole, input != nil
			})
		}
	}
	return p.calls.get(call), nil
}

// The names of a tool's inputs are its own, so words in them have to tell what an
// input is.
var (
	inputWords = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+`)
	fileWords  = []string{"path", "paths", "filepath", "file", "files", "filename", "dir", "directory", "folder", "cwd", "workdir"}
	startWords = []string{"cwd", "workdir", "dir", "directory", "folder"} // where a tool starts
)

func inputNamed(name string, words []string) bool {
	return slices.ContainsFunc(inputWords.FindAllString(name, -1), func(word string) bool { return slices.Contains(words, strings.ToLower(word)) })
}

// startIn is the folder that a tool is told to start in, or "".
func startIn(input any) string {
	given, _ := input.(obj)
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if folder := str(given[name]); folder != "" && inputNamed(name, startWords) {
			return folder
		}
	}
	return ""
}

// textsIn are the texts in what a tool is given, the names in there too, and the
// address of a file also as its path. What stands under the name of a file or
// folder begins with "./" when nothing else says that it is one. whole is false
// when there is more than is looked through for the folders of Projects.
func textsIn(input any) (texts []string, whole bool) {
	left := 64 << 10
	var walk func(value any, file bool)
	walk = func(value any, file bool) {
		switch value := value.(type) {
		case string:
			if left -= len(value); left < 0 {
				return
			}
			texts = append(texts, value)
			if plain, err := url.PathUnescape(value); err == nil && plain != value {
				texts = append(texts, plain)
			}
			if file && value != "" && wholePath(value) == "" && !strings.Contains(value, "://") {
				texts = append(texts, "./"+value)
			}
		case []any:
			for _, item := range value {
				walk(item, file)
			}
		case []string:
			for _, item := range value {
				walk(item, file)
			}
		case obj:
			for _, name := range slices.Sorted(maps.Keys(value)) {
				walk(name, false)
				walk(value[name], inputNamed(name, fileWords))
			}
		}
	}
	walk(input, false)
	return texts, left >= 0
}

// shown is a call for a card, or nil when it cannot be shown as it is.
func (known calledTool) shown() *attentionCall {
	input := cmp.Or(known.command, known.path)
	if input == "" || !attentionText(input) || !attentionText(known.workdir) {
		return nil
	}
	return &attentionCall{known.tool, visibleText(input), visibleText(known.workdir)}
}
