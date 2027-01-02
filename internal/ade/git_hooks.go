package ade

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Git hooks are programs of the repository, and a commit or a push in a
// terminal runs them. ez-code runs them where the user has said so for the
// Project (Project.GitHooks, see hook_runs.go). Elsewhere a commit goes
// without them, and the page says which ones that are; a push that has one is
// for the user to decide.

// The hooks of a commit and of a push, in the order Git runs them. Git has more
// that any command sets off (reference-transaction, post-index-change): they
// are not what somebody means by the hooks of a commit.
var (
	commitHooks = []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit"}
	pushHooks   = []string{"pre-push"}
)

// gitHooks says which of the hooks in names the user's own Git would run in
// dir: a program in the hooks directory, or one the configuration names (Git
// 2.54 and later). Paths are resolved, the configuration is listed and what
// husky wrote is read; nothing of it is run.
func gitHooks(ctx context.Context, dir string, names ...string) ([]string, error) {
	env := userGitEnv()
	entries, err := readGitConfigScopes(ctx, "/usr/bin/git", dir, env)
	if err != nil {
		return nil, err
	}
	// Git is not asked for absolute paths: it then fails where core.hooksPath
	// is /dev/null, which is how hooks are switched off.
	args := []string{"rev-parse"}
	for _, name := range names {
		args = append(args, "--git-path", "hooks/"+name)
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = env
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	paths := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(paths) != len(names) {
		return nil, errors.New("cannot tell where the Git hooks are")
	}
	found := []string{}
	for i, name := range names {
		path := paths[i]
		if !filepath.IsAbs(path) {
			// From dir, and joined as text: a ".." after a link would be
			// resolved in the name.
			path = dir + "/" + path
		}
		if gitConfiguredHook(entries, name) || hookFile(path) && !idleHuskyHook(path) {
			found = append(found, name)
		}
	}
	return found, nil
}

// hookFile reports whether Git would run what is at path. It leaves a file
// alone that may not be executed.
func hookFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0
}

// idleHuskyHook reports whether path is a hook of husky that does nothing.
// husky 9 sets core.hooksPath to .husky/_ and writes a file there for every
// hook there is. Each is the same line and goes on to .husky/<name>, if the
// repository has that; most have one or two. A file that does not read as
// husky wrote it counts as a hook.
func idleHuskyHook(path string) bool {
	directory, name := filepath.Split(path)
	own, ok := strings.CutSuffix(directory, "/_/")
	if !ok {
		return false
	}
	hook, err := readShort(path)
	if err != nil || !slices.Contains(huskyHooks, strings.TrimSpace(hook)) {
		return false
	}
	runner, err := readShort(directory + "h")
	if err != nil || !huskyLooksFirst(runner) {
		return false
	}
	info, err := os.Stat(own + "/" + name)
	return errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular()
}

// huskyHooks is what a file of husky's is, by version: up to 9.1.0, and since.
var huskyHooks = []string{
	"#!/usr/bin/env sh\n. \"${0%/*}/h\"",
	"#!/usr/bin/env sh\n. \"$(dirname \"$0\")/h\"",
}

// huskyLooksFirst reports whether husky's runner, which every hook of it goes
// through, leaves before it runs anything when the repository has no such hook.
func huskyLooksFirst(runner string) bool {
	for line := range strings.Lines(runner) {
		switch line = strings.TrimSuffix(line, "\n"); line {
		case `[ ! -f "$s" ] && exit 0`:
			return true
		case "", `H="$HUSKY"`, `[ "$H" = "2" ] && set -x`, `[ "$HUSKY" = "2" ] && set -x`,
			`h="${0##*/}"`, `s="${0%/*/*}/$h"`, `n=$(basename "$0")`, `s=$(dirname "$(dirname "$0")")/$n`:
		default:
			if !strings.HasPrefix(line, "#") {
				return false
			}
		}
	}
	return false
}

// readShort reads a file of a few lines, and the beginning of a longer one.
func readShort(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data := make([]byte, 4096)
	n, err := file.ReadAt(data, 0)
	if n == 0 && err != nil {
		return "", err
	}
	return string(data[:n]), nil
}

// hasPrePushHook reports whether a push in dir would run a hook in the user's
// terminal. What cannot be found out counts as one: a push that leaves a hook
// out is for the user to decide.
func hasPrePushHook(ctx context.Context, dir string) bool {
	found, err := gitHooks(ctx, dir, pushHooks...)
	return err != nil || len(found) > 0
}
