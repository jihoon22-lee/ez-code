package ade

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"ez-code/internal/acp"
)

// shownCall is what the web gets of one call.
func shownCall(t *testing.T, part obj) conversationPart {
	t.Helper()
	p := &Provider{Config: Config{Protocol: "v2"}}
	m, ok := p.conversationMessage(obj{"id": "msg", "type": "assistant", "content": []any{part}}, true)
	if !ok || len(m.Parts) != 1 {
		t.Fatalf("the call is not in the message: %+v", m)
	}
	return m.Parts[0]
}

// changesOf writes down what a call changed as "add a.txt +2 -0", without the
// numbers when nobody said them, and the code its command ended with.
func changesOf(part conversationPart) string {
	var out []string
	for _, f := range part.Files {
		text := f.What + " " + f.Path
		if f.Added != nil && f.Deleted != nil {
			text += fmt.Sprintf(" +%d -%d", *f.Added, *f.Deleted)
		}
		out = append(out, text)
	}
	if part.Exit != nil {
		out = append(out, fmt.Sprintf("exit %d", *part.Exit))
	}
	return strings.Join(out, ", ")
}

// workOf writes down what each call of a conversation changed. Paths in dir are
// told from there.
func workOf(messages []obj, dir string) string {
	p := &Provider{Config: Config{Protocol: "v2"}}
	var out []string
	for _, raw := range messages {
		m, _ := p.conversationMessage(raw, true)
		for _, part := range m.Parts {
			if part.Kind == "tool" {
				out = append(out, part.Name+": "+strings.ReplaceAll(changesOf(part), dir+"/", ""))
			}
		}
	}
	return strings.Join(out, "\n")
}

// The results of OpenCode's own tools, recorded from the five pinned versions.
func TestChangedFilesOfOpenCode(t *testing.T) {
	raw, err := os.ReadFile("testdata/tool-results-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		Calls []struct {
			Versions []string
			Name     string
			State    obj
		}
	}
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	got, diffs := map[string][]string{}, map[string]string{}
	for _, call := range recorded.Calls {
		part := shownCall(t, obj{"type": "tool", "id": "call", "name": call.Name, "state": call.State})
		text := call.Name + ": " + changesOf(part)
		for _, v := range call.Versions {
			got[v] = append(got[v], text)
		}
		diffs[text] = part.Diff
	}
	patched := "patch: add src/added.txt +2 -0, change src/one.txt +1 -1, delete src/three.txt +0 -1, change src/five.txt +1 -1"
	want := []string{"edit: change src/one.txt +1 -1", "glob: ", "grep: ", patched, "read: ", "read: ", "read: ",
		"shell: exit 0", "shell: exit 3", "write: add src/new.txt +2 -0", "write: change src/two.txt"}
	for _, v := range []string{"2.2.5", "2.4.3", "2.5.1", "2.6.3", "2.6.7"} {
		if slices.Sort(got[v]); !slices.Equal(got[v], want) {
			t.Errorf("%s: %q, want %q", v, got[v], want)
		}
	}
	for text, diff := range map[string]string{
		"edit: change src/one.txt +1 -1": "--- src/one.txt\n+++ src/one.txt\n@@ -1,3 +1,3 @@\n alpha\n-beta\n+BETA\n gamma\n",
		"write: add src/new.txt +2 -0":   "--- /dev/null\n+++ src/new.txt\n@@ -0,0 +1,2 @@\n+n1\n+n2\n",
		"write: change src/two.txt":      "",
		patched: "--- /dev/null\n+++ src/added.txt\n@@ -0,0 +1,2 @@\n+added 1\n+added 2\n" +
			"--- src/one.txt\n+++ src/one.txt\n@@ -1,3 +1,3 @@\n-alpha\n+ALPHA\n BETA\n gamma\n" +
			"--- src/three.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-bye\n" +
			"--- /work/src/four.txt\n+++ src/five.txt\n@@ -1,2 +1,2 @@\n move me\n-please\n+thanks\n",
	} {
		if diffs[text] != diff {
			t.Errorf("diff of %q = %q, want %q", text, diffs[text], diff)
		}
	}
}

