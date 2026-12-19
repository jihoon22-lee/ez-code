package ade

import (
	"errors"
	"net/http"
	"os"
	"slices"
	"strconv"
	"syscall"
)

// Native GET /message returns data newest first on a descending walk.
// Its cursor names the oldest ID returned. New appends cannot shift a page.
// The Daemon binds this continuation to the workspace, store and epoch.
func writeAgentHistory(w http.ResponseWriter, r *http.Request, items []obj) {
	query := r.URL.Query()
	limit := maxHistoryLimit
	if query.Has("limit") {
		n, err := strconv.Atoi(query.Get("limit"))
		if err != nil || n <= 0 || n > maxHistoryLimit {
			http.Error(w, "invalid history limit", http.StatusBadRequest)
			return
		}
		limit = n
	}
	if typ := query.Get("type"); typ != "" {
		items = slices.DeleteFunc(items, func(m obj) bool { return str(m["type"]) != typ })
	}
	if query.Has("cursor") {
		anchor := query.Get("cursor")
		idx := slices.IndexFunc(items, func(m obj) bool { return str(m["id"]) == anchor })
		if !historyMessageID(anchor) || idx < 0 {
			http.Error(w, "missing history anchor", http.StatusBadRequest)
			return
		}
		items = items[:idx]
	}
	desc := query.Has("cursor") || query.Get("order") == "desc"
	if desc {
		slices.Reverse(items)
	}
	cursor := obj{}
	if len(items) > limit {
		items = items[:limit]
		if desc {
			cursor["next"] = items[limit-1]["id"]
		}
	}
	if items == nil {
		items = []obj{}
	}
	writeJSON(w, obj{"data": items, "cursor": cursor})
}

// Retain at most one multi-page projection per adapter. The slice is
// private to each reader. Message maps are immutable until copied by the
// ID and tool metadata projections. Never cache a directory tree or raw file.
type agentHistorySnapshot struct {
	file, native, directory string
	info                    os.FileInfo
	items                   []obj
}

func sameAgentFile(prev, current os.FileInfo) bool {
	if !os.SameFile(prev, current) || prev.Size() != current.Size() || !prev.ModTime().Equal(current.ModTime()) {
		return false
	}
	// Rewriting the same number of bytes and restoring mtime still changes ctime.
	a, aok := prev.Sys().(*syscall.Stat_t)
	b, bok := current.Sys().(*syscall.Stat_t)
	return aok && bok && a.Ctim == b.Ctim
}

func (a *agentSessions) readHistory(native, directory, file string) ([]obj, error) {
	if file == "" {
		file = findAgentSessionFile(sessionStorage(a.cfg), native)
	}
	// A new session has no file until its first turn.
	if file == "" {
		return []obj{}, nil
	}
	info, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("invalid history file")
	}
	prior := a.history.Load()
	if prior != nil && prior.file == file && prior.native == native && prior.directory == directory && sameAgentFile(prior.info, info) {
		return slices.Clone(prior.items), nil
	}
	parsed, err := readJSONLFile(file, activeMessages)
	if err != nil {
		return nil, err
	}
	if parsed.Summary.ID != native || (parsed.Summary.CWD != "" && directory != "" && resolveExistingPath(parsed.Summary.CWD) != resolveExistingPath(directory)) {
		return nil, errors.New("session history has a different owner")
	}
	items := jsonlToV2Messages(parsed.ActiveBranch)
	// Small sessions already fit in one native page. Bound the retained
	// input size and message count independently of the export limits.
	if len(items) > maxHistoryLimit && len(items) <= 8192 && info.Size() <= 4<<20 {
		if after, err := os.Lstat(file); err == nil && sameAgentFile(info, after) {
			a.history.CompareAndSwap(prior, &agentHistorySnapshot{file, native, directory, info, slices.Clone(items)})
		}
	}
	return items, nil
}

func serveAgentHistory(w http.ResponseWriter, r *http.Request, items []obj, err error) {
	if err != nil {
		http.Error(w, "대화 기록을 읽을 수 없습니다.", http.StatusBadGateway)
		return
	}
	if mid := r.PathValue("msgID"); mid != "" {
		for _, m := range items {
			if str(m["id"]) == mid || str(m["nativeID"]) == mid {
				writeWrappedJSON(w, m)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	writeAgentHistory(w, r, items)
}
