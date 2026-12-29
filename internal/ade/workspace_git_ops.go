package ade

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type branchCacheEntry struct {
	branch  string
	expires time.Time
}

var (
	branchCacheMu    sync.RWMutex
	branchCache      = map[string]branchCacheEntry{}
	branchRefreshing = map[string]bool{}
)

func invalidateBranchCache(dir string) {
	if dir == "" {
		return
	}
	branchCacheMu.Lock()
	delete(branchCache, dir)
	branchCacheMu.Unlock()
}

type gitFlatChange struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Staged bool   `json:"staged"`
}

type gitCommitSummary struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Date    string `json:"date"`
}

// workspaceGitBranchCached returns the cached branch without performing blocking
// filesystem I/O under State.mu. If the cache entry is missing or expired, it returns
// the last known branch (if any) and refreshes asynchronously in the background
// (singleflight per dir so concurrent callers don't spawn duplicate goroutines).
func workspaceGitBranchCached(dir string) string {
	if dir == "" {
		return ""
	}
	now := time.Now()
	branchCacheMu.RLock()
	entry, ok := branchCache[dir]
	refreshing := branchRefreshing[dir]
	branchCacheMu.RUnlock()
	if ok && now.Before(entry.expires) {
		return entry.branch
	}
	if !refreshing {
		branchCacheMu.Lock()
		if !branchRefreshing[dir] {
			branchRefreshing[dir] = true
			go func(target string) {
				defer func() {
					branchCacheMu.Lock()
					delete(branchRefreshing, target)
					branchCacheMu.Unlock()
				}()
				workspaceGitBranch(target)
			}(dir)
		}
		branchCacheMu.Unlock()
	}
	if ok {
		return entry.branch
	}
	return ""
}

// workspaceGitBranch reads the active Git branch (or short detached HEAD)
// directly from .git/HEAD without spawning a subprocess, cached briefly so
// repeated lookups stay fast.
func workspaceGitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	now := time.Now()
	branchCacheMu.RLock()
	if entry, ok := branchCache[dir]; ok && now.Before(entry.expires) {
		branchCacheMu.RUnlock()
		return entry.branch
	}
	branchCacheMu.RUnlock()

	branch := readWorkspaceGitBranchUncached(dir)
	branchCacheMu.Lock()
	if len(branchCache) > 256 {
		clear(branchCache)
	}
	branchCache[dir] = branchCacheEntry{branch: branch, expires: now.Add(3 * time.Second)}
	branchCacheMu.Unlock()
	return branch
}

func readWorkspaceGitBranchUncached(dir string) string {
	if dir == "" {
		return ""
	}
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return ""
	}
	gitDir := dotGit
	if !info.IsDir() {
		raw, err := os.ReadFile(dotGit)
		if err != nil {
			return ""
		}
		line := strings.TrimSpace(string(raw))
		target, ok := strings.CutPrefix(line, "gitdir:")
		if !ok {
			return ""
		}
		target = strings.TrimSpace(target)
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		gitDir = filepath.Clean(target)
	}
	headBytes, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(headBytes))
	if ref, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return strings.TrimSpace(ref)
	}
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		return strings.TrimPrefix(strings.TrimSpace(ref), "refs/")
	}
	if len(head) >= 7 && validGitOID(head) {
		return head[:7]
	}
	return ""
}

func (g gitWorkspace) branches(ctx context.Context) []string {
	out, err := g.git(ctx, 64<<10, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads")
	if errors.Is(err, errGitOutputLimit) {
		// The most recently committed branches fit; a cut name is dropped.
		out, err = out[:bytes.LastIndexByte(out, '\n')+1], nil
	}
	if err != nil {
		return nil
	}
	var list []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			list = append(list, line)
		}
	}
	return list
}

func (g gitWorkspace) recentCommits(ctx context.Context, limit int) []gitCommitSummary {
	if g.head == "" || limit <= 0 {
		return nil
	}
	out, err := g.git(ctx, 64<<10, "log", "-n", "12", "--format=%h%x1f%s%x1f%an%x1f%ar")
	if err != nil {
		return nil
	}
	var commits []gitCommitSummary
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 4 {
			continue
		}
		commits = append(commits, gitCommitSummary{
			Hash:    parts[0],
			Subject: parts[1],
			Author:  parts[2],
			Date:    parts[3],
		})
	}
	return commits
}

func (g gitWorkspace) stagePath(ctx context.Context, path string) error {
	_, err := g.git(ctx, 16<<10, "add", "--", path)
	return err
}

func (g gitWorkspace) unstagePath(ctx context.Context, path string) error {
	if g.head == "" {
		_, err := g.git(ctx, 16<<10, "rm", "--cached", "-q", "--", path)
		return err
	}
	_, err := g.git(ctx, 16<<10, "reset", "-q", "HEAD", "--", path)
	return err
}

// withinPrefix reports whether every path of a NUL-separated list, relative
// to the repository's top, lies in the Workspace's folder.
func (g gitWorkspace) withinPrefix(list []byte) bool {
	for _, path := range strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		if path != "" && !strings.HasPrefix(path, g.prefix) {
			return false
		}
	}
	return true
}

