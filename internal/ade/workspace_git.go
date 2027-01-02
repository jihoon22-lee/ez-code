package ade

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	gitIndexLimit   = 12 << 20
	gitChangeLimit  = 2000
	gitStatusBudget = 8 << 20
	gitBlobLimit    = 512 << 10
	gitDiffLimit    = 768 << 10
	gitReadTimeout  = 8 * time.Second
	// A program Git started can outlive it holding the output pipe. This is
	// how long its output is waited for once Git itself is gone.
	gitWaitDelay = time.Second
)

var errGitOutputLimit = errors.New("git output exceeded read limit")

type gitChange struct {
	Path     string `json:"path"`
	Staged   string `json:"staged,omitempty"`
	Unstaged string `json:"unstaged,omitempty"`
}

type gitStatus struct {
	Available bool               `json:"available"`
	Branch    string             `json:"branch,omitempty"`
	Ahead     int                `json:"ahead,omitempty"`
	Behind    int                `json:"behind,omitempty"`
	Branches  []string           `json:"branches,omitempty"`
	Commits   []gitCommitSummary `json:"commits,omitempty"`
	Changes   []gitChange        `json:"changes"`
	Staged    []gitFlatChange    `json:"staged"`
	Unstaged  []gitFlatChange    `json:"unstaged"`
	Conflicts []string           `json:"conflicts,omitempty"`
	Truncated bool               `json:"truncated,omitempty"`
}

