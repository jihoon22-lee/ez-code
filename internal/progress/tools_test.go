package progress

import (
	"slices"
	"strings"
	"testing"

	"ez-code/internal/redact"
)

func TestTarget(t *testing.T) {
	for _, c := range []struct {
		input map[string]any
		want  string
	}{
		{map[string]any{"command": "go test ./internal/auth"}, "go test ./internal/auth"},
		{map[string]any{"command": "cd /w && go test ./..."}, "go test ./..."},
		{map[string]any{"command": "cd /w/web && pnpm test"}, "cd web && pnpm test"},
		{map[string]any{"command": "\n# build first\nmake\nmake test\n"}, "make …"},
		{map[string]any{"command": []any{"bash", "-lc", "make test"}}, "make test"},
		{map[string]any{"command": []any{"git", "status"}}, "git status"},
		{map[string]any{"path": "/w/internal/a.go", "oldString": "x"}, "internal/a.go"},
		{map[string]any{"file_path": "/etc/hosts"}, "/etc/hosts"},
		{map[string]any{"filePath": "/w"}, "."},
		{map[string]any{"pattern": "TODO", "path": "/w/web"}, "TODO web"},
		{map[string]any{"pattern": "**/*.go"}, "**/*.go"},
		{map[string]any{"query": "go 1.27 notes"}, "go 1.27 notes"},
		{map[string]any{"url": "https://user:secret@go.dev/doc?token=abc#x"}, "https://go.dev/doc"},
		{map[string]any{"url": "go.dev/doc?token=abc"}, "go.dev/doc"},
		{map[string]any{"url": "user:secret@go.dev/doc"}, "go.dev/doc"},
		{map[string]any{"url": "https:user:secret@go.dev/doc"}, "go.dev/doc"},
		{map[string]any{"url": "//user:secret@go.dev/doc"}, ""},
		{map[string]any{"url": "ftp://user:secret@go.dev/doc"}, ""},
		{map[string]any{"url": "data:text/plain,secret"}, ""},
		{map[string]any{"description": "Read the parser", "prompt": "Long text"}, "Read the parser"},
		{map[string]any{"patchText": "*** Begin Patch\n*** Update File: internal/a.go\n@@\n*** Add File: b.go\n*** End Patch"}, "internal/a.go 외 1개"},
		{map[string]any{"questions": []any{map[string]any{"question": "How many?"}}}, "How many?"},
		{map[string]any{"id": "code-review"}, "code-review"},
		{map[string]any{"todos": []any{}}, ""},
		{map[string]any{"code": "await tools.x({})"}, ""},
		{nil, ""},
	} {
		if got := target("/w", c.input); got != c.want {
			t.Errorf("target(%v) = %q, want %q", c.input, got, c.want)
		}
	}
}

// An agent known only over ACP names the inputs of its tools as it likes. What
// a call works on stands beside them.
func TestFilesNamedBesideTheInput(t *testing.T) {
	at := func(paths ...string) map[string]any {
		var out []any
		for _, p := range paths {
			out = append(out, map[string]any{"path": p})
		}
		return map[string]any{"locations": out}
	}
	tr := New("/w")
	tr.Apply("session.execution.started", nil, 1)
	tr.Apply("session.tool.called", map[string]any{"id": "a", "name": "edit_file", "title": "File a.go", "input": map[string]any{"Path": "/w/a.go"}, "metadata": at("/w/a.go")}, 2)
	if tool := tr.Summary(Context{Status: "running", Now: 2}).Tool; tool == nil || tool.Target != "a.go" {
		t.Errorf("tool = %+v", tool)
	}
	tr.Apply("session.tool.success", map[string]any{"id": "a", "metadata": at("/w/a.go")}, 3)
	tr.Apply("session.tool.called", map[string]any{"id": "b", "name": "edit", "title": "Edit"}, 4)
	tr.Apply("session.tool.success", map[string]any{"id": "b", "metadata": at("/w/b.go", "/w/c.go")}, 5)
	tr.Apply("session.tool.called", map[string]any{"id": "c", "name": "read_file", "metadata": at("/w/d.go")}, 6)
	tr.Apply("session.tool.success", map[string]any{"id": "c", "metadata": at("/w/d.go")}, 7)
	if got := tr.Detail().Files; !slices.Equal(got, []string{"a.go", "b.go", "c.go"}) {
		t.Errorf("files = %q", got)
	}
}