// stagedOutside reports whether the index holds a change outside the
// Workspace's folder. A commit takes the whole index, so in a sub-folder
// Workspace it would also commit what was staged elsewhere in the repository.
func (g gitWorkspace) stagedOutside(ctx context.Context) (bool, error) {
	if g.prefix == "" {
		return false, nil
	}
	// Without --relative the names are the repository's, whatever the cwd.
	out, err := g.git(ctx, 1<<20, "diff", "--cached", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv")
	if err != nil {
		return false, err
	}
	return !g.withinPrefix(out), nil
}

// stashWithin reports whether applying or dropping the stash, a name or the
// commit of an entry, changes only the Workspace's folder. Stashes belong to
// the whole repository, so a sub-folder Workspace lists those made elsewhere
// too.
func (g gitWorkspace) stashWithin(ctx context.Context, stash string) (bool, error) {
	if g.prefix == "" {
		return true, nil
	}
	out, err := g.git(ctx, 1<<20, "stash", "show", "--include-untracked", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", stash)
	if err != nil {
		return false, err
	}
	return g.withinPrefix(out), nil
}

func gitAuthorIdentity(ctx context.Context, dir string) (string, string) {
	readCfg := func(global bool, key string) string {
		args := []string{"config"}
		if global {
			args = append(args, "--global")
		} else {
			args = append(args, "--local")
		}
		args = append(args, "--get", key)
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Dir = dir
		env := []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0"}
		if home := os.Getenv("HOME"); home != "" {
			env = append(env, "HOME="+home)
		}
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	name := readCfg(false, "user.name")
	if name == "" {
		name = readCfg(true, "user.name")
	}
	if name == "" {
		name = "ez-code"
	}
	email := readCfg(false, "user.email")
	if email == "" {
		email = readCfg(true, "user.email")
	}
	if email == "" {
		email = "ez-code@local"
	}
	return name, email
}

func (s *State) gitStageAll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if !input(w, r, &in) {
		return
	}
	if in.Action != "stage" && in.Action != "unstage" {
		http.Error(w, "action은 stage 또는 unstage여야 합니다.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	// "." is the Workspace's folder: without it `add -A` and `reset` act on
	// the whole repository when the Workspace is one of its sub-folders.
	if in.Action == "stage" {
		if reason, err := g.blocked(ctx, gitGuard{}); gitRefused(w, reason, err) {
			return
		}
		_, err = g.git(ctx, 16<<10, "add", "-A", "--", ".")
	} else if g.head == "" {
		_, err = g.git(ctx, 16<<10, "rm", "-r", "--cached", "-q", ".")
	} else {
		_, err = g.git(ctx, 16<<10, "reset", "-q", "HEAD", "--", ".")
	}
	if err != nil {
		http.Error(w, "스테이징을 변경하지 못했습니다.", http.StatusBadGateway)
		return
	}
	s.emitWorkspaceChanged(workspace.ID, "git")
	w.WriteHeader(http.StatusNoContent)
}

func (s *State) gitCommit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message string `json:"message"`
	}
	if !input(w, r, &in) {
		return
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" || len(msg) > 8192 {
		http.Error(w, "커밋 메시지를 입력하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	if reason, err := g.commitStaged(ctx, workspace.Directory, msg); gitRefused(w, reason, err) {
		return
	}
	hash, _ := g.git(ctx, 128, "rev-parse", "--short", "HEAD")
	s.emitWorkspaceChanged(workspace.ID, "git")
	writeJSON(w, obj{"ok": true, "commit": strings.TrimSpace(string(hash))})
}

// commitStaged commits what is staged below the Workspace's folder. A reason
// says why it was not done.
func (g gitWorkspace) commitStaged(ctx context.Context, directory, message string) (reason string, err error) {
	// Every command here pins commit.gpgSign off. A commit the repository or
	// the user wants signed is refused, not made without its signature.
	drivers, err := readGitDrivers(ctx, workspaceFDPath(g.root))
	if err != nil {
		return "", err
	}
	if drivers.signing {
		return gitSigningReason, nil
	}
	if outside, err := g.stagedOutside(ctx); err != nil {
		return "", err
	} else if outside {
		return "작업 경로 밖에 스테이징된 변경이 있어 커밋하지 않았습니다. 저장소 루트에서 확인하세요.", nil
	}
	name, email := gitAuthorIdentity(ctx, directory)
	identity := []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
	if _, err = gitCommand(ctx, workspaceFDPath(g.root), 16<<10, identity, "commit", "-m", message); err != nil {
		return "커밋을 완료하지 못했습니다. 스테이징된 변경이 있는지 확인하세요.", nil
	}
	return "", nil
}

const prePushHookReason = "이 저장소에는 pre-push 훅이 있습니다. ez-code의 Push는 저장소 훅을 실행하지 않으므로, 훅이 필요한 Push(Git LFS, 푸시 전 검사 등)는 터미널에서 git push로 실행하세요."

func (s *State) gitCheckout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Branch string `json:"branch"`
		Create bool   `json:"create"`
	}
	if !input(w, r, &in) {
		return
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" || len(branch) > 200 || strings.HasPrefix(branch, "-") {
		http.Error(w, "올바른 브랜치 이름을 입력하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	if _, err := g.git(ctx, 256, "check-ref-format", "--branch", branch); err != nil {
		http.Error(w, "유효하지 않은 Git 브랜치 이름입니다.", http.StatusBadRequest)
		return
	}
	// The name is a local branch and nothing else. `git checkout <name>`
	// restores the path <name> when no branch has that name, discarding an
	// uncommitted edit; `git switch` takes no paths, and the branch list the
	// client chooses from holds exactly refs/heads, so no remote-tracking
	// guess is needed either.
	_, err = g.git(ctx, 256, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	exists := err == nil
	if err != nil && !gitExit(err, 1) {
		gitUnavailable(w, err)
		return
	}
	args := []string{"switch", "--no-guess", branch}
	switch {
	case in.Create && exists:
		http.Error(w, "이미 있는 브랜치입니다. 다른 이름을 입력하세요.", http.StatusConflict)
		return
	case in.Create:
		args = []string{"switch", "--no-guess", "-c", branch}
	case !exists:
		http.Error(w, "브랜치를 찾을 수 없습니다. 목록을 새로고침한 뒤 다시 선택하세요.", http.StatusNotFound)
		return
	}
	if !in.Create {
		// A new branch starts at HEAD and writes no file. A switch replaces
		// the files that are checked out with those of the branch, so the
		// paths of both are examined.
		if reason, err := g.blocked(ctx, gitGuard{whole: true}); gitRefused(w, reason, err) {
			return
		}
		if reason, err := g.blocked(ctx, gitGuard{source: "refs/heads/" + branch}); gitRefused(w, reason, err) {
			return
		}
	}
	if _, err := g.git(ctx, 16<<10, args...); err != nil {
		http.Error(w, "브랜치를 전환하지 못했습니다. 커밋되지 않은 변경을 확인하세요.", http.StatusConflict)
		return
	}
	invalidateBranchCache(workspace.Directory)
	// Broadcast updated project workspace branch names
	s.mu.Lock()
	s.emit("", "projects", s.projectList())
	s.emit("", "workspace-changed", obj{"workspace": workspace.ID, "kinds": []string{"files", "git"}, "branch": branch})
	s.mu.Unlock()
	writeJSON(w, obj{"ok": true, "branch": branch})
}

func (s *State) gitDiscard(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if !input(w, r, &in) {
		return
	}
	if !validGitPath(in.Path) {
		http.Error(w, "올바른 파일 경로를 입력하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	// Check whether the file is tracked in the index
	tracked, _, err := g.index(ctx, in.Path)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	if _, ok := tracked[in.Path]; ok {
		if reason, err := g.blocked(ctx, gitGuard{}, in.Path); gitRefused(w, reason, err) {
			return
		}
		if _, err := g.git(ctx, 16<<10, "checkout", "--", in.Path); err != nil {
			http.Error(w, "변경 사항을 되돌리지 못했습니다.", http.StatusConflict)
			return
		}
	} else {
		// Untracked file: remove cleanly inside workspace root
		if _, err := g.git(ctx, 16<<10, "clean", "-f", "--", in.Path); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				http.Error(w, "추적되지 않은 파일을 제거하지 못했습니다.", http.StatusConflict)
				return
			}
		}
	}
	s.emitWorkspaceChanged(workspace.ID, "files", "git")
	w.WriteHeader(http.StatusNoContent)
}

func validGitShortOID(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (s *State) gitCommitDiff(w http.ResponseWriter, r *http.Request) {
	hash := strings.TrimSpace(r.PathValue("hash"))
	if !validGitShortOID(hash) {
		http.Error(w, "올바른 커밋 해시를 확인하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	const maxCommitDiff = 256 << 10
	out, err := g.git(ctx, maxCommitDiff+1, "show", "--stat", "--patch", "--no-color", "--no-ext-diff", hash)
	if err != nil && !errors.Is(err, errGitOutputLimit) {
		http.Error(w, "커밋 정보를 조회할 수 없습니다.", http.StatusNotFound)
		return
	}
	truncated := len(out) > maxCommitDiff
	if truncated {
		out = out[:maxCommitDiff]
	}
	writeJSON(w, obj{
		"hash":      hash,
		"diff":      string(out),
		"truncated": truncated,
	})
}

func (s *State) emitWorkspaceChanged(workspaceID string, kinds ...string) {
	if workspaceID == "" {
		return
	}
	s.mu.Lock()
	s.emit("", "workspace-changed", obj{"workspace": workspaceID, "kinds": kinds})
	s.mu.Unlock()
}

// gitHunk applies a single unified-diff hunk patch for stage / unstage / discard.
func (s *State) gitHunk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
		Patch  string `json:"patch"`
	}
	if !inputLimit(w, r, &in, 512<<10) {
		return
	}
	if in.Action != "stage" && in.Action != "unstage" && in.Action != "discard" {
		http.Error(w, "action은 stage, unstage, discard 중 하나여야 합니다.", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(in.Patch) == "" || !strings.Contains(in.Patch, "@@") {
		http.Error(w, "유효한 Unified Diff Hunk 패치를 전달하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	file, err := os.CreateTemp("", "ez-hunk-*.patch")
	if err != nil {
		http.Error(w, "임시 패치 파일을 생성할 수 없습니다.", http.StatusInternalServerError)
		return
	}
	defer os.Remove(file.Name())
	patch := in.Patch
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	if _, err := file.WriteString(patch); err != nil {
		_ = file.Close()
		http.Error(w, "패치 파일을 기록할 수 없습니다.", http.StatusInternalServerError)
		return
	}
	if err := file.Close(); err != nil {
		http.Error(w, "패치 파일을 닫을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	// The diff the patch was cut from names paths from the Workspace's
	// folder, and Git reads the paths of a patch with "diff --git" headers
	// from the top of the repository: in a sub-folder Workspace it would
	// pass over every one of them and report success. The folder is put
	// back in front. A patch without those headers Git reads from the
	// folder it runs in already.
	apply := []string{"apply"}
	if g.prefix != "" && gitHeaderPatch(patch) {
		apply = append(apply, "--directory="+g.prefix)
	}
	if in.Action != "unstage" {
		// The patch was made from unfiltered content. Unstaging moves what
		// the index already holds and needs no filter. Only the paths the
		// patch touches matter; when they cannot be told for certain,
		// every path is examined, as for an operation on everything.
		guard, touched := gitGuard{whole: true}, []string(nil)
		if paths, ok := g.patchPaths(ctx, patch, slices.Concat(apply, []string{"--numstat", "-z", "--", file.Name()})); ok {
			guard, touched = gitGuard{}, paths
		}
		if reason, err := g.blocked(ctx, guard, touched...); gitRefused(w, reason, err) {
			return
		}
	}
	switch in.Action {
	case "stage":
		apply = append(apply, "--cached", "--whitespace=nowarn", "--", file.Name())
	case "unstage":
		apply = append(apply, "--cached", "--reverse", "--whitespace=nowarn", "--", file.Name())
	case "discard":
		apply = append(apply, "--reverse", "--whitespace=nowarn", "--", file.Name())
	}
	if _, err := g.git(ctx, 16<<10, apply...); err != nil {
		http.Error(w, "Hunk 패치를 적용하지 못했습니다. 변경 사항을 새로고침 후 다시 시도하세요.", http.StatusConflict)
		return
	}
	if in.Action == "discard" {
		s.emitWorkspaceChanged(workspace.ID, "files", "git")
	} else {
		s.emitWorkspaceChanged(workspace.ID, "git")
	}
	w.WriteHeader(http.StatusNoContent)
}

// gitHeaderPatch reports whether the patch names a file with a "diff --git"
// line, which is how Git tells its own format from a plain unified diff. The
// lines of a hunk start with a space, a sign or a backslash, so such a line
// is a header.
func gitHeaderPatch(patch string) bool {
	return strings.HasPrefix(patch, "diff --git ") || strings.Contains(patch, "\ndiff --git ")
}

// patchPaths returns the paths, relative to the Workspace, that the patch
// changes when it is applied from there. Git lists them, by the same reading
// of the patch that applies it: list is that apply command, asked for
// --numstat -z. ok is false when the listing does not settle which contents
// move: Git does not read the patch, the patch renames or copies (the listing
// names only one side), a path is not plainly inside the Workspace, or
// nothing is listed.
func (g gitWorkspace) patchPaths(ctx context.Context, patch string, list []string) (paths []string, ok bool) {
	for line := range strings.SplitSeq(patch, "\n") {
		// Lines of a hunk start with a space, a sign or a backslash, so
		// these are headers.
		for _, header := range []string{"rename from ", "rename to ", "copy from ", "copy to "} {
			if strings.HasPrefix(line, header) {
				return nil, false
			}
		}
	}
	// A patch is at most 512 KiB and names every path it lists, so the
	// listing fits and is never cut.
	out, err := g.git(ctx, 1<<20, list...)
	if err != nil {
		return nil, false
	}
	for record := range strings.SplitSeq(string(out), "\x00") {
		if record == "" {
			continue
		}
		// "added TAB deleted TAB path", the path from the top of the
		// repository.
		fields := strings.SplitN(record, "\t", 3)
		if len(fields) != 3 || !strings.HasPrefix(fields[2], g.prefix) {
			return nil, false
		}
		inside := fields[2][len(g.prefix):]
		if inside == "" || path.Clean(inside) != inside || inside == ".." || strings.HasPrefix(inside, "../") || path.IsAbs(inside) {
			return nil, false
		}
		paths = append(paths, inside)
	}
	return paths, len(paths) > 0
}

// gitCommitMessage synthesizes a concise Conventional Commit message from staged (or unstaged) changes.
func (s *State) gitCommitMessage(w http.ResponseWriter, r *http.Request) {
	_, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	status, err := g.status(ctx)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	source := status.Staged
	if len(source) == 0 {
		source = status.Unstaged
	}
	if len(source) == 0 {
		writeJSON(w, obj{"message": ""})
		return
	}
	added, modified, deleted, docsOnly, testsOnly := 0, 0, 0, true, true
	scopes := map[string]int{}
	names := make([]string, 0, 3)
	for _, item := range source {
		st := strings.ToLower(strings.TrimSpace(item.Status))
		switch st {
		case "added", "untracked", "copied", "a", "?":
			added++
		case "deleted", "d":
			deleted++
		default:
			modified++
		}
		lower := strings.ToLower(item.Path)
		if !strings.HasSuffix(lower, ".md") && !strings.HasPrefix(lower, "docs/") {
			docsOnly = false
		}
		if !strings.Contains(lower, "test") && !strings.Contains(lower, "spec") {
			testsOnly = false
		}
		dir := filepath.Dir(item.Path)
		if dir != "." && dir != "" {
			top := strings.Split(dir, "/")[0]
			if top != "" && top != "." {
				scopes[top]++
			}
		}
		if len(names) < 3 {
			names = append(names, filepath.Base(item.Path))
		}
	}
	kind := "chore"
	switch {
	case docsOnly:
		kind = "docs"
	case testsOnly:
		kind = "test"
	case added > 0 && modified == 0 && deleted == 0:
		kind = "feat"
	case deleted > 0 && added == 0 && modified == 0:
		kind = "refactor"
	default:
		kind = "feat"
	}
	topScope := ""
	topCount := 0
	for sc, cnt := range scopes {
		if cnt > topCount {
			topScope, topCount = sc, cnt
		}
	}
	prefix := kind
	if topScope != "" {
		prefix = kind + "(" + topScope + ")"
	}
	summary := strings.Join(names, ", ")
	if len(source) > len(names) {
		summary += " 외 " + itoa(len(source)-len(names)) + "개 파일 변경"
	} else {
		summary += " 업데이트"
	}
	writeJSON(w, obj{"message": prefix + ": " + summary})
}

func (g gitWorkspace) aheadBehind(ctx context.Context) (int, int) {
	if g.head == "" {
		return 0, 0
	}
	out, err := g.git(ctx, 128, "rev-list", "--left-right", "--count", "HEAD...@{u}")
	if err != nil {
		return 0, 0
	}
	var ahead, behind int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d\t%d", &ahead, &behind); err != nil {
		_, _ = fmt.Sscanf(strings.TrimSpace(string(out)), "%d %d", &ahead, &behind)
	}
	return ahead, behind
}

// Remote Git commands need the user's own configuration: credential helpers,
// ssh settings and proxies from the system and global files. They must not
// take the same settings from the repository's config file, which anything
// that can write into the workspace (an agent following an injected prompt)
// can change: a hook, core.sshCommand, core.fsmonitor or credential.helper
// there would run inside the Daemon with the user's SSH agent and GitHub
// login the next time the user clicks Pull or Push.
//
// Git has no switch that ignores one scope, so the commands get overrides
// through GIT_CONFIG_COUNT. They are read after the repository's file and
// are inherited by every git a child (gh) starts.
//
// The repository's settings that decide where a command connects, what it
// trusts and sends, and what an ssh remote runs cannot be taken back that
// way, and the command is refused instead (see remoteConfigRefusal). The
// remote's URL and push URL still are the repository's: they say which
// remote it is, and transports other than https and ssh are refused
// (GIT_ALLOW_PROTOCOL). Hooks are off for the user's own hooks too, so a Git
// LFS pre-push hook does not upload objects from here. A filter the user's
// own configuration defines still runs when a pull checks files out; one
// that only the repository defines does not, and the pull is refused when a
// path that is checked out or that the pull would write uses it (see
// gitBlocked and gitPull).

// gitPrograms are the single-valued settings naming a program Git may run.
// Each is pinned to the user's value, or to Git's built-in default when the
// user has none or the command reads no configuration of the user. core.alternateRefsCommand
// has no value that means "unset": without a user setting it lists no
// alternate tips, which only costs a repository with alternates some
// negotiation.
//
// fetch.bundleURI names no program but an address a fetch downloads bundles
// from before it asks the remote. An empty value switches it off, the last
// value counts, and a fetch without bundles gets the same from the remote:
// so it is pinned the same way rather than refused (see
// remoteSettingRefused).
var gitPrograms = []struct {
	key      string
	synonyms []string
	fallback string
}{
	{"core.sshCommand", nil, "ssh"},
	{"core.askPass", nil, ""},
	{"core.alternateRefsCommand", nil, "true"},
	{"gpg.program", []string{"gpg.openpgp.program"}, "gpg"},
	{"gpg.ssh.program", nil, "ssh-keygen"},
	{"gpg.x509.program", nil, "gpgsm"},
	{"gpg.ssh.defaultKeyCommand", nil, ""},
	{"fetch.bundleURI", nil, ""},
}

// repositoryConfigOverrides returns the GIT_CONFIG_* environment that takes
// hooks, the filesystem monitor, program settings, drivers and credential
// helpers away from the repository's own configuration while keeping the
// user's. git is the program the command will run and env its environment.
// A setting no override can take back refuses the command instead: the
// error is then a gitRemoteRefusal that says which.
func repositoryConfigOverrides(ctx context.Context, git, dir string, env []string) ([]string, error) {
	entries, err := readGitConfigScopes(ctx, git, dir, env)
	if err != nil {
		return nil, err
	}
	// Only the repository's own files: no command here uses the network
	// inside a submodule (fetch.recurseSubmodules and submodule.recurse are
	// pinned off, and push reads the later of push.recurseSubmodules and
	// submodule.recurse).
	if reason := remoteConfigRefusal(entries); reason != "" {
		return nil, gitRemoteRefusal(reason)
	}
	// A pull or a checkout of a pull request looks for changes inside the
	// submodules that are checked out, with their own filters.
	inner, err := submoduleConfig(ctx, git, dir, append(slices.Clone(env), gitConfigEnv(gitProgramPairs(entries, false))...))
	if err != nil {
		return nil, err
	}
	out := gitConfigEnv(gitProgramPairs(append(entries, inner...), false))
	// A Git older than 2.31 ignores GIT_CONFIG_COUNT without a word. Ask the
	// same program, in the same place, what it will use before trusting it.
	probe := exec.CommandContext(ctx, git, "config", "--get", "core.hooksPath")
	probe.Dir = dir
	probe.Env = append(slices.Clone(env), out...)
	if effective, err := probe.Output(); err != nil || string(effective) != "/dev/null\n" {
		return nil, errors.New("Git does not apply configuration overrides")
	}
	return out, nil
}

// gitRemoteRefusal is why a command that uses the network is not run: a
// setting of the repository's own configuration that it would have to follow.
type gitRemoteRefusal string

func (r gitRemoteRefusal) Error() string { return string(r) }

// gitTransferTuning are the http.* variables that tune a transfer and change
// neither where Git connects nor what it trusts or sends: buffer and request
// sizes, timeouts, keep-alive, retries, the HTTP version, and FTP's passive
// mode (FTP is never allowed). The repository may set them.
var gitTransferTuning = []string{
	"postbuffer", "lowspeedlimit", "lowspeedtime", "keepalivecount", "keepaliveidle", "keepaliveinterval",
	"maxrequests", "minsessions", "maxretries", "maxretrytime", "retryafter", "version", "noepsv",
}

// remoteSettingRefused reports whether key, as Git lists it, is a setting a
// network command does not run under when the repository's own files set it.
// Each is refused rather than overridden: an override read after the
// repository's file would not take it back, or the command would then
// connect otherwise than the user's terminal does without a word.
//
//   - url.<base>.insteadOf and pushInsteadOf: of every rewrite whose prefix
//     a URL starts with, Git takes the longest, and of equal ones the first
//     it read. A later scope can add a rewrite but not remove one.
//   - http.<url>.<variable>: Git uses the value of the most specific URL
//     that matches, and a value without a URL, read later, does not replace
//     it.
//   - http.<variable>, the rest: several have no value that means "unset"
//     (an empty http.proxy also switches off the proxy the environment
//     names; an empty sslCAInfo is a file name), and the others decide whom
//     the command trusts and what it sends: without them a fetch that
//     needs one fails for a reason it does not give. A variable a later Git
//     adds is refused until it is looked at; only gitTransferTuning stays
//     with the repository.
//   - remote.<name>.proxy and proxyAuthMethod: as http.proxy.
//   - remote.<name>.uploadpack and receivepack: the command an ssh remote is
//     asked to run, on the remote host with the user's login. Git keeps the
//     first one it reads, so a later value changes nothing; and a
//     repository that needs its own would fail without it.
//
// A setting an override does take back, and without which the command does
// the same, is overridden instead: fetch.bundleURI (see gitPrograms).
func remoteSettingRefused(key string) bool {
	section, rest, found := strings.Cut(key, ".")
	if !found {
		return false
	}
	// Git lists the section and the variable in lower case, and the
	// subsection (a URL or a remote's name, which may hold dots) as written.
	_, variable, scoped := cutLast(rest, ".")
	if !scoped {
		variable = rest
	}
	section, variable = strings.ToLower(section), strings.ToLower(variable)
	switch section {
	case "url":
		return true
	case "http":
		return !slices.Contains(gitTransferTuning, variable)
	case "remote":
		return scoped && slices.Contains([]string{"proxy", "proxyauthmethod", "uploadpack", "receivepack"}, variable)
	}
	return false
}

// remoteConfigRefusal says why a fetch, pull, push or gh command does not run
// with the configuration in entries, or "" when it may: the first setting of
// the repository's own files that changes the connection (see
// remoteSettingRefused), named without the user name and password a URL in
// it may hold (see maskedUserinfo). The same settings in the user's own files
// are the user's and are followed.
func remoteConfigRefusal(entries []gitConfigEntry) string {
	for _, entry := range entries {
		if !entry.own() && remoteSettingRefused(entry.key) {
			return fmt.Sprintf("저장소 설정에 원격 연결을 바꾸는 항목(%s)이 있습니다. ez-code는 저장소 설정이 바꾼 연결로 원격 명령을 실행하지 않으므로 이 작업은 터미널에서 실행하세요.", maskedUserinfo(entry.key))
		}
	}
	return ""
}

// maskedUserinfo is key, as Git lists it, with what may be a URL's user name
// and password replaced by "***": everything before the last "@", back to a
// scheme's "://" or, in the scp-like form (user@host:path), to the start of
// the subsection. A URL rewrite or a URL-scoped http setting may carry a
// token there; the rest of the key still says which setting it is. Only a
// subsection can hold "@" or "://", so the section and the variable stay.
func maskedUserinfo(key string) string {
	at := strings.LastIndex(key, "@")
	if at < 0 {
		return key
	}
	start := strings.Index(key, ".") + 1
	if scheme := strings.Index(key, "://"); scheme >= 0 && scheme < at {
		start = scheme + len("://")
	}
	if start > at {
		start = 0
	}
	return key[:start] + "***" + key[at:]
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// remoteGitEnv is the environment of a fetch, pull or push in dir: the
// user's credentials and network settings, https and ssh only, and the
// overrides above. Without the overrides the command must not run.
func remoteGitEnv(ctx context.Context, dir string) ([]string, error) {
	env := []string{
		"PATH=/usr/bin:/bin:/usr/local/bin",
		"LANG=C", "LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=https:ssh",
	}
	for _, key := range []string{"HOME", "USER", "SSH_AUTH_SOCK", "XDG_CONFIG_HOME", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	overrides, err := repositoryConfigOverrides(ctx, "/usr/bin/git", dir, env)
	if err != nil {
		return nil, err
	}
	return append(env, overrides...), nil
}

// hasPrePushHook reports whether Git, left to the repository's and the
// user's configuration, would run a pre-push hook in dir: the one in the
// hooks directory, or one the configuration names (Git 2.54 and later).
// Only the path is resolved and the configuration listed; nothing either
// names is run.
func hasPrePushHook(ctx context.Context, dir string, env []string) bool {
	plain := slices.DeleteFunc(slices.Clone(env), func(entry string) bool { return strings.HasPrefix(entry, "GIT_CONFIG_") })
	if entries, err := readGitConfigScopes(ctx, "/usr/bin/git", dir, plain); err != nil || gitConfiguredHook(entries, "pre-push") {
		// remoteGitEnv listed the same configuration a moment ago: a
		// listing that fails now is no ground to push without the hook.
		return true
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/git", "rev-parse", "--path-format=absolute", "--git-path", "hooks/pre-push")
	cmd.Dir = dir
	cmd.Env = plain
	raw, err := cmd.Output()
	if err != nil {
		return false
	}
	info, err := os.Stat(strings.TrimSuffix(string(raw), "\n"))
	return err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0
}

// remoteGit runs a Git command in dir in env, an environment of remoteGitEnv,
// and returns what it printed on both outputs.
func remoteGit(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = gitWaitDelay // ssh or a credential helper may outlive a killed Git.
	return cmd.CombinedOutput()
}

// gitRemoteFailed answers with what a remote command that failed printed.
func gitRemoteFailed(w http.ResponseWriter, out []byte) {
	msg := strings.TrimSpace(string(out))
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	if msg == "" {
		msg = "원격 Git 명령 실행에 실패했습니다."
	}
	http.Error(w, msg, http.StatusConflict)
}

// fetchedHeads returns the commits the last fetch in dir marked for merging,
// read from FETCH_HEAD as `git pull` reads them: each line that starts with
// an object name and is not marked not-for-merge.
func fetchedHeads(ctx context.Context, dir string) ([]string, error) {
	path, err := readGit(ctx, dir, 4096, "rev-parse", "--path-format=absolute", "--git-path", "FETCH_HEAD")
	if err != nil {
		return nil, err
	}
	file, err := os.Open(strings.TrimSuffix(string(path), "\n"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var heads []string
	lines := bufio.NewScanner(file)
	lines.Buffer(make([]byte, 0, 4096), 1<<20)
	for lines.Scan() {
		oid, rest, _ := strings.Cut(lines.Text(), "\t")
		if validGitOID(oid) && !strings.HasPrefix(rest, "not-for-merge\t") {
			heads = append(heads, oid)
		}
	}
	return heads, lines.Err()
}

// gitPull does what `git pull --ff-only` does, in two steps: it fetches, and
// fast-forwards to the commit the fetch marked for merging once the files
// that brings in have been judged. The commit judged is the one merged. The
// fetch and the fast-forward run in env, so the user's own filters run for
// the files written, as in the user's terminal; the judging runs no program
// at all. A pull that does not go on has been answered, and ok is false.
func gitPull(ctx context.Context, w http.ResponseWriter, g gitWorkspace, workdir string, env []string) (out []byte, ok bool) {
	out, err := remoteGit(ctx, workdir, env, "fetch")
	if err != nil {
		gitRemoteFailed(w, out)
		return nil, false
	}
	heads, err := fetchedHeads(ctx, workspaceFDPath(g.root))
	if err != nil {
		gitUnavailable(w, err)
		return nil, false
	}
	switch {
	case len(heads) == 0:
		http.Error(w, "현재 브랜치에 추적하는 원격 브랜치가 없어 Pull하지 않았습니다. 터미널의 Git으로 추적할 브랜치를 지정하세요.", http.StatusConflict)
		return nil, false
	case len(heads) > 1:
		http.Error(w, "현재 브랜치가 원격 브랜치 여러 개를 병합하도록 설정되어 있어 빨리 감기(fast-forward)할 수 없습니다. 터미널의 Git으로 실행하세요.", http.StatusConflict)
		return nil, false
	}
	// The files written are those that differ between HEAD and the commit,
	// none when HEAD already has it; on a branch without a commit yet, all.
	incoming := gitIncoming{base: "HEAD", tree: heads[0], mergeBase: true}
	if g.head == "" {
		incoming = gitIncoming{tree: heads[0]}
	}
	if reason, err := g.blockedIncoming(ctx, gitGuard{remote: true}, incoming); gitRefused(w, reason, err) {
		return nil, false
	}
	// The reflog says what it says after `git pull --ff-only`.
	merged, err := remoteGit(ctx, workdir, append(slices.Clone(env), "GIT_REFLOG_ACTION=pull --ff-only"), "merge", "--ff-only", heads[0])
	if err != nil {
		gitRemoteFailed(w, merged)
		return nil, false
	}
	return append(out, merged...), true
}

// gitRemote runs fetch / pull (--ff-only) / push with host credentials,
// restricted https/ssh protocols and the repository's own hooks, program
// settings and credential helpers overridden (see remoteGitEnv), or refuses
// it where the repository's own settings change the connection.
func (s *State) gitRemote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if !input(w, r, &in) {
		return
	}
	var args []string
	switch in.Action {
	case "fetch":
		args = []string{"fetch", "--prune"}
	case "pull":
	case "push":
		args = []string{"push"}
	default:
		http.Error(w, "action은 fetch, pull, push 중 하나여야 합니다.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	if in.Action == "pull" {
		if reason, err := gitBlocked(ctx, workspaceFDPath(root), gitGuard{remote: true, whole: true}); gitRefused(w, reason, err) {
			return
		}
	}
	env, err := remoteGitEnv(ctx, workspace.Directory)
	if refusal := gitRemoteRefusal(""); errors.As(err, &refusal) {
		http.Error(w, string(refusal), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "Git 설정을 확인할 수 없어 원격 명령을 실행하지 않았습니다.", http.StatusBadGateway)
		return
	}
	if in.Action == "push" && hasPrePushHook(ctx, workspace.Directory, env) {
		// Hooks are off for remote commands. A push that skipped this one
		// without a word would leave Git LFS objects behind or go around a
		// check the user installed.
		http.Error(w, prePushHookReason, http.StatusConflict)
		return
	}
	var out []byte
	if in.Action == "pull" {
		if out, ok = gitPull(ctx, w, g, workspace.Directory, env); !ok {
			return
		}
	} else if out, err = remoteGit(ctx, workspace.Directory, env, args...); err != nil {
		gitRemoteFailed(w, out)
		return
	}
	invalidateBranchCache(workspace.Directory)
	s.emitWorkspaceChanged(workspace.ID, "files", "git")
	writeJSON(w, obj{"ok": true, "action": in.Action, "output": strings.TrimSpace(string(out))})
}

// gitStash manages Git stash entries (list, push, pop, apply, drop).
func writeStashList(w http.ResponseWriter, out []byte, err error) {
	truncated := errors.Is(err, errGitOutputLimit)
	if truncated {
		out = out[:bytes.LastIndexByte(out, '\n')+1]
	}
	if err != nil && (!truncated || len(out) == 0) {
		http.Error(w, "Git에서 스태시 목록을 읽지 못했습니다. 저장소 상태를 확인한 뒤 다시 시도하세요.", http.StatusServiceUnavailable)
		return
	}
	items := []obj{}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 4)
		if len(parts) != 4 || parts[0] == "" || !validGitOID(parts[1]) {
			http.Error(w, "Git 스태시 항목을 확인하지 못했습니다.", http.StatusBadGateway)
			return
		}
		items = append(items, obj{"ref": parts[0], "oid": parts[1], "message": parts[3], "date": parts[2]})
	}
	writeJSON(w, obj{"items": items, "truncated": truncated})
}

func (s *State) gitStash(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action  string `json:"action"`
		Message string `json:"message"`
		Ref     string `json:"ref"`
		OID     string `json:"oid"`
	}
	if !input(w, r, &in) {
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	validStashRef := func(ref string) bool {
		if ref == "" {
			return true
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(ref, "stash@{"), "}"))
		return err == nil && n >= 0 && ref == "stash@{"+strconv.Itoa(n)+"}" && len(ref) <= 16
	}
	if !validStashRef(in.Ref) {
		http.Error(w, "올바른 스태시 참조가 아닙니다.", http.StatusBadRequest)
		return
	}
	switch in.Action {
	case "list":
		out, err := g.git(ctx, 64<<10, "stash", "list", "--format=%gd%x1f%H%x1f%ar%x1f%gs")
		writeStashList(w, out, err)
		return
	case "push":
		// A stash of a sub-folder Workspace holds only that folder.
		if reason, err := g.blocked(ctx, gitGuard{}); gitRefused(w, reason, err) {
			return
		}
		authorName, authorEmail := gitAuthorIdentity(ctx, workspace.Directory)
		extraEnv := []string{
			"GIT_AUTHOR_NAME=" + authorName,
			"GIT_AUTHOR_EMAIL=" + authorEmail,
			"GIT_COMMITTER_NAME=" + authorName,
			"GIT_COMMITTER_EMAIL=" + authorEmail,
		}
		args := []string{"stash", "push", "--include-untracked"}
		if msg := strings.TrimSpace(in.Message); msg != "" {
			args = append(args, "-m", msg)
		}
		dir := workspaceFDPath(root)
		if g.prefix != "" {
			// Only the Workspace's folder. Stash hands its pathspec to Git
			// commands that run at the repository's top, so from a sub-folder
			// "." would mean the whole repository: name the folder from there.
			cdup, err := g.git(ctx, 4096, "rev-parse", "--show-cdup")
			if err != nil {
				http.Error(w, "스태시 저장에 실패했습니다.", http.StatusConflict)
				return
			}
			dir += "/" + strings.TrimSuffix(string(cdup), "\n")
			args = append(args, "--", g.prefix)
		}
		if _, err := gitCommand(ctx, dir, 32<<10, extraEnv, args...); err != nil {
			http.Error(w, "스태시 저장에 실패했습니다.", http.StatusConflict)
			return
		}
	case "pop", "apply", "drop":
		ref := in.Ref
		if ref == "" {
			ref = "stash@{0}"
		}
		// The entry is judged and applied by its commit: which entry a
		// name means changes with every stash pushed or dropped meanwhile.
		resolved, err := g.git(ctx, 128, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		oid := strings.TrimSuffix(string(resolved), "\n")
		if err != nil || !validGitOID(oid) || oid != in.OID {
			http.Error(w, "스태시를 확인할 수 없습니다. 목록을 새로고침한 뒤 다시 시도하세요.", http.StatusConflict)
			return
		}
		if in.Action != "drop" {
			if reason, err := g.blocked(ctx, gitGuard{merge: true}); gitRefused(w, reason, err) {
				return
			}
			// Applying writes the files the stash changed, and its
			// untracked files, which are in a third parent when it has them.
			incoming := []gitIncoming{{base: oid + "^1", tree: oid}}
			untracked, err := g.git(ctx, 128, "rev-parse", "--verify", "--quiet", oid+"^3")
			if err == nil {
				incoming = append(incoming, gitIncoming{tree: strings.TrimSuffix(string(untracked), "\n")})
			} else if !gitExit(err, 1) {
				gitUnavailable(w, err)
				return
			}
			if reason, err := g.blockedIncoming(ctx, gitGuard{merge: true}, incoming...); gitRefused(w, reason, err) {
				return
			}
		}
		if within, err := g.stashWithin(ctx, oid); err != nil {
			http.Error(w, "스태시를 확인할 수 없습니다. 목록을 새로고침한 뒤 다시 시도하세요.", http.StatusConflict)
			return
		} else if !within {
			http.Error(w, "이 스태시는 작업 경로 밖의 파일을 바꿉니다. 저장소 루트에서 처리하세요.", http.StatusConflict)
			return
		}
		// `git stash pop` takes only a name, so a pop is the apply of the
		// commit and then, as Git's own pop does, the drop of the entry.
		if in.Action != "drop" {
			if _, err := g.git(ctx, 32<<10, "stash", "apply", oid); err != nil {
				http.Error(w, "스태시 작업에 실패했습니다. 충돌 여부를 확인하세요.", http.StatusConflict)
				return
			}
		}
		if in.Action != "apply" {
			now, err := g.git(ctx, 128, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
			if err == nil && strings.TrimSpace(string(now)) == oid {
				_, err = g.git(ctx, 32<<10, "stash", "drop", ref)
			} else {
				err = errGitConflict
			}
			if err != nil {
				msg := "스태시 목록이 바뀌었거나 삭제할 수 없습니다. 목록을 다시 확인하세요."
				if in.Action == "pop" {
					s.emitWorkspaceChanged(workspace.ID, "files", "git")
					msg = "스태시는 복원했지만 목록에서 지우지 못했습니다. 다시 복원하지 말고 목록을 확인하세요."
				}
				http.Error(w, msg, http.StatusConflict)
				return
			}
		}
	default:
		http.Error(w, "action은 list, push, pop, apply, drop 중 하나여야 합니다.", http.StatusBadRequest)
		return
	}
	s.emitWorkspaceChanged(workspace.ID, "files", "git")
	writeJSON(w, obj{"ok": true, "action": in.Action})
}

func workspaceFDPath(root *os.File) string {
	return "/proc/self/fd/" + itoa(int(root.Fd()))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
