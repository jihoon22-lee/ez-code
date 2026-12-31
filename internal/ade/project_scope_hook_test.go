package ade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ez-code/internal/shellpaths"
)

// hook asks the Daemon what the plugin asks it, and returns the answer.
func (f *scopeFixture) hook(body obj) string {
	f.t.Helper()
	sent := obj{"session": f.row.Native, "directory": f.w1, "action": "shell", "message": "msg_1", "call": "call_1"}
	for key, value := range body {
		sent[key] = value
	}
	if command, ok := sent["command"]; ok && sent["resources"] == nil {
		sent["resources"] = []any{command}
	}
	raw, err := json.Marshal(sent)
	if err != nil {
		f.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	broker := &surfaceBroker{state: f.s}
	broker.nativeProjectScope(w, httptest.NewRequest(http.MethodPost, "/native/project-scope", strings.NewReader(string(raw))), f.p, "")
	var answer struct{ Text string }
	if w.Code != http.StatusOK {
		return http.StatusText(w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		f.t.Fatal(err)
	}
	return answer.Text
}

// nest registers Project c in a folder of Project b.
func (f *scopeFixture) nest() string {
	f.t.Helper()
	inside := filepath.Join(f.b1, "vendor")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		f.t.Fatal(err)
	}
	for _, statement := range []string{"INSERT INTO projects(id,name,directory,repository) VALUES('c','C',?,'')", "INSERT INTO workspaces(id,project,directory,git_common) VALUES('c1','c',?,'')"} {
		if _, err := f.s.registry.db.Exec(statement, inside); err != nil {
			f.t.Fatal(err)
		}
	}
	f.s.mu.Lock()
	f.s.projects["c"] = Project{ID: "c", Name: "C", Directory: inside, Workspaces: []Workspace{{ID: "c1", Directory: inside}}}
	f.s.mu.Unlock()
	f.s.projectsChanged()
	return inside
}

func TestTheHookAsksForWhatIsNotAllowedYet(t *testing.T) {
	f := newHookFixture(t)
	f.p.calls = &callMemory{}
	inside := f.nest()
	if err := os.Symlink(f.b1, filepath.Join(f.w1, "alias")); err != nil {
		t.Fatal(err)
	}
	in := func(command string) string {
		return strings.NewReplacer("OWN", f.w1, "TREE", f.w2, "OTHER", f.b1, "INSIDE", inside).Replace(command)
	}
	// What each command is answered with: nothing allowed, then b, then what
	// nobody can tell, then both.
	for _, tt := range []struct{ command, want string }{
		{`cat a.md TREE/b.md ~/c.md`, "pass pass pass pass"},
		{`cat OTHER/a.md`, "ask pass ask pass"},
		{`cd OTHER && cat a.md`, "ask pass ask pass"},
		{`cat alias/a.md`, "ask pass ask pass"},
		{`cat OTHER/a.md INSIDE/b.md`, "ask ask ask ask"},
		{`cat INSIDE/b.md`, "ask ask ask ask"},
		{`cat "$X"`, "ask ask pass pass"},
		{`cat "$X" OTHER/a.md`, "ask ask ask pass"},
		{`cat "$X" INSIDE/a.md`, "ask ask ask ask"},
		// Programs and sentences in a command name a folder as well.
		{`python3 -c "print(open('OTHER/a.md').read())"`, "ask pass ask pass"},
		{"python3 - <<'EOF'\nimport os\nos.remove('OTHER/a.md')\nEOF", "ask pass ask pass"},
		{`python3 -c "open('alias/a.md', 'w')"`, "ask pass ask pass"},
		{"node -e 'fetch(\"file://OTHER/a.md\")'", "ask pass ask pass"},
		{`node -e 'read("\/x"); read("` + strings.ReplaceAll(f.b1, "/", `\/`) + `\/a.md")'`, "ask pass ask pass"},
		{`perl -e 'unlink("INSIDE/a.md\n")'`, "ask ask ask ask"},
		{`python3 -c "print('https://example.com/a', 'src/b')"`, "pass pass pass pass"},
		// A document that is only written is no program.
		{"cat > a.md <<'EOF'\nsee OTHER/a.md\nEOF", "pass pass pass pass"},
	} {
		var got []string
		for _, allowed := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
			if allowed[0] {
				f.allow("a", accessUse, "b")
			}
			if allowed[1] {
				f.allow("a", accessUnknown, "")
			}
			got = append(got, f.hook(obj{"command": in(tt.command)}))
			for _, given := range [][2]string{{"b", accessUse}, {"", accessUnknown}} {
				if _, err := f.s.revokeAccess(t.Context(), "a", given[0], given[1]); err != nil {
					t.Fatal(err)
				}
			}
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s\n  got  %v\n  want %s", tt.command, got, tt.want)
		}
	}
	// The other direction, and the file tools.
	f.allow("b", accessUse, "a")
	for _, tt := range []struct{ action, resource, want string }{
		{"read", "alias/a.md", "ask"}, {"edit", "a.md", "pass"}, {"external_directory", f.b1 + "/*", "ask"}, {"external_directory", f.w2 + "/*", "pass"},
	} {
		if got := f.hook(obj{"action": tt.action, "resources": []any{tt.resource}}); got != tt.want {
			t.Errorf("%s %s: %s, want %s", tt.action, tt.resource, got, tt.want)
		}
	}
	f.allow("a", accessUse, "b")
	f.allow("a", accessUnknown, "")
	for _, tt := range []struct{ action, resource, want string }{
		{"read", "alias/a.md", "pass"}, {"external_directory", f.b1 + "/*", "pass"}, {"external_directory", inside + "/*", "ask"},
		// The consent for what nobody can tell is one for commands.
		{"external_directory", "*", "ask"},
	} {
		if got := f.hook(obj{"action": tt.action, "resources": []any{tt.resource}}); got != tt.want {
			t.Errorf("allowed, %s %s: %s, want %s", tt.action, tt.resource, got, tt.want)
		}
	}
	// A review that may only read has no consents.
	f.s.mu.Lock()
	row := f.s.sessions[f.row.Key]
	row.ReadOnlyReview = true
	f.s.sessions[f.row.Key] = row
	f.s.mu.Unlock()
	if got := f.hook(obj{"command": "ls"}); got != http.StatusText(http.StatusConflict) {
		t.Fatalf("a review was answered %q", got)
	}
	paths := resolveScopePaths(shellpaths.Place{Dir: f.w1}, "shell", []string{"cat " + f.b1 + `/a "$X"`})
	if targets, unknown := f.s.boundaryNeeds(t.Context(), asker{row: row, root: row.Key}, "shell", paths, nil, true); len(targets) != 1 || !unknown {
		t.Fatalf("a review used the consents: %v %v", targets, unknown)
	}
}