func TestKind(t *testing.T) {
	for name, want := range map[string]string{
		"shell": "shell", "Bash": "shell", "exec_command": "shell",
		"edit": "edit", "apply_patch": "edit", "MultiEdit": "edit", "write_file": "edit",
		"read": "read", "Grep": "read", "glob": "read",
		"webfetch": "web", "web_search": "web", "websearch": "web",
		"subagent": "agent", "Task": "agent", "spawn_agent": "agent",
		"todowrite": "plan", "TodoWrite": "plan", "update_plan": "plan", "ez_plan": "plan",
		"question": "ask", "AskUserQuestion": "ask",
		"github.get_issue": "mcp", "mcp__github__get_issue": "mcp", "fs.read_file": "mcp",
		"execute": "tool", "my_tool": "tool", "": "tool",
	} {
		if got := kindOf(name); got != want {
			t.Errorf("kindOf(%q) = %q, want %q", name, got, want)
		}
	}
}

// Commands, messages and questions come from agents and servers, and end up in
// lists, the store and on phones.
func TestShownTextIsSafe(t *testing.T) {
	const secret = "hunter2hunter2"
	tr := New("/w")
	begin(tr, 100)
	apply(tr, 110, "session.notice", map[string]any{"level": "error", "message": "401 for api_key=" + secret})
	use(tr, 120, "m1", "c1", "shell", map[string]any{"command": "curl -H 'Authorization: token " + secret + "' https://a:" + secret + "@example.com"})
	apply(tr, 130, "session.retry.scheduled", map[string]any{"attempt": 1.0, "at": 900.0, "error": map[string]any{"message": "password: " + secret}})
	apply(tr, 140, "experimental.job.updated", map[string]any{"info": map[string]any{"kind": "shell", "id": "j1", "status": "running", "title": "serve --token " + secret}})
	summary := tr.Summary(Context{Now: 150, Status: "running", Asks: []Ask{{Kind: "question", Text: "Use " + strings.Repeat("password="+secret+" ", 200)}}})
	for what, got := range map[string]string{
		"tool": summary.Tool.Target, "note": summary.Note.Text, "ask": summary.Ask.Text, "job": tr.Detail().Jobs[0].Text,
		"retry": tr.Summary(Context{Now: 150, Status: "running"}).Wait.Text,
	} {
		if got == "" || strings.Contains(got, "hunter2") {
			t.Errorf("%s shows %q", what, got)
		}
	}

	for in, want := range map[string]string{
		"delete \u202egnp.exe":             "delete gnp.exe", // would read right to left
		"\u2066a\u2069 b\u200bc\ufeff":     "a bc",
		"red \x1b[31mtext\u009b0m\x00 end": "red [31mtext 0m end",
		"한 줄\r\n두 줄\u2028세 줄":              "한 줄 두 줄 세 줄",
		"bad \xff\xfe bytes":               "bad bytes",
	} {
		if got := clip(in, maxText); got != want {
			t.Errorf("clip(%q) = %q, want %q", in, got, want)
		}
	}
	// A character nobody sees does not hide a secret.
	for _, in := range []string{"pass\u200bword=" + secret, "ghp_a1B2a1B2a1B2\u2060a1B2a1B2a1B2", "Bear\u00ader " + secret} {
		if got := clip(in, maxText); !strings.Contains(got, redact.Mark) || strings.Contains(got, "hunter2") || strings.Contains(got, "a1B2") {
			t.Errorf("clip(%q) = %q", in, got)
		}
	}
	// Half a secret at the cut goes, text in a script without spaces stays.
	for _, before := range []string{strings.Repeat(" ", 8*maxText-9), strings.Repeat("\u200b", 9*maxText)} {
		if got := clip(before+"ghp_"+strings.Repeat("a1", 20), maxText); got != redact.Mark {
			t.Errorf("a late secret = %q", got)
		}
	}
	if got := clip("sent eyJ"+strings.Repeat("a1", 5*maxText)+".eyJhbGciOiJ.c2ln", maxText); got != "sent" {
		t.Errorf("a cut secret = %q", got)
	}
	if got := clip(strings.Repeat("質", 9*maxText), maxText); len([]rune(got)) != maxText {
		t.Errorf("a long text = %q", got)
	}
}