// What the results of Pi and OMP hold beside their text, as recorded from Pi
// 1.10.0 and 1.12.0 and OMP 19.8.0 and 19.8.14. Creating, deleting and moving
// are of OMP's other ways to edit; their form is that of its code.
func TestChangedFilesOfPiAndOMP(t *testing.T) {
	for name, c := range map[string]struct {
		tool, text, details string
		failed              bool
		want, diff          string
	}{
		"Pi, two places": {tool: "edit", text: "Successfully replaced 2 block(s) in one.txt.",
			details: `{"diff":"   1 a\n-  2 b\n+  2 B\n     ...\n","firstChangedLine":2,"patch":"--- one.txt\n+++ one.txt\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n@@ -149,2 +149,3 @@\n x\n-y\n+y1\n+y2\n"}`,
			want:    "change one.txt +3 -2", diff: "--- one.txt\n+++ one.txt\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n@@ -149,2 +149,3 @@\n x\n-y\n+y1\n+y2\n"},
		"Pi, a command that failed": {tool: "bash", text: "(no output)\n\nCommand exited with code 3", failed: true, want: "exit 3"},
		"Pi, a command without one": {tool: "bash", text: "Command timed out after 5 seconds", failed: true},
		"Pi, a text that says so":   {tool: "read", text: "Command exited with code 3"},
		"Pi, write":                 {tool: "write", text: "Successfully wrote to new.txt"},
		"OMP, two places in one file": {tool: "edit", text: "[one.txt]\n9:line 9",
			details: `{"diff":" 9|line 9\n-10|line 10\n+10|TEN\n+11|ELEVEN\n 11|line 11\n 149|line 149\n-150|line 150\n+151|150a\n+152|150b\n 151|line 151","firstChangedLine":10,"op":"update","path":"/work/one.txt","oldText":"…","newText":"…"}`,
			want:    "change /work/one.txt +4 -2",
			diff:    "--- /work/one.txt\n+++ /work/one.txt\n@@ -9,3 +9,4 @@\n line 9\n-line 10\n+TEN\n+ELEVEN\n line 11\n@@ -149,3 +150,4 @@\n line 149\n-line 150\n+150a\n+150b\n line 151\n"},
		"OMP, several files, one of them refused": {tool: "edit", text: "[a]",
			details: `{"diff":"…","perFileResults":[
			  {"path":"/work/a.txt","op":"update","diff":" 1|alpha\n-2|beta\n+2|BETA\n+3|extra\n 3|gamma","firstChangedLine":2},
			  {"path":"/work/b.txt","op":"create","diff":"+1|one\n+2|two"},
			  {"path":"/work/c.txt","op":"delete","diff":"-1|bye"},
			  {"path":"/work/new.txt","sourcePath":"/work/old.txt","move":"/work/new.txt","op":"update","diff":"-1|x\n+1|y|z"},
			  {"path":"/work/d.txt","diff":"","isError":true,"errorText":"Missing"},
			  {"path":"/work/e.txt","op":"create","diff":"","isError":true,"errorText":"It exists"},
			  {"path":"/work/same.txt","op":"update","diff":""}]}`,
			want: "change /work/a.txt +2 -1, add /work/b.txt +2 -0, delete /work/c.txt +0 -1, change /work/new.txt +1 -1",
			diff: "--- /work/a.txt\n+++ /work/a.txt\n@@ -1,3 +1,4 @@\n alpha\n-beta\n+BETA\n+extra\n gamma\n" +
				"--- /dev/null\n+++ /work/b.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n" +
				"--- /work/c.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-bye\n" +
				"--- /work/old.txt\n+++ /work/new.txt\n@@ -1,1 +1,1 @@\n-x\n+y|z\n"},
		"OMP, lines of another form":  {tool: "edit", details: `{"diff":"2#AB:beta","op":"update","path":"/work/a.txt"}`, want: "change /work/a.txt"},
		"OMP, nothing was applied":    {tool: "edit", text: "Missing file target", details: `{"diff":"","errorKind":"parse"}`, failed: true},
		"OMP, write":                  {tool: "write", text: "Successfully wrote 6 bytes to new.txt", details: `{"resolvedPath":"/work/new.txt"}`},
		"OMP, a command that failed":  {tool: "bash", text: "(no output)\n\n[exit code 3]", details: `{"exitCode":3,"wallTimeMs":12}`, failed: true, want: "exit 3"},
		"OMP, a command that is done": {tool: "bash", text: "fine", details: `{"timeoutSeconds":300,"wallTimeMs":12}`},
	} {
		details := obj{}
		if c.details != "" {
			if err := json.Unmarshal([]byte(c.details), &details); err != nil {
				t.Fatal(name, err)
			}
		}
		messages := jsonlToV2Messages([]jsonlEntry{
			{Type: "message", ID: "a", Timestamp: 1, Data: obj{"role": "assistant", "content": []any{obj{"type": "toolCall", "id": "call", "name": c.tool, "arguments": obj{"path": "one.txt", "_i": "Fix it"}}}}},
			{Type: "message", ID: "r", Timestamp: 2, Data: obj{"role": "toolResult", "toolCallId": "call", "toolName": c.tool, "isError": c.failed, "details": details, "content": []any{obj{"type": "text", "text": c.text}}}},
		})
		if len(messages) != 1 {
			t.Fatalf("%s: messages %v", name, messages)
		}
		part := shownCall(t, object(rows(messages[0]["content"])[0]))
		if got := changesOf(part); got != c.want || part.Diff != c.diff {
			t.Errorf("%s: %q with the diff %q, want %q with %q", name, got, part.Diff, c.want, c.diff)
		}
	}
}

