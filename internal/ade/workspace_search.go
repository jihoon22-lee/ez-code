package ade

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	workspaceSearchMaxMatches = 150
	workspaceSearchMaxFiles   = 2000
	workspaceSearchMaxFileSz  = 256 << 10
	// `git grep` output read before the search is reported partial.
	workspaceGrepOutputLimit = 4 << 20
)

// inSkippedSearchDir reports whether a path lies in a directory the search skips.
func inSkippedSearchDir(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(name string) bool { return skipSearchDirs[name] })
}

type reviewMatch struct {
	Size *int64 `json:"size,omitempty"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func workspaceNameMatches(ctx context.Context, root *os.File, query string, limit int) ([]reviewMatch, bool, error) {
	dirs := []string{""}
	visited := 0
	matches := []reviewMatch{}
	needle := strings.ToLower(query)
	partial := false
	for len(dirs) > 0 {
		dir := dirs[0]
		dirs = dirs[1:]
		var cursor *workspaceTreeCursor
		for {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			entries, next, err := workspaceTree(root, dir, cursor)
			if err != nil {
				if dir == "" {
					return nil, false, err
				}
				partial = true
				break
			}
			for _, e := range entries {
				visited++
				if visited > 16384 {
					return matches, true, nil
				}
				if !validReviewPath(e.Path) {
					continue
				}
				if e.Kind == "directory" {
					if !skipSearchDirs[e.Name] {
						dirs = append(dirs, e.Path)
					}
					continue
				}
				if e.Kind == "file" && strings.Contains(strings.ToLower(e.Path), needle) {
					if len(matches) >= limit {
						return matches, true, nil
					}
					matches = append(matches, reviewMatch{Path: e.Path, Size: e.Size})
				}
			}
			if next == nil {
				break
			}
			cursor = next
		}
	}
	return matches, partial, nil
}

// workspaceTextSearch searches real repositories rapidly:
// 1. ripgrep (`rg --json`) if installed on the host
// 2. git grep across tracked and nonignored untracked files
// 3. Safe openat2 Go scanner skipping node_modules/.git/dist/vendor
func workspaceTextSearch(ctx context.Context, dir string, root *os.File, query string, limit int) ([]reviewMatch, bool, error) {
	searchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	// 1. Try ripgrep if present (isolated env, --no-config --no-follow, streamed stdout)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		rgCtx, rgCancel := context.WithCancel(searchCtx)
		args := []string{"--no-config", "--no-follow", "--json", "--fixed-strings", "--ignore-case", "--max-filesize", strconv.Itoa(workspaceSearchMaxFileSz)}
		for name := range skipSearchDirs {
			args = append(args, "--glob", "!**/"+name+"/**")
		}
		args = append(args, "--", query, ".")
		cmd := exec.CommandContext(rgCtx, rgPath, args...)
		cmd.Dir = workspaceFDPath(root)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
		stdout, pipeErr := cmd.StdoutPipe()
		if pipeErr == nil && cmd.Start() == nil {
			matches := []reviewMatch{}
			partial := false
			scanner := bufio.NewScanner(stdout)
			scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
			for scanner.Scan() {
				var row struct {
					Type string `json:"type"`
					Data struct {
						Path       struct{ Text string } `json:"path"`
						LineNumber int                   `json:"line_number"`
						Lines      struct{ Text string } `json:"lines"`
					} `json:"data"`
				}
				if json.Unmarshal(scanner.Bytes(), &row) != nil {
					partial = true
					continue
				}
				if row.Type != "match" {
					continue
				}
				p := strings.TrimPrefix(row.Data.Path.Text, "./")
				if !validWorkspacePath(p) || inSkippedSearchDir(p) || row.Data.LineNumber <= 0 || row.Data.Lines.Text == "" {
					continue
				}
				if len(matches) >= limit {
					partial = true
					rgCancel()
					break
				}
				matches = append(matches, reviewMatch{
					Path: p,
					Line: row.Data.LineNumber,
					Text: clippedText(strings.TrimSpace(row.Data.Lines.Text), 240),
				})
			}
			if scanner.Err() != nil {
				rgCancel()
			}
			waitErr := cmd.Wait()
			rgCancel()
			if searchCtx.Err() != nil {
				return matches, true, nil
			}
			if partial || (scanner.Err() == nil && (waitErr == nil || (cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1))) {
				return matches, partial, nil
			}
		} else {
			rgCancel()
		}
	}

	// 2. Try `git grep` inside Git repositories, through the shared wrapper
	// (fixed Git, no repository hooks or monitors). Git itself leaves the
	// skipped directories out: dropped only from its output, a committed
	// bundle could fill the output limit before the sources are reached.
	// The wrapper reads pathspecs literally, which this call turns off; its
	// pathspecs are the fixed ones below and the query is not one.
	if _, statErr := os.Stat(dir + "/.git"); statErr == nil {
		args := []string{"--no-literal-pathspecs", "grep", "--untracked", "--exclude-standard", "-z", "-n", "-I", "--no-color", "-F", "-i", "-e", query, "--", "."}
		for _, name := range slices.Sorted(maps.Keys(skipSearchDirs)) {
			args = append(args, ":(exclude,glob)**/"+name+"/**")
		}
		// A UTF-8 locale, as before, so -i folds case beyond ASCII.
		out, err := gitCommand(searchCtx, workspaceFDPath(root), workspaceGrepOutputLimit, []string{"LC_ALL=C.UTF-8"}, args...)
		partial := errors.Is(err, errGitOutputLimit)
		if err == nil || partial || gitExit(err, 1) {
			matches := []reviewMatch{}
			lines := strings.Split(string(out), "\n")
			byFile := map[string]bool{}
			if partial {
				lines = lines[:len(lines)-1] // The last line may be cut.
			}
			for _, line := range lines {
				p, rest, ok := strings.Cut(line, "\x00")
				if !ok || !validWorkspacePath(p) || inSkippedSearchDir(p) {
					continue
				}
				lnStr, snippet, ok := strings.Cut(rest, "\x00")
				if !ok {
					continue
				}
				valid, checked := byFile[p]
				if !checked {
					st, statErr := workspaceLstat(root, p)
					if statErr != nil {
						partial = true
					}
					valid = statErr == nil && st.Size <= workspaceSearchMaxFileSz
					byFile[p] = valid
				}
				ln, parseErr := strconv.Atoi(lnStr)
				if !valid || parseErr != nil || ln <= 0 || !utf8.ValidString(snippet) {
					continue
				}
				if len(matches) >= limit {
					partial = true
					break
				}
				matches = append(matches, reviewMatch{
					Path: p,
					Line: ln,
					Text: clippedText(strings.TrimSpace(snippet), 240),
				})
			}
			return matches, partial, nil
		}
	}

	// Use the bounded Go walker when external search tools are unavailable.
	needle := strings.ToLower(query)
	dirs := []string{""}
	matches := []reviewMatch{}
	scannedFiles := 0
	partial := false
	for len(dirs) > 0 {
		curDir := dirs[0]
		dirs = dirs[1:]
		var cursor *workspaceTreeCursor
		for {
			if err := searchCtx.Err(); err != nil {
				return matches, true, nil
			}
			entries, next, err := workspaceTree(root, curDir, cursor)
			if err != nil {
				if curDir == "" {
					return nil, false, err
				}
				partial = true
				break
			}
			for _, e := range entries {
				if !validReviewPath(e.Path) {
					continue
				}
				if e.Kind == "directory" {
					if !skipSearchDirs[e.Name] {
						dirs = append(dirs, e.Path)
					}
					continue
				}
				if e.Kind != "file" {
					continue
				}
				if scannedFiles >= workspaceSearchMaxFiles {
					return matches, true, nil
				}
				scannedFiles++
				if e.Size != nil && *e.Size > workspaceSearchMaxFileSz {
					continue
				}
				data, _, err := readWorkspaceBytes(root, e.Path, workspaceSearchMaxFileSz)
				if err != nil {
					partial = true
					continue
				}
				if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
					continue
				}
				for idx, line := range strings.Split(string(data), "\n") {
					if strings.Contains(strings.ToLower(line), needle) {
						if len(matches) >= limit {
							return matches, true, nil
						}
						matches = append(matches, reviewMatch{
							Path: e.Path,
							Line: idx + 1,
							Text: clippedText(strings.TrimSpace(line), 240),
						})
					}
				}
			}
			if next == nil {
				break
			}
			cursor = next
		}
	}
	return matches, partial, nil
}

func (s *State) workspaceSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mode := r.URL.Query().Get("mode")
	if q == "" || len(q) > 160 || !utf8.ValidString(q) || strings.IndexFunc(q, unicode.IsControl) >= 0 || mode != "name" && mode != "text" {
		http.Error(w, "검색어와 검색 범위를 확인하세요.", 400)
		return
	}
	limit := workspaceSearchMaxMatches
	if r.URL.Query().Has("limit") {
		n, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || n < 1 {
			http.Error(w, "검색 결과 개수는 양의 정수여야 합니다.", http.StatusBadRequest)
			return
		}
		limit = min(n, workspaceSearchMaxMatches)
	}
	_, ws, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(ws.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()
	var matches []reviewMatch
	var partial bool
	if mode == "name" {
		if s.treeCache != nil {
			files, flatPartial, flatErr := workspaceFlatFilesCached(r.Context(), s.treeCache, ws, root)
			if flatErr != nil {
				err = flatErr
			} else {
				needle := strings.ToLower(q)
				matches = []reviewMatch{}
				partial = flatPartial
				for _, e := range files {
					if strings.Contains(strings.ToLower(e.Path), needle) {
						if len(matches) >= limit {
							partial = true
							break
						}
						matches = append(matches, reviewMatch{Path: e.Path, Size: e.Size})
					}
				}
			}
		} else {
			matches, partial, err = workspaceNameMatches(r.Context(), root, q, limit)
		}
	} else {
		matches, partial, err = workspaceTextSearch(r.Context(), ws.Directory, root, q, limit)
	}
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	writeJSON(w, obj{"matches": matches, "truncated": partial})
}
