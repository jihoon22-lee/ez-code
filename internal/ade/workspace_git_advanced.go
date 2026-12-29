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

// The index and the work file together identify a conflict. An absent stage
// (add/add or modify/delete) is different from a blob we failed to read.
type gitConflictSnapshot struct {
	Path      string `json:"path"`
	Base      string `json:"base"`
	HasBase   bool   `json:"hasBase"`
	Ours      string `json:"ours"`
	HasOurs   bool   `json:"hasOurs"`
	Theirs    string `json:"theirs"`
	HasTheirs bool   `json:"hasTheirs"`
	Working   string `json:"working"`
	ETag      string `json:"etag"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Missing   bool   `json:"missing,omitempty"`
	stat      unix.Stat_t
}

func (g gitWorkspace) conflictSnapshot(ctx context.Context, path string) (gitConflictSnapshot, error) {
	f := gitConflictSnapshot{Path: path}
	index, err := g.git(ctx, 32<<10, "ls-files", "--unmerged", "-z", "--full-name", "--", path)
	if err != nil {
		return f, err
	}
	for entry := range bytes.SplitSeq(index, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		header, name, ok := strings.Cut(string(entry), "\t")
		parts := strings.Fields(header)
		if !ok || name != g.prefix+path || len(parts) != 3 || !validGitOID(parts[1]) {
			return f, errGitConflict
		}
		var dest *string
		switch parts[2] {
		case "1":
			f.HasBase, dest = true, &f.Base
		case "2":
			f.HasOurs, dest = true, &f.Ours
		case "3":
			f.HasTheirs, dest = true, &f.Theirs
		default:
			return f, errGitConflict
		}
		if parts[0] != "100644" && parts[0] != "100755" {
			f.Binary = true
			continue
		}
		raw, err := g.git(ctx, maxWorkspaceWriteBytes, "cat-file", "blob", parts[1])
		switch {
		case errors.Is(err, errGitOutputLimit):
			f.Truncated = true
		case err != nil:
			return f, err
		case isBinaryText(raw):
			f.Binary = true
		default:
			*dest = string(raw)
		}
	}
	if !f.HasOurs && !f.HasTheirs {
		return f, errGitConflict
	}
	f.stat, err = workspaceLstat(g.root, path)
	if errors.Is(err, os.ErrNotExist) {
		f.Missing = true
		return f, nil
	}
	if err != nil {
		return f, err
	}
	raw, size, err := readWorkspaceBytes(g.root, path, maxWorkspaceWriteBytes)
	switch {
	case errors.Is(err, errWorkspaceLarge):
		f.Truncated = true
	case err != nil:
		return f, err
	case size != f.stat.Size || int64(len(raw)) != size:
		return f, errWorkspaceChanged
	case isBinaryText(raw):
		f.Binary = true
	case !f.Binary && !f.Truncated:
		f.Working = string(raw)
		f.ETag = fileContentETag(append(index, raw...))
	}
	return f, nil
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
	file, err := g.conflictSnapshot(ctx, rel)
	if err != nil {
		http.Error(w, "충돌 파일 전체를 읽지 못했습니다. 충돌 상태와 파일을 다시 확인하세요.", http.StatusConflict)
		return
	}
	writeJSON(w, file)
}

func (s *State) gitConflictResolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		ETag    string `json:"etag"`
		Stage   *bool  `json:"stage"`
	}
	if !inputLimit(w, r, &in, 6*maxWorkspaceWriteBytes+16384) {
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

	current, err := g.conflictSnapshot(ctx, in.Path)
	if err != nil || in.ETag == "" || in.ETag != current.ETag {
		refuseWithCodeParams(w, codeGitConflict, "충돌 파일 전체를 읽을 수 없거나 파일 또는 Git 인덱스가 변경되었습니다. 다시 불러온 뒤 확인하세요.", http.StatusConflict, map[string]string{"path": in.Path})
		return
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
	if err := publishWorkspaceFile(parentFD, basePart, data, &current.stat); err != nil {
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