// Codex sends the whole content of a new or a deleted file, and hunks else. The
// shown diff is cut; the files and their lines are not.
func TestChangedFilesOfCodex(t *testing.T) {
	long := strings.Repeat("line\n", codexOutputLimit)
	change := func(path, kind, diff string, more ...any) obj {
		k := obj{"type": kind}
		for i := 0; i < len(more); i += 2 {
			k[more[i].(string)] = more[i+1]
		}
		return obj{"path": path, "kind": k, "diff": diff}
	}
	call := func(status string, over map[string]string, changes ...any) string {
		return changesOf(shownCall(t, codexToolPart("fileChange", obj{"id": "call", "status": status, "changes": changes}, "/work", over)))
	}
	all := []any{change("/work/big", "add", long), change("/work/gone", "delete", "a\nb"), change("/work/old", "update", "@@ -1,2 +1,3 @@\n a\n-b\n+c\n+d\n", "move_path", "/work/new"),
		change("/work/moved", "update", "", "move_path", "/work/there")}
	want := fmt.Sprintf("add /work/big +%d -0, delete /work/gone +0 -2, change /work/new +2 -1, change /work/there", codexOutputLimit)
	if got := call("completed", nil, all...); got != want {
		t.Errorf("changes %q, want %q", got, want)
	}
	if got := call("completed", map[string]string{"/work/big": codexReplaces + " (이미 있는 파일)"}, all[0]); got != "change /work/big" {
		t.Errorf("a file that was there is %q", got)
	}
	if got := call("declined", nil, all...); got != "" {
		t.Errorf("a declined change is %q", got)
	}
	shell := shownCall(t, codexToolPart("commandExecution", obj{"id": "call", "status": "failed", "command": "false", "exitCode": 1.0}, "/work", nil))
	if got := changesOf(shell); got != "exit 1" || shell.Status != "error" {
		t.Errorf("a command that failed is %q, %s", got, shell.Status)
	}
}

