package ade

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type gitConflictEntry struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type gitBranchInfo struct {
	Name     string `json:"name"`
	Current  bool   `json:"current"`
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead,omitempty"`
	Behind   int    `json:"behind,omitempty"`
	Hash     string `json:"hash,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Date     string `json:"date,omitempty"`
}

type gitLogCommit struct {
	Hash      string   `json:"hash"`
	ShortHash string   `json:"shortHash"`
	Subject   string   `json:"subject"`
	Author    string   `json:"author"`
	Date      string   `json:"date"`
	Refs      []string `json:"refs,omitempty"`
}

func (g gitWorkspace) conflictedPaths(ctx context.Context) ([]string, error) {
	out, err := g.git(ctx, gitStatusBudget, "diff", "--name-only", "--diff-filter=U", "-z", "--", ".")
	if err != nil {
		return nil, err
	}
	var paths []string
	for raw := range bytes.SplitSeq(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		name := string(raw)
		if g.prefix != "" {
			if !strings.HasPrefix(name, g.prefix) {
				continue
			}
			name = strings.TrimPrefix(name, g.prefix)
		}
		if validGitPath(name) && !isGitMetadataPath(name) {
			paths = append(paths, name)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func (s *State) gitConflicts(w http.ResponseWriter, r *http.Request) {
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
	paths, err := g.conflictedPaths(ctx)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	items := make([]gitConflictEntry, 0, len(paths))
	for _, p := range paths {
		items = append(items, gitConflictEntry{Path: p, Status: "conflicted"})
	}
	writeJSON(w, obj{"conflicts": items, "total": len(items)})
}

func isBinaryText(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	return bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
}

func (g gitWorkspace) readConflictStage(ctx context.Context, stage int, rel string) (text string, present bool, binary bool, truncated bool) {
	spec := fmt.Sprintf(":%d:%s%s", stage, g.prefix, rel)
	raw, err := g.git(ctx, gitBlobLimit, "show", spec)
	if err != nil {
		if errors.Is(err, errGitOutputLimit) {
			if isBinaryText(raw) {
				return "", true, true, true
			}
			return string(raw), true, false, true
		}
		return "", false, false, false
	}
	if isBinaryText(raw) {
		return "", true, true, false
	}
	return string(raw), true, false, false
}

func (s *State) gitConflictFile(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	if !validGitPath(rel) || isGitMetadataPath(rel) {
		http.Error(w, "올바른 충돌 파일 경로를 입력하세요.", http.StatusBadRequest)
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
	base, hasBase, baseBin, baseTrunc := g.readConflictStage(ctx, 1, rel)
	ours, hasOurs, oursBin, oursTrunc := g.readConflictStage(ctx, 2, rel)
	theirs, hasTheirs, theirsBin, theirsTrunc := g.readConflictStage(ctx, 3, rel)

	var working string
	var etag string
	workingBin := false
	workingTrunc := false
	info, statErr := workspaceLstat(root, rel)
	if statErr == nil && info.Mode&unix.S_IFMT == unix.S_IFREG {
		data, size, readErr := readWorkspaceBytes(root, rel, maxWorkspaceWriteBytes)
		if errors.Is(readErr, errWorkspaceLarge) {
			workingTrunc = true
		} else if readErr == nil {
			workingTrunc = int64(len(data)) < size
			if isBinaryText(data) {
				workingBin = true
			} else {
				working = string(data)
				etag = fileContentETag(data)
			}
		}
	}
	binary := baseBin || oursBin || theirsBin || workingBin
	truncated := baseTrunc || oursTrunc || theirsTrunc || workingTrunc
	writeJSON(w, obj{
		"path":      rel,
		"base":      base,
		"hasBase":   hasBase,
		"ours":      ours,
		"hasOurs":   hasOurs,
		"theirs":    theirs,
		"hasTheirs": hasTheirs,
		"working":   working,
		"etag":      etag,
		"binary":    binary,
		"truncated": truncated,
	})
}

func (s *State) gitConflictResolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		ETag    string `json:"etag"`
		Stage   *bool  `json:"stage"`
	}
	if !inputLimit(w, r, &in, maxWorkspaceWriteBytes+16384) {
		return
	}
	if !validWorkspacePath(in.Path) || isGitMetadataPath(in.Path) {
		http.Error(w, "충돌을 해결할 파일 경로를 확인하세요.", http.StatusBadRequest)
		return
	}
	if !utf8.ValidString(in.Content) || len(in.Content) > maxWorkspaceWriteBytes {
		http.Error(w, "파일 내용 크기(최대 1 MiB UTF-8)를 확인하세요.", http.StatusBadRequest)
		return
	}
	stage := true
	if in.Stage != nil {
		stage = *in.Stage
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
	if reason, err := g.blocked(ctx, gitGuard{}, in.Path); gitRefused(w, reason, err) {
		return
	}

	var previous *unix.Stat_t
	info, statErr := workspaceLstat(root, in.Path)
	switch {
	case statErr == nil && info.Mode&unix.S_IFMT == unix.S_IFLNK:
		http.Error(w, "심볼릭 링크는 편집할 수 없습니다.", http.StatusBadRequest)
		return
	case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
		writeWorkspaceFileError(w, statErr)
		return
	case statErr == nil:
		if in.ETag != "" {
			existing, _, readErr := readWorkspaceBytes(root, in.Path, maxWorkspaceWriteBytes)
			if readErr != nil || fileContentETag(existing) != in.ETag {
				http.Error(w, "파일이 외부에서 변경되었습니다. 충돌 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
				return
			}
		}
		previous = &info
	}

	dirPart := filepath.Dir(in.Path)
	basePart := filepath.Base(in.Path)
	if dirPart == "" {
		dirPart = "."
	}
	parentFD, err := workspaceOpenAt(root, dirPart, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	parentFile := os.NewFile(uintptr(parentFD), "conflict parent")
	defer parentFile.Close()

	data := []byte(in.Content)
	if err := publishWorkspaceFile(parentFD, basePart, data, previous); err != nil {
		if errors.Is(err, errWorkspaceChanged) {
			refuseWithCodeParams(w, codeGitConflict, "파일이 외부에서 변경되었습니다. 충돌 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict, map[string]string{"path": in.Path})
			return
		}
		http.Error(w, "해결된 파일을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	if stage {
		if _, err := g.git(ctx, 16<<10, "add", "--", in.Path); err != nil {
			http.Error(w, "파일을 저장했지만 Git 스테이징에 실패했습니다.", http.StatusBadGateway)
			return
		}
	}
	s.treeCache.invalidatePaths(workspace.ID, []string{in.Path})
	s.emitWorkspaceChanged(workspace.ID, "files", "git")

	remaining, _ := g.conflictedPaths(ctx)
	writeJSON(w, obj{
		"ok":                 true,
		"path":               in.Path,
		"etag":               fileContentETag(data),
		"staged":             stage,
		"remainingConflicts": len(remaining),
	})
}

func parseAheadBehindTrack(track string) (ahead, behind int) {
	for part := range strings.SplitSeq(track, ",") {
		part = strings.TrimSpace(part)
		if after, ok := strings.CutPrefix(part, "ahead "); ok {
			ahead, _ = strconv.Atoi(strings.TrimSpace(after))
		} else if after, ok := strings.CutPrefix(part, "behind "); ok {
			behind, _ = strconv.Atoi(strings.TrimSpace(after))
		}
	}
	return ahead, behind
}

func (s *State) gitBranchesList(w http.ResponseWriter, r *http.Request) {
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
	headOut, err := g.git(ctx, 512, "rev-parse", "--abbrev-ref", "HEAD")
	current := ""
	detached := false
	if err == nil {
		current = strings.TrimSpace(string(headOut))
		if current == "HEAD" {
			detached = true
			if sha, shaErr := g.git(ctx, 128, "rev-parse", "--short", "HEAD"); shaErr == nil {
				current = strings.TrimSpace(string(sha))
			}
		}
	}
	out, err := g.git(ctx, 512<<10, "for-each-ref",
		"--sort=-committerdate",
		"--format=%(HEAD)%00%(refname:short)%00%(upstream:short)%00%(upstream:track,nobracket)%00%(objectname:short)%00%(subject)%00%(committerdate:short)",
		"refs/heads",
	)
	if err != nil && !errors.Is(err, errGitOutputLimit) {
		gitUnavailable(w, err)
		return
	}
	branches := []gitBranchInfo{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x00")
		if len(parts) < 7 {
			continue
		}
		ahead, behind := parseAheadBehindTrack(parts[3])
		branches = append(branches, gitBranchInfo{
			Name:     parts[1],
			Current:  strings.TrimSpace(parts[0]) == "*",
			Upstream: parts[2],
			Ahead:    ahead,
			Behind:   behind,
			Hash:     parts[4],
			Subject:  parts[5],
			Date:     parts[6],
		})
	}
	writeJSON(w, obj{
		"current":  current,
		"detached": detached,
		"branches": branches,
	})
}

func (s *State) gitBranchCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name       string `json:"name"`
		StartPoint string `json:"startPoint"`
		Checkout   *bool  `json:"checkout"`
	}
	if !input(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	startPoint := strings.TrimSpace(in.StartPoint)
	if name == "" || len(name) > 200 || strings.HasPrefix(name, "-") {
		http.Error(w, "올바른 브랜치 이름을 입력하세요.", http.StatusBadRequest)
		return
	}
	if startPoint != "" && (len(startPoint) > 200 || strings.HasPrefix(startPoint, "-")) {
		http.Error(w, "올바른 시작 기준(브랜치 또는 커밋)을 입력하세요.", http.StatusBadRequest)
		return
	}
	checkout := true
	if in.Checkout != nil {
		checkout = *in.Checkout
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
	if _, err := g.git(ctx, 256, "check-ref-format", "--branch", name); err != nil {
		http.Error(w, "유효하지 않은 Git 브랜치 이름입니다.", http.StatusBadRequest)
		return
	}
	if _, err := g.git(ctx, 256, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err == nil {
		http.Error(w, "이미 있는 브랜치입니다. 다른 이름을 입력하세요.", http.StatusConflict)
		return
	}
	if startPoint != "" {
		if _, err := g.git(ctx, 256, "rev-parse", "--verify", "--quiet", startPoint+"^{commit}"); err != nil {
			http.Error(w, "시작 기준 커밋이나 브랜치를 찾을 수 없습니다.", http.StatusNotFound)
			return
		}
		if checkout {
			if reason, err := g.blocked(ctx, gitGuard{whole: true}); gitRefused(w, reason, err) {
				return
			}
			if reason, err := g.blocked(ctx, gitGuard{source: startPoint + "^{commit}"}); gitRefused(w, reason, err) {
				return
			}
		}
	}

	var args []string
	if checkout {
		args = []string{"switch", "--no-guess", "-c", name}
		if startPoint != "" {
			args = append(args, startPoint)
		}
	} else {
		args = []string{"branch", "--", name}
		if startPoint != "" {
			args = append(args, startPoint)
		}
	}
	if _, err := g.git(ctx, 16<<10, args...); err != nil {
		http.Error(w, "브랜치를 생성하지 못했습니다. 저장소 상태를 확인하세요.", http.StatusConflict)
		return
	}
	invalidateBranchCache(workspace.Directory)
	s.mu.Lock()
	s.emit("", "projects", s.projectList())
	kinds := []string{"git"}
	if checkout {
		kinds = []string{"files", "git"}
	}
	s.emit("", "workspace-changed", obj{"workspace": workspace.ID, "kinds": kinds, "branch": name})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, obj{"ok": true, "name": name, "checkedOut": checkout})
}

func (s *State) gitBranchDelete(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" || len(name) > 200 || strings.HasPrefix(name, "-") {
		http.Error(w, "삭제할 브랜치 이름을 입력하세요.", http.StatusBadRequest)
		return
	}
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"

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
	if _, err := g.git(ctx, 256, "check-ref-format", "--branch", name); err != nil {
		http.Error(w, "유효하지 않은 Git 브랜치 이름입니다.", http.StatusBadRequest)
		return
	}
	if _, err := g.git(ctx, 256, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err != nil {
		http.Error(w, "삭제할 브랜치를 찾을 수 없습니다.", http.StatusNotFound)
		return
	}
	if cur, err := g.git(ctx, 256, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && strings.TrimSpace(string(cur)) == name {
		http.Error(w, "현재 체크아웃된 브랜치는 삭제할 수 없습니다. 다른 브랜치로 전환한 뒤 삭제하세요.", http.StatusConflict)
		return
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	if _, err := g.git(ctx, 16<<10, "branch", flag, "--", name); err != nil {
		if !force {
			refuseWithCode(w, codeGitDirty, "병합되지 않은 변경이 있는 브랜치입니다. 강제 삭제가 필요하면 확인 후 다시 시도하세요.", http.StatusConflict)
			return
		}
		http.Error(w, "브랜치를 삭제하지 못했습니다. 다른 Worktree에서 사용 중인지 확인하세요.", http.StatusConflict)
		return
	}
	invalidateBranchCache(workspace.Directory)
	s.mu.Lock()
	s.emit("", "projects", s.projectList())
	s.emit("", "workspace-changed", obj{"workspace": workspace.ID, "kinds": []string{"git"}})
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *State) gitLog(w http.ResponseWriter, r *http.Request) {
	limit := 60
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			http.Error(w, "limit은 1~200 사이여야 합니다.", http.StatusBadRequest)
			return
		}
		limit = n
	}
	skip := 0
	if raw := r.URL.Query().Get("skip"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 10000 {
			http.Error(w, "skip 값을 확인하세요.", http.StatusBadRequest)
			return
		}
		skip = n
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
	if g.head == "" {
		writeJSON(w, obj{"commits": []gitLogCommit{}, "hasMore": false, "limit": limit, "skip": skip})
		return
	}
	out, err := g.git(ctx, 512<<10, "log",
		fmt.Sprintf("--max-count=%d", limit+1),
		fmt.Sprintf("--skip=%d", skip),
		"--format=%H%x00%h%x00%s%x00%an%x00%ad%x00%D%x1e",
		"--date=short",
	)
	if err != nil && !errors.Is(err, errGitOutputLimit) {
		gitUnavailable(w, err)
		return
	}
	commits := []gitLogCommit{}
	for rec := range strings.SplitSeq(string(out), "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, "\x00")
		if len(parts) < 6 {
			continue
		}
		var refs []string
		for ref := range strings.SplitSeq(parts[5], ",") {
			ref = strings.TrimSpace(ref)
			if ref != "" {
				refs = append(refs, ref)
			}
		}
		commits = append(commits, gitLogCommit{
			Hash:      parts[0],
			ShortHash: parts[1],
			Subject:   parts[2],
			Author:    parts[3],
			Date:      parts[4],
			Refs:      refs,
		})
	}
	hasMore := len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	writeJSON(w, obj{
		"commits": commits,
		"hasMore": hasMore,
		"limit":   limit,
		"skip":    skip,
	})
}
