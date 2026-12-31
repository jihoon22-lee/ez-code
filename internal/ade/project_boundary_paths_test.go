package ade

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"ez-code/internal/shellpaths"
)

func TestScopePathsUseTheNearestWorkspace(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "api")
	sibling := child + "-ui"
	nested := filepath.Join(child, "other project")
	program := filepath.Join(child, "git")
	unusual := filepath.Join(child, "team?api")
	worktree := filepath.Join(parent, "worktree")
	for _, path := range []string{child, sibling, nested, worktree, program, unusual} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(sibling, filepath.Join(child, "alias")); err != nil {
		t.Fatal(err)
	}
	st := newProjectScopeState()
	st.index([]scopeProject{
		{id: "parent", directories: []string{parent}},
		{id: "child", directories: []string{child, worktree}},
		{id: "sibling", directories: []string{sibling}},
		{id: "nested", directories: []string{nested}},
		{id: "program", directories: []string{program}},
		{id: "unusual", directories: []string{unusual}},
	})
	for _, tt := range []struct {
		action, input string
		want          []string
		uncertain     bool
	}{
		{"shell", "cat " + child + "/README.md", nil, false},
		{"shell", "cat ./README.md", nil, false},
		{"shell", "[ ! -f " + child + "/ready ]", nil, false},
		{"shell", "while [ ! -f " + child + "/ready ]; do sleep 0.1; done; printf done", nil, false},
		{"shell", "[ -f " + sibling + "/ready ]", []string{"sibling"}, false},
		{"shell", "[ -f \"$input\" ]", nil, true},
		// A pattern matches names in one folder, which are looked up. Up to
		// v0.14 only "ls *.ext" was.
		{"shell", "cat [ab].txt", nil, false},
		{"shell", "for i in 1 2; do echo probe-$i; sleep 1; done", nil, false},
		{"shell", `printf '%s' "${message}"`, nil, false},
		{"shell", `echo $message > "$target"`, nil, true},
		{"shell", `echo "$message" && cat "$file"`, nil, true},
		// What is printed for the user alone is not used as a path.
		{"shell", `printf '%s' "$root/a"`, nil, false},
		{"shell", "echo ../api-ui/file | xargs cat", []string{"sibling"}, false},
		{"shell", "echo 'plain text' > 'other project/out'", []string{"nested"}, false},
		// A command inside another is read as well.
		{"shell", `echo "$(cat ../api-ui/a)"`, []string{"sibling"}, false},
		{"shell", `echo "${name:-$(cat ../api-ui/a)}"`, []string{"sibling"}, false},
		{"shell", "echo probe-$i > " + sibling + "/result", []string{"sibling"}, false},
		{"shell", "git -C " + worktree + " status", nil, false},
		{"shell", "git -C../api-ui status", []string{"sibling"}, false},
		{"shell", "./git/tool", []string{"program"}, false},
		{"shell", "sh -c 'cat ../api-ui/a'", []string{"sibling"}, false},
		{"shell", "cat " + sibling + "/index.js", []string{"sibling"}, false},
		{"shell", "cat " + child + "/main.go " + sibling + "/index.js", []string{"sibling"}, false},
		{"shell", "cat ../api-ui/a " + parent + "/a", []string{"parent", "sibling"}, false},
		{"shell", "cat " + child + "/alias/file", []string{"sibling"}, false},
		{"shell", "cat 'other project/file'", []string{"nested"}, false},
		{"shell", "cat " + child + "/other\\ project/file", []string{"nested"}, false},
		{"shell", "git --git-dir=" + sibling + "/.git status", []string{"sibling"}, false},
		{"shell", "cat \"$target/file\"", nil, true},
		{"shell", "cat '", nil, true},
		{"read", "other project/file", []string{"nested"}, false},
		{"read", "team?api/file", []string{"unusual"}, false},
		{"edit", "alias/write-me", []string{"sibling"}, false},
		{"external_directory", child + "/*", nil, false},
		{"external_directory", sibling + "/*", []string{"sibling"}, false},
		{"external_directory", "*", nil, true},
		{"external_directory", sibling + "*/a", nil, true},
	} {
		t.Run(tt.action+"_"+tt.input, func(t *testing.T) {
			paths := resolveScopePaths(shellpaths.Place{Dir: child}, tt.action, []string{tt.input})
			got := st.scopeTargets("child", paths)
			var ids []string
			for _, owner := range got {
				ids = append(ids, owner.id)
			}
			slices.Sort(ids)
			if !slices.Equal(ids, tt.want) || paths.uncertain != tt.uncertain {
				t.Errorf("projects %v uncertain=%v, want %v uncertain=%v", ids, paths.uncertain, tt.want, tt.uncertain)
			}
		})
	}
}

// OpenCode resolves a path before it asks about it. What it would not write is
// read so that it cannot hide one.
func TestAPathOnAnotherMachine(t *testing.T) {
	root := t.TempDir()
	home, a, b := filepath.Join(root, "home"), filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, path := range []string{home, a, b} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{filepath.Join(a, "gpu:"): b, filepath.Join(a, "~"): b, filepath.Join(home, "docs"): b} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	st := newProjectScopeState()
	st.index([]scopeProject{{id: "a", directories: []string{a}}, {id: "b", directories: []string{b}}})
	for _, tt := range []struct {
		action, resource, want string
		uncertain, elsewhere   bool
	}{
		{"read", "far:/data/x", "", false, true},
		{"read", "far:/../../b/x", "b", false, true},
		{"read", "gpu:/x", "b", false, true}, // the folder in the Workspace
		{"read", "./gpu:/x", "b", false, false},
		{"read", "local:" + b + "/x", "b", false, false},
		{"edit", "local:~/docs/x", "b", false, false},
		{"edit", "local:~/x", "", false, false},
		{"read", "~/x", "b", false, false}, // the folder in the Workspace
		{"external_directory", "far:" + b + "/*", "", false, true},
		{"external_directory", "far:/../" + b + "/*", "", true, false},
		{"external_directory", "far:~/x/*", "", false, true},
		{"external_directory", "local:" + b + "/*", "b", false, false},
		{"external_directory", "local:~/docs/*", "b", false, false},
	} {
		paths := resolveScopePaths(shellpaths.Place{Dir: a, Home: home}, tt.action, []string{tt.resource})
		if got := scopeNames(st.scopeTargets("a", paths)); got != tt.want || paths.uncertain != tt.uncertain || paths.elsewhere != tt.elsewhere {
			t.Errorf("%s %s: %q uncertain=%v elsewhere=%v", tt.action, tt.resource, got, paths.uncertain, paths.elsewhere)
		}
	}
}