type gitDiff struct {
	Reviewed  string `json:"reviewed,omitempty"`
	Path      string `json:"path"`
	Side      string `json:"side"`
	Staged    bool   `json:"staged"`
	Diff      string `json:"diff"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type gitWorkspace struct {
	root          *os.File
	prefix        string
	head          string
	readOverrides []string // cached per-request GIT_CONFIG_* overrides for non-submodule read commands
	hasFileMode   bool
	fileModeVal   bool
}

// boundedGitOutput keeps the first `left` bytes a command prints. The buffer
// is a field, not embedded: an embedded bytes.Buffer brings its ReadFrom, which
// io.Copy prefers to Write, and nothing would be bounded.
type boundedGitOutput struct {
	buffer    bytes.Buffer
	left      int
	truncated bool
	// drain reads on past the limit. Without it the command is stopped
	// there, which a command that changes the repository must not be.
	drain bool
}

func (b *boundedGitOutput) Write(p []byte) (int, error) {
	n := len(p)
	if n > b.left {
		n = b.left
		b.truncated = true
	}
	_, _ = b.buffer.Write(p[:n])
	b.left -= n
	if b.truncated && !b.drain {
		return n, errGitOutputLimit
	}
	return len(p), nil
}

func (b *boundedGitOutput) Bytes() []byte  { return b.buffer.Bytes() }
func (b *boundedGitOutput) String() string { return b.buffer.String() }

// gitChangesState reports whether the command writes to the repository or
// the working tree. Its output is a report nobody reads; more of it than
// the limit is neither an error nor a reason to stop the command half-way.
func gitChangesState(args []string) bool {
	i := gitSubcommand(args)
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "stash":
		return i+1 >= len(args) || args[i+1] != "list" && args[i+1] != "show"
	case "add", "rm", "reset", "commit", "switch", "checkout", "branch", "clean", "apply", "merge",
		"update-index", "update-ref", "read-tree", "worktree", "init":
		return true
	}
	return false
}

func readGit(ctx context.Context, dir string, limit int, args ...string) ([]byte, error) {
	return gitCommand(ctx, dir, limit, nil, args...)
}
func gitCommand(ctx context.Context, dir string, limit int, extraEnv []string, args ...string) ([]byte, error) {
	return gitCommandInput(ctx, dir, limit, extraEnv, nil, args...)
}
func gitCommandInput(ctx context.Context, dir string, limit int, extraEnv []string, input io.Reader, args ...string) ([]byte, error) {
	cmd, err := newGitCommand(ctx, dir, extraEnv, args...)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = input
	output := &boundedGitOutput{left: limit, drain: gitChangesState(args)}
	cmd.Stdout = output
	err = cmd.Run()
	if output.truncated && !output.drain {
		return output.Bytes(), errGitOutputLimit
	}
	return output.Bytes(), err
}

func baseGitEnv() []string {
	return []string{
		"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=",
		// No command here opens an editor. One that tried would stop.
		"GIT_EDITOR=false",
	}
}

type gitReadOverridesKey struct{}

// gitWatched, when a test sets it, is told of every Git command.
var gitWatched atomic.Pointer[func(args []string)]

// newGitCommand returns Git ready to run args in dir, with the options, the
// environment and the overrides every command here has, and nothing
// connected to its input or output yet.
func newGitCommand(ctx context.Context, dir string, extraEnv []string, args ...string) (*exec.Cmd, error) {
	options := []string{
		"--no-optional-locks", "--literal-pathspecs", "--no-pager",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"-c", "core.attributesFile=/dev/null", "-c", "core.untrackedCache=false",
		"-c", "core.excludesFile=/dev/null",
	}
	env := baseGitEnv()
	env = append(env, extraEnv...)
	if slices.Contains(args, "--no-index") {
		env = append(env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	}
	cachedOverrides, _ := ctx.Value(gitReadOverridesKey{}).([]string)
	overrides := cachedOverrides
	if len(overrides) == 0 || len(extraEnv) > 0 || slices.Contains(args, "--no-index") {
		// The programs the repository's configuration names are taken away
		// before every command: see git_programs.go.
		var err error
		overrides, err = localGitOverrides(ctx, dir, env, args)
		if err != nil {
			return nil, err
		}
	} else if i := gitSubcommand(args); i < len(args) && slices.Contains(gitEntersSubmodules, args[i]) {
		// Commands that can enter submodules always compute fresh overrides with submoduleConfig.
		var err error
		overrides, err = localGitOverrides(ctx, dir, env, args)
		if err != nil {
			return nil, err
		}
	}
	if watched := gitWatched.Load(); watched != nil {
		(*watched)(args)
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/git", append(options, withoutPrograms(args)...)...)
	cmd.Dir = dir
	cmd.Env = append(env, overrides...)
	// Killing Git at the deadline leaves a program it started holding the
	// output pipe; WaitDelay stops waiting for it soon after, so the caller
	// and any lock it holds are released.
	cmd.WaitDelay = gitWaitDelay
	return cmd, nil
}

func (g gitWorkspace) git(ctx context.Context, limit int, args ...string) ([]byte, error) {
	// Use the pinned Workspace descriptor as cwd, including when a user moves
	// the directory while a request is open. The fd belongs to this Daemon.
	dir := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), g.root.Fd())
	if len(g.readOverrides) > 0 {
		ctx = context.WithValue(ctx, gitReadOverridesKey{}, g.readOverrides)
	}
	return readGit(ctx, dir, limit, args...)
}

func gitExit(err error, status int) bool {
	var command *exec.ExitError
	return errors.As(err, &command) && command.ExitCode() == status
}

func (g *gitWorkspace) populateReadConfig(ctx context.Context) {
	if g.readOverrides != nil || g.root == nil {
		return
	}
	if !gitOverridesApply() {
		return
	}
	dir := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), g.root.Fd())
	entries, err := readGitConfigScopes(ctx, "/usr/bin/git", dir, baseGitEnv())
	if err != nil {
		return
	}
	g.readOverrides = gitConfigEnv(gitProgramPairs(entries, true))
	fm := true
	for _, entry := range entries {
		if strings.EqualFold(entry.key, "core.filemode") {
			fm = entry.enabled()
		}
	}
	g.hasFileMode = true
	g.fileModeVal = fm
}

func discoverGit(ctx context.Context, root *os.File) (gitWorkspace, bool, error) {
	g := gitWorkspace{root: root}
	g.populateReadConfig(ctx)
	out, err := g.git(ctx, 4096, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if gitExit(err, 128) {
		return g, false, nil
	}
	if err != nil {
		return g, false, errors.New("cannot inspect git workspace")
	}
	firstLine, rest, _ := strings.Cut(string(out), "\n")
	if firstLine == "false" {
		return g, false, nil
	}
	if firstLine != "true" {
		return g, false, errors.New("cannot inspect git workspace")
	}
	g.prefix = strings.TrimSuffix(rest, "\n")
	out, err = g.git(ctx, 128, "rev-parse", "--verify", "HEAD^{commit}")
	if gitExit(err, 128) {
		return g, true, nil // The index remains readable before the first commit.
	}
	if err != nil {
		return g, false, err
	}
	g.head = strings.TrimSuffix(string(out), "\n")
	if !validGitOID(g.head) {
		return g, false, errors.New("invalid Git HEAD")
	}
	return g, true, nil
}

func validGitOID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func validGitPath(path string) bool {
	return validWorkspacePath(path) && !slices.Contains(strings.Split(path, "/"), ".git")
}

type gitEntry struct {
	mode, oid string
	stage     int
	size      uint64
	ctime     unix.Timespec
	mtime     unix.Timespec
	flags     uint64
}

func parseGitEntry(data string) (gitEntry, error) {
	fields := strings.Fields(data)
	if len(fields) != 3 || !validGitOID(fields[1]) || !strings.Contains("0123", fields[2]) || len(fields[2]) != 1 {
		return gitEntry{}, errors.New("invalid Git index entry")
	}
	mode := fields[0]
	switch mode {
	case "100644", "100755", "120000", "160000":
	default:
		return gitEntry{}, errors.New("invalid Git mode")
	}
	return gitEntry{mode: mode, oid: fields[1], stage: int(fields[2][0] - '0')}, nil
}

func parseIndexStat(info []byte, entry *gitEntry) error {
	lines := strings.Split(string(info), "\n")
	if len(lines) != 6 {
		return errors.New("invalid Git index metadata")
	}
	n, err := fmt.Sscanf(lines[0], "  ctime: %d:%d", &entry.ctime.Sec, &entry.ctime.Nsec)
	if err != nil || n != 2 {
		return errors.New("invalid Git index ctime")
	}
	n, err = fmt.Sscanf(lines[1], "  mtime: %d:%d", &entry.mtime.Sec, &entry.mtime.Nsec)
	if err != nil || n != 2 {
		return errors.New("invalid Git index mtime")
	}
	n, err = fmt.Sscanf(lines[4], "  size: %d flags: %x", &entry.size, &entry.flags)
	if err != nil || n != 2 {
		return errors.New("invalid Git index size")
	}
	return nil
}

func (g gitWorkspace) index(ctx context.Context, path string) (map[string]gitEntry, bool, error) {
	out, err := g.git(ctx, gitIndexLimit, "ls-files", "--stage", "--debug", "-z", "--", path)
	truncated := errors.Is(err, errGitOutputLimit)
	if err != nil && !truncated {
		return nil, false, err
	}
	entries := map[string]gitEntry{}
	for len(out) != 0 {
		name, rest, found := bytes.Cut(out, []byte{0})
		if !found {
			if truncated {
				break
			}
			return nil, false, errors.New("invalid Git index record")
		}
		// In --debug output five stat lines follow each NUL-terminated path.
		suffix := rest
		for i := 0; i < 5 && suffix != nil; i++ {
			newline := bytes.IndexByte(suffix, '\n')
			if newline < 0 {
				suffix = nil
				break
			}
			suffix = suffix[newline+1:]
		}
		if suffix == nil {
			if truncated {
				break
			}
			return nil, false, errors.New("invalid Git index record")
		}
		entryHeader, entryPath, ok := bytes.Cut(name, []byte{'\t'})
		if !ok {
			return nil, false, errors.New("invalid Git index path")
		}
		entry, err := parseGitEntry(string(entryHeader))
		if err != nil {
			return nil, false, err
		}
		if err = parseIndexStat(rest[:len(rest)-len(suffix)], &entry); err != nil {
			return nil, false, err
		}
		if name := string(entryPath); validGitPath(name) {
			entries[name] = entry
		}
		out = suffix
	}
	return entries, truncated, nil
}

func (g gitWorkspace) staged(ctx context.Context) (map[string]string, bool, error) {
	result := map[string]string{}
	if g.head == "" {
		return result, false, nil
	}
	data, err := g.git(ctx, gitIndexLimit, "diff-index", "--cached", "--raw", "-z",
		"--no-renames", "--no-ext-diff", "--no-textconv", "--relative", g.head, "--", ".")
	truncated := errors.Is(err, errGitOutputLimit)
	if err != nil && !truncated {
		return nil, false, err
	}
	for len(data) != 0 {
		header, rest, ok := bytes.Cut(data, []byte{0})
		path, rest, pathOK := bytes.Cut(rest, []byte{0})
		if !ok || !pathOK {
			if truncated {
				break
			}
			return nil, false, errors.New("invalid Git staged status")
		}
		fields := strings.Fields(string(header))
		if len(fields) != 5 {
			return nil, false, errors.New("invalid Git staged entry")
		}
		if validGitPath(string(path)) {
			result[string(path)] = map[string]string{"A": "added", "M": "modified", "D": "deleted", "T": "type-changed", "U": "conflicted"}[fields[4]]
		}
		data = rest
	}
	return result, truncated, nil
}

func workMode(stat unix.Stat_t) string {
	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return "120000"
	case unix.S_IFREG:
		if stat.Mode&0100 != 0 {
			return "100755"
		}
		return "100644"
	}
	return ""
}

func gitBlobHash(oid string, data []byte) string {
	var sum hash.Hash = sha1.New()
	if len(oid) == 64 {
		sum = sha256.New()
	}
	fmt.Fprintf(sum, "blob %d\x00", len(data))
	_, _ = sum.Write(data)
	return hex.EncodeToString(sum.Sum(nil))
}

func (g gitWorkspace) fileChange(path string, entry gitEntry, fileMode bool, budget *int) (string, bool) {
	if entry.stage != 0 {
		return "conflicted", false
	}
	if entry.flags&(0x40000000|0x8000) != 0 || entry.mode == "160000" {
		return "", false
	}
	stat, err := workspaceLstat(g.root, path)
	if errors.Is(err, os.ErrNotExist) {
		return "deleted", false
	}
	if err != nil {
		return "", true
	}
	mode := workMode(stat)
	if !fileMode && mode == "100755" && entry.mode == "100644" {
		mode = "100644"
	}
	if !fileMode && mode == "100644" && entry.mode == "100755" {
		mode = "100755"
	}
	if mode != entry.mode {
		if strings.HasPrefix(mode, "100") && strings.HasPrefix(entry.mode, "100") {
			return "modified", false
		}
		return "type-changed", false
	}
	if uint64(stat.Size) == entry.size && stat.Mtim == entry.mtime && stat.Ctim == entry.ctime {
		return "", false
	}
	if mode != "100644" && mode != "100755" {
		return "modified", false
	}
	if stat.Size > gitBlobLimit || stat.Size > int64(*budget) {
		return "modified", uint64(stat.Size) == entry.size
	}
	data, _, err := readWorkspaceBytes(g.root, path, gitBlobLimit)
	if err != nil {
		return "", true
	}
	*budget -= len(data)
	if gitBlobHash(entry.oid, data) != entry.oid {
		return "modified", false
	}
	return "", false
}

func (g gitWorkspace) status(ctx context.Context) (gitStatus, error) {
	g.populateReadConfig(ctx)
	result := gitStatus{Available: true, Changes: []gitChange{}, Staged: []gitFlatChange{}, Unstaged: []gitFlatChange{}}
	// Share the pinned root and the read-only configuration. Keep at most
	// three Git reads in flight. Both helpers finish before the caller can
	// release the directory, even on cancellation or a malformed index.
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	var refs gitStatus
	var branchErr, otherErr error
	var others []byte
	workers.Go(func() {
		out, err := g.git(ctx, 4096, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err == nil {
			refs.Branch = strings.TrimSuffix(string(out), "\n")
		} else if !gitExit(err, 1) {
			branchErr = err
			return
		}
		refs.Branches = g.branches(ctx)
		refs.Ahead, refs.Behind = g.aheadBehind(ctx)
	})
	workers.Go(func() {
		others, otherErr = g.git(ctx, gitIndexLimit, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
		if otherErr == nil || errors.Is(otherErr, errGitOutputLimit) {
			refs.Commits = g.recentCommits(ctx, 12)
		}
	})
	index, truncated, err := g.index(ctx, ".")
	if err != nil {
		return result, err
	}
	staged, stagedTruncated, err := g.staged(ctx)
	if err != nil {
		return result, err
	}
	budget := gitStatusBudget
	fileMode, err := g.fileMode(ctx)
	if err != nil {
		return result, err
	}
	changes := map[string]gitChange{}
	for name, value := range staged {
		changes[name] = gitChange{Path: name, Staged: value}
	}
	result.Truncated = truncated || stagedTruncated
	paths := make([]string, 0, len(index))
	for path := range index {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		entry := index[path]
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		change, incomplete := g.fileChange(path, entry, fileMode, &budget)
		result.Truncated = result.Truncated || incomplete
		if g.head == "" && entry.stage == 0 {
			staged[path] = "added"
		}
		if entry.stage != 0 {
			staged[path] = "conflicted"
		}
		if change != "" || staged[path] != "" {
			changes[path] = gitChange{Path: path, Staged: staged[path], Unstaged: change}
		}
	}
	workers.Wait()
	if branchErr != nil {
		return result, branchErr
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	out, err := others, otherErr
	if err != nil && !errors.Is(err, errGitOutputLimit) {
		return result, err
	}
	result.Truncated = result.Truncated || errors.Is(err, errGitOutputLimit)
	if errors.Is(err, errGitOutputLimit) {
		if end := bytes.LastIndexByte(out, 0); end >= 0 {
			out = out[:end+1]
		} else {
			out = nil
		}
	}
	for path := range bytes.SplitSeq(out, []byte{0}) {
		if name := string(path); validGitPath(name) {
			change := changes[name]
			change.Path, change.Unstaged = name, "untracked"
			changes[name] = change
		}
	}
	for _, change := range changes {
		result.Changes = append(result.Changes, change)
	}
	slices.SortFunc(result.Changes, func(a, b gitChange) int { return strings.Compare(a.Path, b.Path) })
	if len(result.Changes) > gitChangeLimit {
		result.Changes = result.Changes[:gitChangeLimit]
		result.Truncated = true
	}
	for _, change := range result.Changes {
		if change.Staged != "" {
			result.Staged = append(result.Staged, gitFlatChange{Path: change.Path, Status: change.Staged, Staged: true})
			if change.Staged == "conflicted" {
				result.Conflicts = append(result.Conflicts, change.Path)
			}
		}
		if change.Unstaged != "" {
			result.Unstaged = append(result.Unstaged, gitFlatChange{Path: change.Path, Status: change.Unstaged, Staged: false})
		}
	}
	result.Branch, result.Branches, result.Commits = refs.Branch, refs.Branches, refs.Commits
	result.Ahead, result.Behind = refs.Ahead, refs.Behind
	return result, nil
}

func gitUnavailable(w http.ResponseWriter, err error) {
	if errors.Is(err, errGitOutputLimit) {
		http.Error(w, "Git 목록이 읽기 한도를 초과했습니다.", http.StatusBadGateway)
		return
	}
	http.Error(w, "Git 작업 경로를 읽을 수 없습니다.", http.StatusBadGateway)
}

func (s *State) gitRoutes(mux *http.ServeMux) {
	var statuses gitStatusReads
	mux.HandleFunc("GET /api/workspaces/{workspace}/git", func(w http.ResponseWriter, r *http.Request) {
		project, workspace, release, ok := s.acquireWorkspace(w, r)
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
		key, err := statusKey(project.ID, workspace, root)
		if err != nil {
			gitUnavailable(w, err)
			return
		}
		status, err := statuses.get(ctx, key, func() (gitStatus, error) { return readWorkspaceStatus(ctx, root) })
		if err != nil {
			gitUnavailable(w, err)
			return
		}
		writeJSON(w, status)
	})
	s.hooks.routes(mux)
	mux.HandleFunc("GET /api/workspaces/{workspace}/diff", s.workspaceDiff)
	mux.HandleFunc("POST /api/workspaces/{workspace}/diff", s.workspaceDiff)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/stage-all", s.gitStageAll)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/hunk", s.gitHunk)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/commit", s.gitCommit)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/commit-message", s.gitCommitMessage)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/checkout", s.gitCheckout)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/discard", s.gitDiscard)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/remote", s.gitRemote)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/stash", s.gitStash)
	mux.HandleFunc("GET /api/workspaces/{workspace}/git/commit/{hash}", s.gitCommitDiff)
	mux.HandleFunc("GET /api/workspaces/{workspace}/git/conflicts", s.gitConflicts)
	mux.HandleFunc("GET /api/workspaces/{workspace}/git/conflicts/file", s.gitConflictFile)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/conflicts/resolve", s.gitConflictResolve)
	mux.HandleFunc("GET /api/workspaces/{workspace}/git/branches", s.gitBranchesList)
	mux.HandleFunc("POST /api/workspaces/{workspace}/git/branches", s.gitBranchCreate)
	mux.HandleFunc("DELETE /api/workspaces/{workspace}/git/branches", s.gitBranchDelete)
	mux.HandleFunc("GET /api/workspaces/{workspace}/git/log", s.gitLog)
}
func (s *State) workspaceDiff(w http.ResponseWriter, r *http.Request) {
	lock := s.acquireWorkspace
	if r.Method == http.MethodPost {
		lock = s.lockGit
	}
	_, workspace, release, ok := lock(w, r)
	if !ok {
		return
	}
	defer release()
	path, side := r.URL.Query().Get("path"), r.URL.Query().Get("side")
	if side == "" {
		switch r.URL.Query().Get("staged") {
		case "1", "true":
			side = "staged"
		case "0", "false":
			side = "unstaged"
		}
	}
	var approved struct {
		Reviewed string `json:"reviewed"`
		Path     string `json:"path"`
		Action   string `json:"action"`
	}
	if r.Method == http.MethodPost {
		if !input(w, r, &approved) {
			return
		}
		if path == "" && approved.Path != "" {
			path = approved.Path
		}
		if approved.Action == "stage" || approved.Action == "unstage" {
			if !validGitPath(path) {
				http.Error(w, "변경 경로를 확인하세요.", http.StatusBadRequest)
				return
			}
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
			if approved.Action == "stage" {
				if reason, err := g.blocked(ctx, gitGuard{}, path); gitRefused(w, reason, err) {
					return
				}
				err = g.stagePath(ctx, path)
			} else {
				err = g.unstagePath(ctx, path)
			}
			if err != nil {
				http.Error(w, "스테이징을 변경하지 못했습니다.", http.StatusConflict)
				return
			}
			s.emitWorkspaceChanged(workspace.ID, "git")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !validGitPath(path) || side != "staged" && side != "unstaged" {
			http.Error(w, "변경 경로와 종류를 확인하세요.", http.StatusBadRequest)
			return
		}
		if len(approved.Reviewed) != 64 {
			http.Error(w, "검토한 변경을 선택하세요.", 400)
			return
		}
	} else if !validGitPath(path) || side != "staged" && side != "unstaged" && (side != "base" || !validGitOID(r.URL.Query().Get("base"))) {
		http.Error(w, "변경 경로와 종류를 확인하세요.", http.StatusBadRequest)
		return
	}
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), gitReadTimeout)
	defer cancel()
	g, available, err := discoverGit(ctx, root)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	if !available {
		http.NotFound(w, r)
		return
	}
	if side == "base" {
		diff, err := g.diffSince(ctx, r.URL.Query().Get("base"), path)
		if err != nil {
			gitDiffError(w, err)
			return
		}
		writeJSON(w, diff)
		return
	}
	diff, err := g.diff(ctx, path, side)
	if err != nil {
		gitDiffError(w, err)
		return
	}
	diff.Staged = side == "staged"
	diff.Reviewed = g.reviewToken(workspace.ID, diff)
	if r.Method == http.MethodPost {
		if side == "unstaged" {
			// Staging takes content from the working tree, unfiltered.
			if reason, err := g.blocked(ctx, gitGuard{}, path); gitRefused(w, reason, err) {
				return
			}
		}
		if err := g.applyReviewed(ctx, workspace.ID, diff, approved.Reviewed); err != nil {
			http.Error(w, "변경 내용이나 Git 인덱스가 바뀌었습니다. Diff를 다시 확인하세요.", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, diff)
}
func (g gitWorkspace) reviewToken(workspace string, diff gitDiff) string {
	if g.prefix != "" || diff.Binary || diff.Truncated || diff.Diff == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{workspace, g.head, diff.Side, diff.Path, diff.Diff}, "\x00"))))
}
func (g gitWorkspace) applyReviewed(ctx context.Context, workspace string, diff gitDiff, token string) error {
	if token == "" || token != g.reviewToken(workspace, diff) {
		return errGitConflict
	}
	file, err := os.CreateTemp("", "ez-reviewed-*.patch")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(diff.Diff)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	args := []string{"apply", "--cached", "--whitespace=nowarn"}
	if diff.Side == "staged" {
		args = append(args, "--reverse")
	}
	_, err = g.git(ctx, 8192, append(args, "--", file.Name())...)
	return err
}