// OpenCode names the parts of a command without the "cd" between them.
func TestTheHookNeverTakesThePartsOfACommandForAllOfIt(t *testing.T) {
	f := newHookFixture(t)
	f.p.calls = &callMemory{}
	name := filepath.Base(f.b1)
	if got := f.hook(obj{"resources": []any{"cat a.md"}, "call": "call_9"}); got != "ask" {
		t.Fatalf("a command that nobody knows was answered %q", got)
	}
	// The plugin forgot it: it is in the message.
	f.native.mu.Lock()
	f.native.messages = map[string][]obj{f.row.Native: {{"id": "msg_1", "type": "assistant", "content": []any{
		obj{"type": "text", "text": "look"},
		obj{"type": "tool", "id": "call_1", "name": "shell", "state": obj{"status": "running", "input": obj{"command": "cd " + f.b1 + "/.. && cat " + name + "/a.md"}}},
		obj{"type": "tool", "id": "call_2", "name": "shell", "state": obj{"status": "running", "input": obj{"command": "cat a.md", "workdir": f.b1}}},
		obj{"type": "tool", "id": "call_3", "name": "shell", "state": obj{"status": "running", "input": obj{"command": "cd src && cat a.md"}}},
	}}}}
	f.native.mu.Unlock()
	for call, want := range map[string]string{"call_1": "ask", "call_2": "ask", "call_3": "pass", "call_4": "ask"} {
		if got := f.hook(obj{"resources": []any{"cat " + name + "/a.md"}, "call": call}); got != want {
			t.Errorf("%s was answered %q, want %q", call, got, want)
		}
	}
	// With the parts alone, or nothing at all, it stays a question also when
	// the message cannot be read.
	if got := f.hook(obj{"resources": []any{"cat a.md"}, "message": "", "call": ""}); got != "ask" {
		t.Fatalf("answered %q", got)
	}
}

