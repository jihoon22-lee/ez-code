package ade

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// roleLogLimit matches the launcher's: scripts/dev sets <role>.log aside as
// <role>.log.1 when it starts a role and the file is larger than this.
const roleLogLimit = 16 << 20

var roleLogCheck = 10 * time.Second

// SetupRoleLogging makes the role write one JSON object a line to standard
// error, the role's log file when the launcher started it. The log
// package's output goes the same way. Crash output from the runtime stays
// plain text, so a reader of the log has to skip lines that are not JSON.
//
// It is called by the program for the Daemon and the Gateway, not when the
// package is loaded: tests capture the log package's output themselves.
func SetupRoleLogging(role string) {
	handler := slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})
	slog.SetDefault(slog.New(handler).With("role", role))
}

// KeepRoleLogSmall sets the role's log aside as <role>.log.1 whenever it
// grows past the launcher's limit while the role runs, and goes on writing
// to a new <role>.log. The launcher only looks at the size when it starts a
// role, and a Daemon runs for weeks.
//
// It acts only while standard output and standard error are that very file
// (the same device and inode as <root>/<role>.log), as the launcher opens
// them. A role started any other way is left alone.
func KeepRoleLogSmall(ctx context.Context, role string) {
	root, err := instanceRoot()
	if err != nil {
		return
	}
	path := filepath.Join(root, role+".log")
	ticker := time.NewTicker(roleLogCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := rotateRoleLog(path, roleLogLimit); err != nil {
			slog.Warn("the role log could not be set aside", "error", err.Error())
		}
	}
}

func rotateRoleLog(path string, limit int64) error {
	var out, errs, file unix.Stat_t
	if err := unix.Fstat(2, &errs); err != nil {
		return err
	}
	if errs.Size <= limit {
		return nil
	}
	if err := unix.Fstat(1, &out); err != nil {
		return err
	}
	// Lstat: a link planted in place of the log is not followed.
	if err := unix.Lstat(path, &file); err != nil {
		return nil
	}
	same := func(a, b unix.Stat_t) bool { return a.Dev == b.Dev && a.Ino == b.Ino }
	if file.Mode&unix.S_IFMT != unix.S_IFREG || !same(errs, file) || !same(out, file) {
		return nil
	}
	if err := os.Rename(path, path+".1"); err != nil {
		return err
	}
	next, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		// Still writing to <role>.log.1; the launcher sets that aside next time.
		return err
	}
	defer next.Close()
	// Each replaces the descriptor at once; a write already under way ends
	// in the old file.
	if err := unix.Dup3(int(next.Fd()), 1, 0); err != nil {
		return err
	}
	return unix.Dup3(int(next.Fd()), 2, 0)
}