func TestChangedFilesOfClaude(t *testing.T) {
	shown := func(tool, text string, failed bool, detail string) conversationPart {
		t.Helper()
		call := &claudeCall{id: "call", name: tool, started: 1, ended: 2, input: obj{"filePath": "/work/a.txt"}}
		var d claudeDetail
		if err := claudeDecode([]byte(detail), &d); err != nil {
			t.Fatal(err)
		}
		call.result = claudeOutcome(call, claudeBlock{Failed: failed, Content: claudeContent{{Type: "text", Text: text}}}, d)
		return shownCall(t, (&claudeLog{}).tool(call, 0))
	}
	long := claudeDetail{FilePath: "/work/a.txt", Type: "update", Patch: []claudePatchHunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: claudeOutputLimit}, {OldStart: 9, OldLines: 1, NewStart: 9, NewLines: 0, Lines: []string{"-end"}}}}
	for range claudeOutputLimit {
		long.Patch[0].Lines = append(long.Patch[0].Lines, "+more")
	}
	whole, err := json.Marshal(obj{"filePath": long.FilePath, "type": long.Type, "structuredPatch": long.Patch})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		part conversationPart
		want string
	}{
		"a new file":       {shown("Write", "File created", false, `{"type":"create","filePath":"/work/a.txt","content":"one\ntwo\n","structuredPatch":[]}`), "add /work/a.txt +2 -0"},
		"an empty file":    {shown("Write", "File created", false, `{"type":"create","filePath":"/work/a.txt","content":"","structuredPatch":[]}`), "add /work/a.txt +0 -0"},
		"an edit":          {shown("Edit", "Updated", false, `{"filePath":"/work/a.txt","structuredPatch":[{"oldStart":1,"oldLines":2,"newStart":1,"newLines":3,"lines":[" a","-b","+c","+d"]}]}`), "change /work/a.txt +2 -1"},
		"no patch":         {shown("Edit", "Updated", false, `{"filePath":"/work/a.txt"}`), "change /work/a.txt"},
		"a long one":       {shown("Edit", "Updated", false, string(whole)), fmt.Sprintf("change /work/a.txt +%d -1", claudeOutputLimit)},
		"a failed edit":    {shown("Edit", "String to replace not found", true, `{}`), ""},
		"a failed command": {shown("Bash", "Exit code 127\n/bin/bash: nope: command not found", true, `{}`), "exit 127"},
		"a silent one":     {shown("Bash", "Exit code 1", true, `{}`), "exit 1"},
		"a stopped one":    {shown("Bash", "Tool execution was interrupted", true, `{}`), ""},
		"a printed one":    {shown("Bash", "Exit code 1", false, `{"stdout":"Exit code 1"}`), ""},
	} {
		if got := changesOf(c.part); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if len(c.part.Diff) > partDiffLimit+len("…") {
			t.Errorf("%s: a diff of %d bytes", name, len(c.part.Diff))
		}
	}
}

func TestChangedFilesOfACP(t *testing.T) {
	numbered := func(from, to int) string {
		var out strings.Builder
		for i := from; i <= to; i++ {
			fmt.Fprintf(&out, "line %d\n", i)
		}
		return out.String()
	}
	part := &transcriptPart{kind: "tool", call: "call", name: "edit"}
	part.report(&acp.Update{Status: "completed", Content: acp.Content{
		{Type: "content"},
		{Type: "diff", Path: "/work/new.txt", NewText: "one\ntwo\n"},
		{Type: "diff", Path: "/work/ends.txt", OldText: "first\n" + numbered(1, 50) + "last\n", NewText: "First\n" + numbered(1, 50) + "Last\nmore\n"},
		{Type: "diff", Path: "/work/same.txt", OldText: "x", NewText: "x"},
		{Type: "diff", Path: "/work/other.txt", OldText: numbered(1, 2000), NewText: numbered(3000, 5000)},
	}}, 5)
	log := &transcript{items: []*transcriptMessage{{id: "m", role: "assistant", parts: []*transcriptPart{part}}}}
	got := changesOf(shownCall(t, object(rows(log.messages()[0]["content"])[0])))
	if want := "add /work/new.txt +2 -0, change /work/ends.txt +3 -2, change /work/other.txt"; got != want {
		t.Errorf("changes %q, want %q", got, want)
	}
}

