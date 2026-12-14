package ade

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Each Provider start gets its tool socket in a folder of its own directly in
// /tmp: a unix socket's path is limited to 108 bytes, and an instance root
// may leave too little of that. The folder is named for the instance root
// (surfaceSocketTag) and removed when the Provider stops, but a Daemon that is
// killed leaves it behind. So a Daemon that starts removes what Daemons of
// this user left there (sweepSurfaceSockets): those of its own root at once,
// since it holds the root's lock and the Daemon that made them is gone, and
// any other once no Daemon listens on its socket.

const (
	surfaceSocketBase   = "/tmp"
	surfaceSocketPrefix = "ez-surface-"
	// surfaceSocketQuiet is how long another root's folder must have been
	// left as it is before its socket is tried: a Daemon that is making its
	// folder right now has not listened on it yet.
	surfaceSocketQuiet = time.Minute
)

// surfaceSocketTag names the socket folders of an instance root.
func surfaceSocketTag(root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return hex.EncodeToString(sum[:6])
}

// surfaceSocketPattern is what os.MkdirTemp makes a socket folder's name of.
func surfaceSocketPattern(tag string) string {
	if tag == "" {
		return surfaceSocketPrefix
	}
	return surfaceSocketPrefix + tag + "-"
}

// sweepSurfaceSockets removes from base the socket folders that killed
// Daemons of this user left, and says how many. It removes only a directory
// of this user's, never a link: one of the root that tag names, or another
// whose socket refuses a connection (or that has none) and that has not
// changed for surfaceSocketQuiet.
func sweepSurfaceSockets(base, tag string, now time.Time) int {
	entries, err := os.ReadDir(base)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, surfaceSocketPrefix) {
			continue
		}
		dir := filepath.Join(base, name)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != uint32(os.Geteuid()) {
			continue
		}
		own := tag != "" && strings.HasPrefix(name, surfaceSocketPattern(tag))
		if !own && (now.Sub(info.ModTime()) < surfaceSocketQuiet || answering(filepath.Join(dir, "tool.sock"))) {
			continue
		}
		// /tmp is sticky: no other user can swap the folder for a link
		// between the check and the removal.
		if os.RemoveAll(dir) == nil {
			removed++
		}
	}
	return removed
}

// answering says whether a Daemon may still listen on the socket: anything
// but a refused connection or no socket at all counts as yes.
func answering(path string) bool {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		conn.Close()
		return true
	}
	return !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, fs.ErrNotExist)
}
