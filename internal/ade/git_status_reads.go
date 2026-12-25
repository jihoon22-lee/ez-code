package ade

import (
	"context"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// The Project read lock holds each registration across the read, including
// while waiting. Also identify the actual open directory: an external move
// can put a different repository at the same pathname.
type gitStatusKey struct {
	project, workspace, directory string
	device, inode                 uint64
}

func statusKey(project string, workspace Workspace, root *os.File) (gitStatusKey, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(root.Fd()), &st); err != nil {
		return gitStatusKey{}, err
	}
	return gitStatusKey{project, workspace.ID, workspace.Directory, uint64(st.Dev), st.Ino}, nil
}

// Only simultaneous GETs share work. Once the read finishes a new request
// always consults Git. The handler serializes its result without mutating it.
type gitStatusReads struct {
	mu      sync.Mutex
	pending map[gitStatusKey]*gitStatusRead
}
type gitStatusRead struct {
	done   chan struct{}
	status gitStatus
	err    error
	retry  bool
}

func (reads *gitStatusReads) get(ctx context.Context, key gitStatusKey, read func() (gitStatus, error)) (gitStatus, error) {
	for ctx.Err() == nil {
		reads.mu.Lock()
		if f := reads.pending[key]; f != nil {
			reads.mu.Unlock()
			select {
			case <-ctx.Done():
				return gitStatus{}, ctx.Err()
			case <-f.done:
				// A reader whose request outlives the first one's deadline
				// can retry on its own pinned directory and deadline.
				if f.retry {
					continue
				}
				return f.status, f.err
			}
		}
		if reads.pending == nil {
			reads.pending = make(map[gitStatusKey]*gitStatusRead)
		}
		f := &gitStatusRead{done: make(chan struct{}), retry: true}
		reads.pending[key] = f
		reads.mu.Unlock()
		defer func() {
			reads.mu.Lock()
			delete(reads.pending, key)
			close(f.done)
			reads.mu.Unlock()
		}()
		f.status, f.err = read()
		f.retry = ctx.Err() != nil
		return f.status, f.err
	}
	return gitStatus{}, ctx.Err()
}

func readWorkspaceStatus(ctx context.Context, root *os.File) (gitStatus, error) {
	g, available, err := discoverGit(ctx, root)
	if err != nil {
		return gitStatus{}, err
	}
	if !available {
		return gitStatus{Changes: []gitChange{}, Staged: []gitFlatChange{}, Unstaged: []gitFlatChange{}}, nil
	}
	return g.status(ctx)
}
