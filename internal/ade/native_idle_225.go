package ade

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
)

// OpenCode 2.2.5 persists background ownership before releasing the foreground
// tool. Its API reports the inbox and foreground activity but has no job list.
// Use the managed process's own database only to veto unsafe writes or updates.
// Even a completed job may still have a notification to deliver.
func (p *Provider) managed225JobsIdle(ctx context.Context, session string) bool {
	if !p.upstream || p.Management != "managed" || !p.v2() || p.Version != "2.2.5" ||
		p.NativeConfig != "" || p.jobSupport == nil || p.jobSupport.Load() != -1 || p.pid <= 0 {
		return false
	}
	path := filepath.Join(p.Profile, "data", "opencode", "opencode.db")
	if resolved, err := filepath.EvalSymlinks(path); err != nil || resolved != path {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	fdDir := filepath.Join("/proc", strconv.Itoa(p.pid), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		openInfo, err := os.Stat(filepath.Join(fdDir, entry.Name()))
		if err != nil || !os.SameFile(info, openInfo) {
			continue
		}
		uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_query_only=1&_busy_timeout=250"}
		db, err := sql.Open("sqlite3", uri.String())
		if err != nil {
			return false
		}
		defer db.Close()
		var pending bool
		err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM job WHERE session_id=? OR child_session_id=?)", session, session).Scan(&pending)
		current, statErr := os.Stat(path)
		return err == nil && statErr == nil && os.SameFile(info, current) && !pending
	}
	return false
}
