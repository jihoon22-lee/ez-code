package ade

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type gitVersion struct {
	mode string
	data []byte
}

var errGitConflict = errors.New("Git index contains unresolved stages")

func (v gitVersion) binary() bool {
	return (v.mode != "" && v.mode != "100644" && v.mode != "100755") ||
		bytes.IndexByte(v.data, 0) >= 0 || !utf8.Valid(v.data)
}

func (g gitWorkspace) headEntry(ctx context.Context, path string) (gitEntry, error) {
	return g.treeEntry(ctx, g.head, path)
}

// treeEntry is the entry of a path below the Workspace's folder in a commit or
// a tree.
func (g gitWorkspace) treeEntry(ctx context.Context, tree, path string) (gitEntry, error) {
	if tree == "" {
		return gitEntry{}, nil
	}
	out, err := g.git(ctx, 8192, "ls-tree", "-z", "--full-tree", tree, "--", g.prefix+path)
	if err != nil || len(out) == 0 {
		return gitEntry{}, err
	}
	row, remaining, ok := bytes.Cut(out, []byte{0})
	head, name, named := bytes.Cut(row, []byte{'\t'})
	fields := strings.Fields(string(head))
	if !ok || len(remaining) != 0 || !named || string(name) != g.prefix+path || len(fields) != 3 ||
		(fields[1] != "blob" && fields[1] != "commit" && fields[1] != "tree") || !validGitOID(fields[2]) {
		return gitEntry{}, errors.New("invalid Git tree entry")
	}
	if fields[1] == "tree" {
		return gitEntry{}, nil
	}
	return gitEntry{mode: fields[0], oid: fields[2]}, nil
}

func (g gitWorkspace) blob(ctx context.Context, entry gitEntry) (gitVersion, error) {
	version := gitVersion{mode: entry.mode}
	if entry.mode == "" || version.binary() {
		return version, nil
	}
	data, err := g.git(ctx, gitBlobLimit, "cat-file", "blob", entry.oid)
	if err != nil {
		return version, err
	}
	version.data = data
	return version, nil
}

func (g gitWorkspace) worktreeVersion(path string, entry gitEntry, fileMode bool) (gitVersion, error) {
	if entry.mode == "160000" {
		return gitVersion{mode: entry.mode}, nil
	}
	stat, err := workspaceLstat(g.root, path)
	if errors.Is(err, os.ErrNotExist) {
		return gitVersion{}, nil
	}
	if err != nil {
		return gitVersion{}, err
	}
	mode := workMode(stat)
	if mode != "100644" && mode != "100755" {
		return gitVersion{}, os.ErrPermission
	}
	data, _, err := readWorkspaceBytes(g.root, path, gitBlobLimit)
	if errors.Is(err, errWorkspaceLarge) {
		return gitVersion{}, errGitOutputLimit
	}
	if err != nil {
		return gitVersion{}, err
	}
	if !fileMode && (entry.mode == "100644" || entry.mode == "100755") {
		mode = entry.mode
	}
	return gitVersion{mode: mode, data: data}, nil
}

func gitDiffName(prefix, path string) string {
	name := prefix + path
	if strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' || r == '\\'
	}) >= 0 {
		return strconv.Quote(name)
	}
	return name
}

func snapshotName(dir, name string, version gitVersion) (string, error) {
	if version.mode == "" {
		return "/dev/null", nil
	}
	mode := os.FileMode(0o600)
	if version.mode == "100755" {
		mode = 0o700
	}
	return name, os.WriteFile(filepath.Join(dir, name), version.data, mode)
}

func renderGitPatch(raw []byte, path string, before, after string) string {
	oldName, newName := gitDiffName("a/", path), gitDiffName("b/", path)
	lines := strings.Split(string(raw), "\n")
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "@@"):
			return strings.Join(lines, "\n")
		case strings.HasPrefix(line, "diff --git "):
			lines[i] = "diff --git " + oldName + " " + newName
		case strings.HasPrefix(line, "--- "):
			if before != "/dev/null" {
				lines[i] = "--- " + oldName
			}
		case strings.HasPrefix(line, "+++ "):
			if after != "/dev/null" {
				lines[i] = "+++ " + newName
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (g gitWorkspace) fileMode(ctx context.Context) (bool, error) {
	if g.hasFileMode {
		return g.fileModeVal, nil
	}
	out, err := g.git(ctx, 16, "config", "--type=bool", "--get", "core.filemode")
	if err != nil && !gitExit(err, 1) {
		return false, err
	}
	return string(out) != "false\n", nil
}

func (g gitWorkspace) diff(ctx context.Context, path, side string) (gitDiff, error) {
	result := gitDiff{Path: path, Side: side}
	index, truncated, err := g.index(ctx, path)
	if truncated {
		result.Truncated = true
		return result, nil
	}
	if err != nil {
		return result, err
	}
	entry := index[path]
	if entry.stage != 0 {
		return result, errGitConflict
	}
	if side == "unstaged" && entry.flags&(0x40000000|0x8000) != 0 {
		return result, nil
	}
	current, err := g.blob(ctx, entry)
	if errors.Is(err, errGitOutputLimit) {
		result.Truncated = true
		return result, nil
	}
	if err != nil {
		return result, err
	}
	var before, after gitVersion
	if side == "staged" {
		head, lookupErr := g.headEntry(ctx, path)
		if lookupErr != nil {
			return result, lookupErr
		}
		before, err = g.blob(ctx, head)
		after = current
	} else {
		fileMode, modeErr := g.fileMode(ctx)
		if modeErr != nil {
			return result, modeErr
		}
		before = current
		after, err = g.worktreeVersion(path, entry, fileMode)
	}
	if errors.Is(err, errGitOutputLimit) {
		result.Truncated = true
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if before.binary() || after.binary() {
		result.Binary = true
		return result, nil
	}
	if before.mode == after.mode && bytes.Equal(before.data, after.data) {
		return result, nil
	}
	result.Diff, result.Truncated, err = snapshotPatch(ctx, path, before, after)
	return result, err
}

func snapshotPatch(ctx context.Context, path string, before, after gitVersion) (string, bool, error) {
	dir, err := os.MkdirTemp("/tmp", "ez-git-diff-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	oldName, err := snapshotName(dir, "before", before)
	if err != nil {
		return "", false, err
	}
	newName, err := snapshotName(dir, "after", after)
	if err != nil {
		return "", false, err
	}
	data, err := readGit(ctx, dir, gitDiffLimit, "diff", "--no-index", "--no-ext-diff",
		"--no-textconv", "--no-color", "--", oldName, newName)
	if errors.Is(err, errGitOutputLimit) {
		if at := bytes.LastIndexByte(data, '\n'); at >= 0 {
			data = data[:at+1]
		}
		return renderGitPatch(data, path, oldName, newName), true, nil
	}
	if err != nil && !gitExit(err, 1) {
		return "", false, err
	}
	return renderGitPatch(data, path, oldName, newName), false, nil
}

func gitDiffError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrPermission), errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV),
		errors.Is(err, errWorkspaceSpecial):
		http.Error(w, "이 작업 경로의 파일은 읽을 수 없습니다.", http.StatusForbidden)
	case errors.Is(err, errGitConflict):
		http.Error(w, "Git 충돌이 해결된 뒤 차이를 다시 확인하세요.", http.StatusConflict)
	default:
		gitUnavailable(w, err)
	}
}