func TestWhatIsAllowedOnceIsForOneCall(t *testing.T) {
	f := newHookFixture(t)
	f.p.calls = &callMemory{}
	command := "cat " + f.b1 + `/a.md "$X"`
	if got := f.hook(obj{"command": command, "workdir": f.w1}); got != "ask" {
		t.Fatalf("answered %q", got)
	}
	call := toolCall{f.row.Native, "msg_1", "call_1"}
	if known := f.p.calls.get(call); known.command != command || known.workdir != f.w1 {
		t.Fatalf("the question is asked without its command: %+v", known)
	}
	undo := f.p.calls.allow(call, "b")
	if got := f.hook(obj{"command": command}); got != "ask" {
		t.Fatal("what nobody can tell was not asked about")
	}
	undoUnknown := f.p.calls.allow(call, "b", "")
	if got := f.hook(obj{"command": command}); got != "pass" {
		t.Fatalf("asked again in the same call: %q", got)
	}
	for _, other := range []obj{{"call": "call_2"}, {"message": "msg_2"}} {
		other["command"] = command
		if got := f.hook(other); got != "ask" {
			t.Fatalf("another call was answered %q", got)
		}
	}
	// An answer that was not delivered takes back what it gave, and no more.
	undoUnknown()
	if known := f.p.calls.get(call); !slices.Equal(known.once, []string{"b"}) {
		t.Fatalf("left %q", known.once)
	}
	undo()
	if known := f.p.calls.get(call); len(known.once) != 0 || known.command != command {
		t.Fatalf("left %+v", known)
	}
}

// A folder can stand anywhere in what a tool is given, as a name and in an
// address too.
func TestTextsInWhatAToolIsGiven(t *testing.T) {
	input := obj{"files": obj{"/opt/a.md": []any{"x", 3.0, nil, true}}, "at": "file:///opt/b%20c/%EB%AC%B8%EC%84%9C.md", "kept": []string{"50%"}}
	texts, whole := textsIn(input)
	want := []string{"at", "file:///opt/b%20c/%EB%AC%B8%EC%84%9C.md", "file:///opt/b c/문서.md", "files", "/opt/a.md", "x", "kept", "50%"}
	if !whole || !slices.Equal(texts, want) {
		t.Fatalf("found %q", texts)
	}
	if _, whole := textsIn(obj{"text": strings.Repeat("가", 30<<10)}); whole {
		t.Fatal("not all of it was looked through")
	}
	// The name of an input tells of a file or folder what its own does not.
	texts, _ = textsIn(obj{"cwd": "docs", "outputPaths": []any{"a/b", "../c", "https://host/d", ""}, "text": "docs", "file": obj{"text": "e"}, "searchRoot": "f"})
	want = []string{"cwd", "docs", "./docs", "file", "text", "e", "outputPaths", "a/b", "./a/b", "../c", "https://host/d", "", "searchRoot", "f", "./f", "text", "docs"}
	if !slices.Equal(texts, want) {
		t.Fatalf("found %q", texts)
	}
}

// A tool can use all that is in a folder it is given. A sentence gives it none.
func TestTextsThatArePaths(t *testing.T) {
	for text, want := range map[string]string{
		"/": "/", "/opt/a b": "/opt/a b", " /opt ": "/opt", ".": ".", "..": "..", "../a": "../a", "./a": "./a", "~": "~", "~/a": "~/a",
		"$HOME": "~", "${HOME}/a": "~/a", "$HOMES/a": "", "a/../../b": "a/../../b", "a/..": "a/..",
		"file:///opt/a": "/opt/a", "file://localhost/opt/a": "/opt/a", "file://host/opt/a": "",
		"--root=/opt": "/opt", "-C=..": "..", "--root=a": "", "x=/opt": "", "-- x=/opt": "", "-a/b=/opt": "",
		"": "", "a": "", "a/b": "", "and/or": "", "...": "", "~other/a": "", "https://host/a/../b": "", "from a/../b": "", "All in /opt": "",
		"/opt\n/etc": "", "/" + strings.Repeat("a", 4<<10): "",
	} {
		if got := wholePath(text); got != want {
			t.Errorf("%q is %q, want %q", clippedText(text, 80), got, want)
		}
	}
}