// A tool of a plugin has whatever its author gave it.
func TestChangedFilesOfAnotherTool(t *testing.T) {
	call := func(input, metadata obj) conversationPart {
		return shownCall(t, obj{"type": "tool", "id": "call", "name": "my_edit", "state": obj{"status": "completed", "input": input, "metadata": metadata}})
	}
	for name, c := range map[string]struct {
		diff, want string
	}{
		"git's names":              {"diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1,2 @@\n-a\n+--- b\n+++ c\n", "change x.go +2 -1"},
		"a new and a deleted file": {"--- /dev/null\n+++ b/x\n@@ -0,0 +1 @@\n+a\n\\ No newline at end of file\n--- a/y\t2026-01-01\n+++ /dev/null\n@@ -1 +0,0 @@\n-b\n", "add x +1 -0, delete y +0 -1"},
		"Windows lines":            {"--- x\r\n+++ x\r\n@@ -1,2 +1,1 @@\r\n a\r\n-b\r\n", "change x +0 -1"},
		"lines like a head":        {"--- x.sql\n+++ x.sql\n@@ -1,2 +1,2 @@\n--- old\n+++ new\n a\n", "change x.sql +1 -1"},
		"no newline at the end":    {"--- x\n+++ x\n@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+b\n\\ No newline at end of file\n", "change x +1 -1"},
		"cut in a hunk":            {"--- a/x\n+++ b/x\n@@ -1,9 +1,9 @@\n a\n-b\n+c\n… 400 more", ""},
		"no hunks":                 {"--- a/x\n+++ b/x\n-a\n+b\n", "change x"},
		"no diff at all":           {"2 files changed", ""},
	} {
		if got := changesOf(call(obj{}, obj{"diff": c.diff})); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if got := changesOf(call(obj{"path": "/work/sub/x.go"}, obj{"diff": "--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n"})); got != "change /work/sub/x.go +1 -1" {
		t.Errorf("the file of the input is %q", got)
	}
	if got := changesOf(call(obj{}, obj{"files": []any{obj{"file": "a.txt", "status": "modified", "additions": 3.0}}})); got != "change a.txt" {
		t.Errorf("a file with one of its numbers is %q", got)
	}
	for _, list := range [][]any{{"a.txt"}, {obj{"file": "a.txt"}}, {obj{"file": "a.txt", "status": "read"}}, {obj{"status": "added"}}} {
		if part := call(obj{}, obj{"files": list}); part.Files != nil || part.Diff != "" {
			t.Errorf("files %v are changes: %+v", list, part)
		}
	}
}

func TestChangesOfAMessageHaveLimits(t *testing.T) {
	file := func(name string, size int) obj {
		patch := "--- " + name + "\n+++ " + name + "\n@@ -0,0 +1 @@\n+" + strings.Repeat("x", size)
		return obj{"file": name, "status": "modified", "additions": 1.0, "deletions": 0.0, "patch": patch}
	}
	var many, calls []any
	for i := range changedFileLimit {
		many = append(many, file(fmt.Sprint(i), 1))
	}
	tool := func(files []any) obj {
		return obj{"type": "tool", "id": "call", "name": "patch", "state": obj{"status": "completed", "metadata": obj{"files": files}}}
	}
	if got := shownCall(t, tool(many)); len(got.Files) != changedFileLimit {
		t.Errorf("%d files of %d", len(got.Files), changedFileLimit)
	}
	if got := shownCall(t, tool(append(many, file("one more", 1)))); got.Files != nil || got.Diff == "" {
		t.Errorf("%d files of too many", len(got.Files))
	}
	for i := range 20 {
		calls = append(calls, tool([]any{file(fmt.Sprint(i), partDiffLimit*2)}))
	}
	p := &Provider{Config: Config{Protocol: "v2"}}
	m, _ := p.conversationMessage(obj{"id": "msg", "type": "assistant", "content": calls}, true)
	total, with := 0, 0
	for _, part := range m.Parts {
		if total += len(part.Diff); part.Diff != "" {
			with++
		}
		if len(part.Files) != 1 || *part.Files[0].Added != 1 {
			t.Errorf("a call lost its file: %+v", part.Files)
		}
	}
	if total > messageDiffLimit || with != messageDiffLimit/partDiffLimit-1 {
		t.Errorf("%d diffs of %d bytes together", with, total)
	}
}
