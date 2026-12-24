package ade

import (
	"testing"

	"ez-code/internal/acp"
)

func TestOMPOwnCommand(t *testing.T) {
	const tool = "mcp__ez_code_surface_ez_tasks"
	for command, own := range map[string]bool{
		tool:                      true,
		tool + " --help":          true,
		tool + " --task 2":        true,
		tool + ` -j '{"task":2}'`: true,
		tool + ` --json='{"query":"a; b | c $(d) @e =@f"}'`:              true,
		tool + ` --query "two words" --status=todo`:                      true,
		tool + " -j '{\n  \"task\": 2\n}'\n":                             true,
		tool + " - <<'JSON'\n{\"task\":2}\nJSON":                         true,
		tool + " - <<'EOF'\n$(whoami) `id`\n\nEOF\n":                     true,
		"mcp__ez_code_surface_ez_note_write --text 'It is'\"'\"'s done'": true,

		"":                                         false,
		"ls":                                       false,
		"\n\n":                                     false,
		"mcp__ez_code_surface_other":               false,
		"mcp__someone_else_ez_tasks":               false,
		"PATH=. " + tool:                           false,
		"./" + tool:                                false,
		tool + " ; ls":                             false,
		tool + "\nls":                              false,
		tool + " && ls":                            false,
		tool + " | tee x":                          false,
		tool + " > x":                              false,
		tool + " &":                                false,
		tool + " --query $HOME":                    false,
		tool + ` --query "$(id)"`:                  false,
		tool + " --query `id`":                     false,
		tool + ` --query "a\"; ls #"`:              false,
		tool + ` --query a\ b`:                     false,
		tool + " --query *":                        false,
		tool + " --query ~/x":                      false,
		tool + " --query 'open":                    false,
		tool + " # note":                           false,
		tool + " @/etc/passwd":                     false,
		tool + " --json @/etc/passwd":              false,
		tool + " '--json=@/etc/passwd'":            false,
		tool + " - < /etc/passwd":                  false,
		tool + " - <<JSON\n$(id)\nJSON":            false,
		tool + " - <<'JSON'\n{}\nJSON\nls":         false,
		tool + " - <<'JSON'\n{}\nJSON\nls\nJSON":   false,
		tool + " - <<'JSON'\n{}\nJSON\r\nls\nJSON": false,
		tool + " - <<'JSON' | sh\n{}\nJSON":        false,
		tool + " - <<'JSON'\n{}":                   false,
		tool + " <<'A' <<'B'\nA\nls\nB":            false,
		"ls <<'JSON'\n" + tool + "\nJSON":          false,
	} {
		if got := ompOwnCommand(command); got != own {
			t.Errorf("%q: %v", command, got)
		}
	}
	for _, input := range []any{nil, tool, obj{"command": tool, "env": obj{"PATH": "."}}, obj{"command": tool, "cwd": "/"}, obj{"command": []any{tool}}} {
		if ompOwnCall(&acp.Update{ToolCall: acp.ToolCall{RawInput: input}}) {
			t.Errorf("%v is taken for a plain call", input)
		}
	}
}

// A call of ez-code's own tool is allowed this once and the user hears nothing
// of it. Whatever else the agent asks about, or offers, is for the user.
func TestOMPOwnToolsNeedNoPermission(t *testing.T) {
	r := newOMPRecorder(t)
	r.launch()
	r.session("s1", nil)
	const command = `mcp__ez_code_surface_ez_tasks -j '{"task":2}'`
	once, always, no := obj{"optionId": "yes", "kind": "allow_once"}, obj{"optionId": "forever", "kind": "allow_always"}, obj{"optionId": "no", "kind": "reject_once"}
	ask := func(command string, options ...obj) {
		r.cli.ask("perm", "session/request_permission", obj{"sessionId": "s1", "options": options,
			"toolCall": obj{"toolCallId": "call_" + token(), "title": "Run", "kind": "execute", "rawInput": obj{"command": command}}})
	}
	ask(command, always, no, once)
	if outcome := object(object(r.cli.awaitReply()["result"])["outcome"]); outcome["optionId"] != "yes" {
		t.Errorf("answered %v", outcome)
	}
	for _, tc := range []struct {
		command string
		options []obj
	}{
		{command + "; ls", []obj{once, no}},
		{command, []obj{always, no}},
		{command, []obj{once, {"optionId": "also", "kind": "allow_once"}, no}},
	} {
		ask(tc.command, tc.options...)
		var asked []AttentionRequest
		r.wait("the question", func() bool {
			asked, _ = r.p.attentionRequests(t.Context())
			return len(asked) == 1
		})
		if err := r.p.replyAttention(t.Context(), asked[0], AttentionReply{Action: "reject"}); err != nil {
			t.Fatal(err)
		}
		r.cli.awaitReply()
	}
}