// Where a tool begins with a relative path only the tool knows: in the folder it
// works in, or in any it is given.
func TestWhereAToolTakesARelativePathFrom(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"work/sub", "far/deep", "other"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "far/a.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "other"), filepath.Join(root, "far/link")); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name             string
		files, texts     []string
		uses, names, not string // below root
	}{
		{"where it works", nil, []string{"./x", "see y/z"}, "work/x", "work/x work/y/z", ""},
		{"a folder below", []string{"sub"}, []string{"./x", "see y/z"}, "work/sub work/x work/sub/x", "work/x work/sub/x work/y/z work/sub/y/z", ""},
		{"one that a text names", nil, []string{"./sub", "../x"}, "work/sub x work/x", "work/sub x work/x", ""},
		{"one elsewhere", nil, []string{"ROOT/far", "link/x"}, "far", "far work/link/x other/x", ""},
		{"a file is no folder", nil, []string{"ROOT/far/a.md", "./x"}, "far/a.md work/x", "far/a.md work/x", "far/a.md/x far/x"},
		{"but some programs go up from it", nil, []string{"ROOT/far/a.md", "../deep/x"}, "far/a.md deep/x far/deep/x", "far/a.md deep/x far/deep/x", ""},
		{"and from one that is not there", nil, []string{"ROOT/far/gone/away", "../../../other/x"}, "far/gone/away other/x", "far/gone/away other/x", ""},
		{"which has nothing in it", nil, []string{"ROOT/far/gone", "./x", "see y/z"}, "far/gone work/x", "far/gone work/x work/y/z", "far/gone/x far/gone/y/z"},
		{"home", nil, []string{"ROOT/far", "~/x"}, "far home/x", "far home/x", "far/~/x"},
		{"a name that only begins like it", nil, []string{"ROOT/far/deep", "~x/../../../other/x"}, "other/x", "other/x", ""},
		{"a word that is the name of one", nil, []string{"sub", "../../x", "see ../../y/z"}, "x", "x y/z", "work/sub"},
		{"a word that is not", nil, []string{"gone", "../../x", "see ../../y/z"}, "", "", "x y/z"},
	} {
		texts := slices.Clone(tt.texts)
		for i := range texts {
			texts[i] = strings.ReplaceAll(texts[i], "ROOT", root)
		}
		var got scopePaths
		got.given(shellpaths.Place{Dir: root + "/work", Home: root + "/home"}, tt.files, texts, nil)
		for _, check := range []struct {
			found []string
			below string
			want  bool
		}{{got.paths, tt.uses, true}, {got.named, tt.names, true}, {slices.Concat(got.paths, got.named), tt.not, false}} {
			for _, path := range strings.Fields(check.below) {
				if slices.Contains(check.found, filepath.Join(root, path)) != check.want {
					t.Errorf("%s: %s is in %q: want %v", tt.name, path, check.found, check.want)
				}
			}
		}
		if got.uncertain {
			t.Errorf("%s: not all of it was looked at", tt.name)
		}
	}
	// More than anybody looks at.
	for from, files := range map[string][]string{"/x": make([]string, 1100), "../x": make([]string, 60)} {
		for i := range files {
			files[i] = fmt.Sprintf("%s/%d", from, i)
		}
		var got scopePaths
		if got.given(shellpaths.Place{Dir: root}, files, nil, nil); !got.uncertain {
			t.Errorf("%d in %s, and nothing is said", len(files), from)
		}
	}
}

