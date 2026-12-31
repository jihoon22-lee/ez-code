package ade

import (
	"os"
	"path/filepath"
	"testing"

	"ez-code/internal/shellpaths"
)

func TestScopeDistinguishesSyntaxFromPaths(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "here")
	sibling := filepath.Join(root, "there")
	st := newProjectScopeState()
	registry := []scopeProject{{id: "here", directories: []string{dir}}, {id: "there", directories: []string{sibling}}}
	for _, name := range []string{"status", "log", "branch", "main"} {
		p := filepath.Join(dir, name)
		registry = append(registry, scopeProject{id: name, directories: []string{p}})
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	st.index(registry)
	check := func(input string, want string, unknown bool) {
		t.Helper()
		paths := resolveScopePaths(shellpaths.Place{Dir: dir}, "shell", []string{input})
		owners := st.scopeTargets("here", paths)
		if paths.uncertain != unknown || want == "" && len(owners) != 0 || want != "" && (len(owners) != 1 || owners[0].id != want) {
			t.Errorf("%s: uncertain=%v owners=%v", input, paths.uncertain, owners)
		}
	}
	for _, cmd := range []string{"git status --short", "git log -1 --oneline", "git branch --show-current", "git -C . status", "git --no-pager log", "grep -F main README.md", "rg -n 'main' README.md", "git grep main -- README.md", "grep -- main README.md", "ls *.md", "echo $(pwd)", `echo "$(pwd)"`, `printf '%s' "$PWD/README.md"`, `printf '%s' "${PWD}/README.md"`} {
		check(cmd, "", false)
	}
	for cmd, want := range map[string]string{"ls status": "status", "git status -- status": "status", "git log -- log": "log", "git -Cbranch status": "branch", "git -C branch status": "branch", "grep -e main branch": "branch", "grep -F main branch": "branch", "rg --files main": "main", "grep -f main README.md": "main", "grep -F main README.md > status/out": "status", "git log && ls branch": "branch", "grep -F main ../there/source": "there", `printf '%s' "$PWD/../there/file" | xargs cat`: "there", "git grep -F main -- status": "status", "ls ../there/*.md": "there"} {
		check(cmd, want, false)
	}
	// Up to v0.14 these were asked about each time. The reader works out what a
	// shell makes of them, and what is only printed is not an access.
	for _, cmd := range []string{"ls */*.md", "ls *.md && echo next", "ls *.m?", "PWD=/tmp echo $(pwd)", "echo $(pwd -P)", "echo $(pwd; ls)", "cat $PWD/file", `echo "${PWD:-other}/a"`, "cat $(pwd)/file", "grep -F $(pwd) README.md", "echo $(whoami)", `printf '%s' "$PWD/../there/file"`} {
		check(cmd, "", false)
	}
	// Each folder that a pattern matches is used, and some are other Projects.
	if owners := st.scopeTargets("here", resolveScopePaths(shellpaths.Place{Dir: dir}, "shell", []string{"ls *"})); len(owners) != 4 {
		t.Errorf("ls *: owners=%v", owners)
	}
	for _, cmd := range []string{"echo $(pwd) > $result", "cat $(cat list)/file", "ls $dir/*.md"} {
		if paths := resolveScopePaths(shellpaths.Place{Dir: dir}, "shell", []string{cmd}); !paths.uncertain {
			t.Errorf("%s: expected a question", cmd)
		}
	}
	if len(st.scopeTargets("here", resolveScopePaths(shellpaths.Place{Dir: dir}, "shell", []string{"git status -- main ../there"}))) != 2 {
		t.Fatal("mixed paths disappeared")
	}
	if err := os.Symlink(sibling, filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	check("ls *.md", "there", false)
	if !resolveScopePaths(shellpaths.Place{Dir: dir}, "shell", []string{"ls *.md"}).pattern {
		t.Fatal("listing pattern became durable")
	}
	if got := resolveScopePaths(shellpaths.Place{Dir: dir}, "shell", []string{`cat "$target/file"`}).expression; got != "$target" {
		t.Fatalf("lost uncertain word %q", got)
	}
}
