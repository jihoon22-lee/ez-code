package ade

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type branchCacheEntry struct {
	branch  string
	expires time.Time
}

var (
	branchCacheMu sync.RWMutex
	branchCache   = map[string]branchCacheEntry{}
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
// the last known branch (if any) and refreshes asynchronously in the background.
func workspaceGitBranchCached(dir string) string {
	if dir == "" {
		return ""
	}
	now := time.Now()
	branchCacheMu.RLock()
	entry, ok := branchCache[dir]
	branchCacheMu.RUnlock()
	if ok && now.Before(entry.expires) {
		return entry.branch
	}
	// Schedule an async refresh without blocking the caller (e.g. State.mu).
	go workspaceGitBranch(dir)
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
	if in.Action == "stage" {
		_, err = g.git(ctx, 16<<10, "add", "-A")
	} else if g.head == "" {
		_, err = g.git(ctx, 16<<10, "rm", "-r", "--cached", "-q", ".")
	} else {
		_, err = g.git(ctx, 16<<10, "reset", "-q", "HEAD")
	}
	if err != nil {
		http.Error(w, "스테이징을 변경하지 못했습니다.", http.StatusBadGateway)
		return
	}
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
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		gitUnavailable(w, err)
		return
	}
	authorName, authorEmail := gitAuthorIdentity(ctx, workspace.Directory)
	dir := "/proc/self/fd/" + strings.TrimSpace(strings.TrimPrefix(root.Name(), "/"))
	_ = dir
	extraEnv := []string{
		"GIT_AUTHOR_NAME=" + authorName,
		"GIT_AUTHOR_EMAIL=" + authorEmail,
		"GIT_COMMITTER_NAME=" + authorName,
		"GIT_COMMITTER_EMAIL=" + authorEmail,
	}
	fdDir := workspaceFDPath(root)
	if _, err = gitCommand(ctx, fdDir, 16<<10, extraEnv, "commit", "-m", msg); err != nil {
		http.Error(w, "커밋을 완료하지 못했습니다. 스테이징된 변경이 있는지 확인하세요.", http.StatusConflict)
		return
	}
	hash, _ := g.git(ctx, 128, "rev-parse", "--short", "HEAD")
	writeJSON(w, obj{"ok": true, "commit": strings.TrimSpace(string(hash))})
}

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
	args := []string{"checkout"}
	if in.Create {
		args = append(args, "-b")
	}
	args = append(args, branch)
	if _, err := g.git(ctx, 16<<10, args...); err != nil {
		http.Error(w, "브랜치를 전환하지 못했습니다. 커밋되지 않은 변경을 확인하세요.", http.StatusConflict)
		return
	}
	invalidateBranchCache(workspace.Directory)
	// Broadcast updated project workspace branch names
	s.mu.Lock()
	s.emit("", "projects", s.projectList())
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
	// Check whether the file is tracked in the index
	tracked, _, err := g.index(ctx, in.Path)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	if _, ok := tracked[in.Path]; ok {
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
	if err != nil {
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
