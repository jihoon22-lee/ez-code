package ade

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestProjectsSurviveRestartAndResolveAliases(t *testing.T) {
	root := t.TempDir()
	demo := filepath.Join(root, "demo")
	os.Mkdir(demo, 0700)
	reg, _, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "한글 폴더")
	os.Mkdir(dir, 0700)
	alias := filepath.Join(root, "alias")
	if err = os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	item, err := reg.register("one", dir, "")
	if err != nil {
		t.Fatal(err)
	}
	dup, err := reg.register("two", alias, "")
	if err != nil || !reflect.DeepEqual(item, dup) {
		t.Fatal(dup, err)
	}
	if _, err = reg.register("missing", filepath.Join(root, "missing"), ""); err == nil {
		t.Fatal("missing directory accepted")
	}
	reg.db.Close()
	reg, items, err := openProjects(root, demo)
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	if len(items) != 2 {
		t.Fatal(items)
	}
}
func TestGithubCloneSources(t *testing.T) {
	for _, value := range []string{"Octocat/Hello-World", "https://github.com/Octocat/Hello-World.git"} {
		if got, err := repositoryName(value); err != nil || got != "octocat/hello-world" {
			t.Fatal(got, err)
		}
	}
	for _, value := range []string{"../escape", "org/..", "file:///tmp/repo", "https://example.org/org/repo", "https://token@github.com/org/repo", "--upload-pack=x", "org/repo?token=private"} {
		if _, err := repositoryName(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
}
