package progress

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var kinds = func() map[string]string {
	names := map[string]string{
		"shell": "shell bash exec exec_command shell_command run_command run_shell_command command terminal monitor powershell",
		"edit":  "edit edit_file write write_file write_to_file create_file apply_patch apply_diff patch multiedit str_replace notebook_edit notebookedit replace_file_content multi_replace_file_content delete_file rm_file",
		"read":  "read read_file view view_file cat grep grep_search ripgrep rg glob find find_files search search_files codebase_search list ls list_dir list_files",
		"web":   "webfetch web_fetch websearch web_search fetch fetch_url search_web read_url_content open_url",
		"agent": "subagent task agent spawn_agent invoke_subagent delegate dispatch_agent",
		"plan":  "todowrite todo_write todo todos ez_plan update_plan update_steps taskcreate taskupdate",
		"ask":   "question ask askuserquestion ask_user_question request_user_input",
	}
	out := map[string]string{}
	for kind, list := range names {
		for _, name := range strings.Fields(list) {
			out[name] = kind
		}
	}
	return out
}()

// kindOf sorts a tool by its name: shell, edit, read, web, agent, plan, ask,
// mcp or tool.
func kindOf(name string) string {
	lower := strings.ToLower(name)
	if kind := kinds[lower]; kind != "" {
		return kind
	}
	if strings.HasPrefix(lower, "mcp_") || strings.ContainsAny(lower, ".:/") {
		return "mcp"
	}
	return "tool"
}

// signature tells equal calls apart from others.
func signature(name string, input map[string]any) string {
	raw, err := json.Marshal(input) // sorts the keys
	if err != nil {
		return ""
	}
	h := fnv.New64a()
	_, _ = h.Write(raw)
	return fmt.Sprintf("%s\x00%x", name, h.Sum64())
}

func relative(dir, path string) string {
	switch {
	case dir == "":
		return path
	case path == dir:
		return "."
	}
	return strings.TrimPrefix(path, dir+"/")
}

var pathKeys = []string{"path", "file_path", "filePath", "notebook_path", "target_file"}

func path(dir string, input map[string]any) string {
	for _, key := range pathKeys {
		if p := text(input[key]); p != "" {
			return relative(dir, p)
		}
	}
	return ""
}

var patched = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete) File: (.+)$`)

// files are the files an edit names, in its order.
func files(dir string, input map[string]any) []string {
	var out []string
	add := func(name string) {
		if name = clip(relative(dir, strings.TrimSpace(name)), maxText); name != "" && !slices.Contains(out, name) && len(out) < maxFiles {
			out = append(out, name)
		}
	}
	add(path(dir, input))
	for _, key := range []string{"patchText", "patch", "input", "diff"} {
		for _, m := range patched.FindAllStringSubmatch(text(input[key]), -1) {
			add(m[1])
		}
	}
	return out
}

// places are the files an agent says a call works on, beside its input. An agent
// ez-code knows only over ACP names its inputs as it likes.
func places(dir string, data map[string]any) []string {
	var out []string
	for _, v := range list(object(data["metadata"])["locations"]) {
		if name := clip(relative(dir, strings.TrimSpace(text(object(v)["path"]))), maxText); name != "" && !slices.Contains(out, name) && len(out) < maxFiles {
			out = append(out, name)
		}
	}
	return out
}

// target says in a few words what a call works on.
func target(dir string, input map[string]any) string {
	if words := list(input["command"]); len(words) > 0 {
		return command(dir, words)
	}
	if line := text(input["command"]); line != "" {
		return firstCommand(dir, line)
	}
	where := path(dir, input)
	if pattern := text(input["pattern"]); pattern != "" {
		return clip(pattern+" "+where, maxText)
	}
	if where != "" {
		return clip(where, maxText)
	}
	if changed := files(dir, input); len(changed) > 0 {
		if len(changed) > 1 {
			return clip(fmt.Sprintf("%s 외 %d개", changed[0], len(changed)-1), maxText)
		}
		return changed[0]
	}
	if address := text(input["url"]); address != "" {
		return clip(plainURL(address), maxText)
	}
	for _, key := range []string{"query", "description", "title", "subject", "prompt", "question", "name", "id"} {
		if v := text(input[key]); v != "" {
			return clip(v, maxText)
		}
	}
	if questions := list(input["questions"]); len(questions) > 0 {
		return clip(text(object(questions[0])["question"]), maxText)
	}
	return ""
}

// plainURL is the part of a web address that names the page. Anything else has
// no target: what does not read as host and path may hold a password.
func plainURL(address string) string {
	scheme, rest, ok := strings.Cut(address, "://")
	if !ok {
		scheme, rest = "", address
	}
	u, err := url.Parse("https://" + rest)
	if err != nil || u.Host == "" || scheme != "" && scheme != "http" && scheme != "https" {
		return ""
	}
	if scheme != "" {
		scheme += "://"
	}
	return scheme + u.Host + u.EscapedPath()
}

func command(dir string, words []any) string {
	var out []string
	for _, w := range words {
		out = append(out, text(w))
	}
	// A shell that runs one script: the script is what matters.
	if len(out) == 3 && strings.HasPrefix(out[1], "-") && strings.HasSuffix(out[1], "c") {
		return firstCommand(dir, out[2])
	}
	return clip(strings.Join(out, " "), maxText)
}

func firstCommand(dir, script string) string {
	first, more := "", false
	for line := range strings.Lines(script) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if first != "" {
			more = true
			break
		}
		first = line
	}
	// The session works in its folder anyway.
	if dir != "" {
		if rest, ok := strings.CutPrefix(first, "cd "+dir); ok {
			if after, ok := strings.CutPrefix(rest, " && "); ok {
				first = after
			} else if sub, ok := strings.CutPrefix(rest, "/"); ok {
				first = "cd " + sub
			}
		}
	}
	if more {
		first += " …"
	}
	return clip(first, maxText)
}

// Item is an entry of the agent's plan.
type Item struct {
	Text   string `json:"text"`
	Status string `json:"status" ts:"'pending' | 'in_progress' | 'completed' | 'cancelled'"`
}

func (i Item) open() bool { return i.Status == "pending" || i.Status == "in_progress" }

func items(entries []any) []Item {
	var out []Item
	for _, v := range entries {
		e := object(v)
		item := Item{Text: clip(text(e["content"]), maxText), Status: text(e["status"])}
		if item.Text == "" || !item.open() && item.Status != "completed" && item.Status != "cancelled" {
			continue
		}
		if out = append(out, item); len(out) == maxItems {
			break
		}
	}
	return out
}
