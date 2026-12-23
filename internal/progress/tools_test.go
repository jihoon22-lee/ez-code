package progress

import "testing"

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

func TestKind(t *testing.T) {
	for name, want := range map[string]string{
		"shell": "shell", "Bash": "shell", "exec_command": "shell",
		"edit": "edit", "apply_patch": "edit", "MultiEdit": "edit", "write_file": "edit",
		"read": "read", "Grep": "read", "glob": "read",
		"webfetch": "web", "web_search": "web", "websearch": "web",
		"subagent": "agent", "Task": "agent", "spawn_agent": "agent",
		"todowrite": "plan", "TodoWrite": "plan", "update_plan": "plan",
		"question": "ask", "AskUserQuestion": "ask",
		"github.get_issue": "mcp", "mcp__github__get_issue": "mcp", "fs.read_file": "mcp",
		"execute": "tool", "my_tool": "tool", "": "tool",
	} {
		if got := kindOf(name); got != want {
			t.Errorf("kindOf(%q) = %q, want %q", name, got, want)
		}
	}
}
