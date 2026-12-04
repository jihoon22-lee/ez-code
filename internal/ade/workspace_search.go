package ade

import (
	"context"
	"net/http"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Page the registered workspace through the same directory handles used by the
// explorer. Bound both enumeration and the response on large network mounts.
func workspaceNameMatches(ctx context.Context, root *os.File, query string) ([]reviewMatch, bool, error) {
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
				if visited > 8192 {
					return matches, true, nil
				}
				if !validReviewPath(e.Path) {
					continue
				}
				if e.Kind == "directory" {
					dirs = append(dirs, e.Path)
					continue
				}
				if e.Kind == "file" && strings.Contains(strings.ToLower(e.Path), needle) {
					if len(matches) == reviewMatches {
						return matches, true, nil
					}
					matches = append(matches, reviewMatch{Path: e.Path})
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
	if q == "" || len(q) > reviewQueryLimit || !utf8.ValidString(q) || strings.IndexFunc(q, unicode.IsControl) >= 0 || mode != "name" && mode != "text" {
		http.Error(w, "검색어와 검색 범위를 확인하세요.", 400)
		return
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
		matches, partial, err = workspaceNameMatches(r.Context(), root, q)
	} else {
		matches, partial, err = reviewWorkspaceSearch(r.Context(), root, "", q)
	}
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	writeJSON(w, obj{"matches": matches, "truncated": partial})
}