// What is written in a program can have a sign or an option in front of it.
func TestFoldersNamedInAText(t *testing.T) {
	named, all := namedIn(startPlaces{}, []string{`cc -I/opt/one -L/opt/two "@/opt/three/x" see /opt/four. //opt/five https://host/opt/six ./a/b src/c ~/d "\/opt\/seven\/x" '/opt/eight\n' 경로는/opt/nine`})
	if !all {
		t.Error("some were not looked at")
	}
	for _, path := range []string{"/opt/one", "/opt/two", "/opt/three/x", "/opt/four", "/opt/five", "/opt/seven/x", "/opt/eight", "/opt/nine"} {
		if !slices.Contains(named, path) {
			t.Errorf("%s was not found in %q", path, named)
		}
	}
	for _, path := range []string{"/opt/six", "/b", "/c", "/d"} {
		if slices.Contains(named, path) {
			t.Errorf("%s is no absolute path", path)
		}
	}
	// What a tool is given can also begin where the tool works, or at home.
	named, all = namedIn(startPlaces{home: "/opt/home", folders: []string{"/opt/work"}}, []string{`{"a":"../one/x","b":["./two/x","three/x."]} see @../four/x, ~/five/x $HOME/six/x "${HOME}/seven/x" 문서/여덟/x -I/opt/nine https://host/opt/ten and/or`})
	if !all {
		t.Error("some were not looked at")
	}
	want := []string{"/opt/one/x", "/opt/work/two/x", "/opt/work/three/x", "/opt/four/x", "/opt/home/five/x", "/opt/home/six/x", "/opt/home/seven/x", "/opt/work/문서/여덟/x", "/opt/nine"}
	for _, path := range want {
		if !slices.Contains(named, path) {
			t.Errorf("%s was not found in %q", path, named)
		}
	}
	if slices.Contains(named, "/opt/ten") {
		t.Errorf("the page of a server was taken for a file: %q", named)
	}
	// A program begins where it runs.
	const program = `python3 -c 'open("one/x")'`
	place := shellpaths.Place{Dir: "/opt/work", Home: "/opt/home"}
	below := place
	below.Workdir = "sub"
	for name, tt := range map[string]struct {
		got  []string
		want string
	}{
		"a program":             {resolveScopePaths(place, "shell", []string{program}).named, "/opt/work/one/x"},
		"one in a folder":       {resolveScopePaths(place, "shell", []string{"cd sub && " + program}).named, "/opt/work/sub/one/x"},
		"one that starts there": {resolveScopePaths(below, "shell", []string{program}).named, "/opt/work/sub/one/x"},
		"one that goes home":    {resolveScopePaths(place, "shell", []string{`python3 -c 'open(expanduser("~/one/x"))'`}).named, "/opt/home/one/x"},
	} {
		if got := strings.Join(tt.got, " "); got != tt.want {
			t.Errorf("%s: %s, want %s", name, got, tt.want)
		}
	}
	// Those of a registered folder are found wherever they are written.
	st := newProjectScopeState()
	st.index([]scopeProject{{id: "a", directories: []string{"/work/a"}}, {id: "b", directories: []string{"/work/b c"}},
		{id: "d", directories: []string{"/work/d"}}, {id: "e", directories: []string{"/work/d/e"}}, {id: "f", directories: []string{"/work/F Inc."}}})
	for text, want := range map[string]string{
		"open('/work/b c/x')":    "b /work/b c/x",
		"s/x/y/w/work/d/out":     "d /work/d/out",
		`print "x\n/work/d/x\n"`: "d /work/d/x",
		`{"at":"\/work\/d\/x"}`:  "d /work/d/x",
		"see /work/d.":           "d /work/d",
		"/work/d/e/x":            "e /work/d/e/x",
		"/work/dd/x":             "",
		"/work/d-2 /work/d.old":  "",
		"/work/d${p}/x":          "d /work/d",
		"q#/work/b c#":           "b /work/b c",
		"/work/d에 있습니다":          "d /work/d",
		"see /work/F Inc.":       "f /work/F Inc.",
		"/work/a/x /work/x":      "",
	} {
		got := []string{}
		for _, use := range st.foreignUsesLocked("a", scopePaths{texts: []string{text}}) {
			got = append(got, use.owner.id+" "+use.path)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%s: found %q, want %q", text, got, want)
		}
	}
	// So many that it is not known where they lead to.
	var many strings.Builder
	for i := range 4200 {
		fmt.Fprintf(&many, "/opt/%d\n", i)
	}
	if paths := resolveScopePaths(shellpaths.Place{Dir: "/work/a"}, "shell", []string{"python3 -c '" + many.String() + "'"}); !paths.uncertain {
		t.Error("paths that were not looked at are not known")
	}
}
