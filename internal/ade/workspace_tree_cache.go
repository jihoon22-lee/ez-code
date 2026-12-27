package ade

import (
	"container/list"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	workspaceTreeCacheMaxEntries = 64000
	workspaceFlatFileCap         = 16384
)

type treeCacheKey struct {
	wsID string
	dir  string // workspace root directory
	path string // workspace-relative directory path ("" for root)
}

type cachedDirRecord struct {
	key     treeCacheKey
	stamp   workspaceDirectoryStamp
	entries []workspaceEntry
}

type cachedFlatFiles struct {
	wsID      string
	dir       string
	rootStamp workspaceDirectoryStamp
	files     []workspaceEntry
	partial   bool
}

// workspaceTreeCache caches directory listings and flat file inventories per
// workspace, invalidated incrementally by workspaceWatcher (fsnotify) events
// and double-checked against kernel directory stamps (dev/ino/mtime/ctime).
type workspaceTreeCache struct {
	mu           sync.Mutex
	maxEntries   int
	totalEntries int
	dirOrder     *list.List
	dirs         map[treeCacheKey]*list.Element
	flat         map[string]*cachedFlatFiles // wsID -> flat file inventory
}

func newWorkspaceTreeCache(maxEntries int) *workspaceTreeCache {
	if maxEntries <= 0 {
		maxEntries = workspaceTreeCacheMaxEntries
	}
	return &workspaceTreeCache{
		maxEntries: maxEntries,
		dirOrder:   list.New(),
		dirs:       map[treeCacheKey]*list.Element{},
		flat:       map[string]*cachedFlatFiles{},
	}
}

func (c *workspaceTreeCache) getDir(wsID, wsDir, relPath string, stamp workspaceDirectoryStamp) ([]workspaceEntry, bool) {
	if c == nil || wsID == "" {
		return nil, false
	}
	key := treeCacheKey{wsID: wsID, dir: wsDir, path: relPath}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.dirs[key]
	if !ok {
		return nil, false
	}
	rec := elem.Value.(*cachedDirRecord)
	if rec.stamp != stamp {
		c.removeDirLocked(elem)
		return nil, false
	}
	c.dirOrder.MoveToFront(elem)
	return slices.Clone(rec.entries), true
}

func (c *workspaceTreeCache) putDir(wsID, wsDir, relPath string, stamp workspaceDirectoryStamp, entries []workspaceEntry) {
	if c == nil || wsID == "" || len(entries) > c.maxEntries/2 {
		return
	}
	key := treeCacheKey{wsID: wsID, dir: wsDir, path: relPath}
	rec := &cachedDirRecord{
		key:     key,
		stamp:   stamp,
		entries: slices.Clone(entries),
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.dirs[key]; ok {
		old := elem.Value.(*cachedDirRecord)
		c.totalEntries -= len(old.entries)
		elem.Value = rec
		c.totalEntries += len(rec.entries)
		c.dirOrder.MoveToFront(elem)
	} else {
		elem := c.dirOrder.PushFront(rec)
		c.dirs[key] = elem
		c.totalEntries += len(rec.entries)
	}
	c.evictLocked()
}

func (c *workspaceTreeCache) getFlat(wsID, wsDir string, rootStamp workspaceDirectoryStamp) ([]workspaceEntry, bool, bool) {
	if c == nil || wsID == "" {
		return nil, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.flat[wsID]
	if !ok || rec.dir != wsDir || rec.rootStamp != rootStamp {
		return nil, false, false
	}
	return slices.Clone(rec.files), rec.partial, true
}

func (c *workspaceTreeCache) putFlat(wsID, wsDir string, rootStamp workspaceDirectoryStamp, files []workspaceEntry, partial bool) {
	if c == nil || wsID == "" || len(files) > c.maxEntries/2 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.flat[wsID]; ok {
		c.totalEntries -= len(old.files)
	}
	c.flat[wsID] = &cachedFlatFiles{
		wsID:      wsID,
		dir:       wsDir,
		rootStamp: rootStamp,
		files:     slices.Clone(files),
		partial:   partial,
	}
	c.totalEntries += len(files)
	c.evictLocked()
}

// invalidatePaths drops only the directories affected by the reported relative
// paths (plus the workspace's flat file cache). A nil/empty paths slice
// invalidates every cached directory for the workspace.
func (c *workspaceTreeCache) invalidatePaths(wsID string, relPaths []string) {
	if c == nil || wsID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.flat[wsID]; ok {
		c.totalEntries -= len(old.files)
		delete(c.flat, wsID)
	}
	if len(relPaths) == 0 {
		c.invalidateDirsLocked(wsID, nil)
		return
	}
	affected := make(map[string]bool, len(relPaths)*2)
	for _, raw := range relPaths {
		clean := filepath.ToSlash(filepath.Clean(raw))
		if clean == "." || clean == "" {
			affected[""] = true
			continue
		}
		affected[clean] = true
		parent := filepath.ToSlash(filepath.Dir(clean))
		if parent == "." {
			parent = ""
		}
		affected[parent] = true
	}
	c.invalidateDirsLocked(wsID, affected)
}

func (c *workspaceTreeCache) invalidateWorkspace(wsID string) {
	c.invalidatePaths(wsID, nil)
}

func (c *workspaceTreeCache) invalidateDirsLocked(wsID string, affected map[string]bool) {
	for e := c.dirOrder.Front(); e != nil; {
		next := e.Next()
		rec := e.Value.(*cachedDirRecord)
		if rec.key.wsID == wsID {
			if affected == nil || affected[rec.key.path] {
				c.removeDirLocked(e)
			}
		}
		e = next
	}
}

func (c *workspaceTreeCache) removeDirLocked(e *list.Element) {
	rec := e.Value.(*cachedDirRecord)
	c.totalEntries -= len(rec.entries)
	delete(c.dirs, rec.key)
	c.dirOrder.Remove(e)
}

func (c *workspaceTreeCache) evictLocked() {
	for c.totalEntries > c.maxEntries {
		back := c.dirOrder.Back()
		if back != nil {
			c.removeDirLocked(back)
			continue
		}
		// Evict a flat inventory if directory cache is already empty.
		for id, rec := range c.flat {
			c.totalEntries -= len(rec.files)
			delete(c.flat, id)
			break
		}
		if len(c.flat) == 0 {
			break
		}
	}
}

func (c *workspaceTreeCache) stats() (dirs int, totalEntries int) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.dirs), c.totalEntries
}

// workspaceTreeFull reads all entries of a single directory (bounded by scan cap)
// using the kernel-pinned root FD and validates the directory stamp before/after.
func workspaceTreeFull(root *os.File, path string) ([]workspaceEntry, workspaceDirectoryStamp, bool, error) {
	dirPath := path
	if dirPath == "" {
		dirPath = "."
	}
	fd, err := workspaceOpenAt(root, dirPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK)
	if err != nil {
		return nil, workspaceDirectoryStamp{}, false, err
	}
	defer unix.Close(fd)
	stamp, err := workspaceStamp(fd)
	if err != nil {
		return nil, workspaceDirectoryStamp{}, false, err
	}
	entries := make([]workspaceEntry, 0, workspaceTreePageSize)
	buffer := make([]byte, 16<<10)
	truncated := false
	scanned := 0
	for {
		n, err := unix.ReadDirent(fd, buffer)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, workspaceDirectoryStamp{}, false, err
		}
		if n == 0 {
			break
		}
		for data := buffer[:n]; len(data) > 0; {
			name, _, consumed, err := workspaceDirent(data)
			if err != nil {
				return nil, workspaceDirectoryStamp{}, false, err
			}
			data = data[consumed:]
			if scanned >= workspaceTreeScanLimit {
				truncated = true
				break
			}
			scanned++
			if name != "" && validWorkspacePath(name) && !strings.Contains(name, "/") {
				var info unix.Stat_t
				if err := unix.Fstatat(fd, name, &info, unix.AT_SYMLINK_NOFOLLOW); err == nil {
					itemPath := name
					if path != "" {
						itemPath = path + "/" + name
					}
					entries = append(entries, workspaceTreeEntry(name, itemPath, info))
				}
			}
		}
		if truncated {
			break
		}
	}
	finalFD, err := workspaceOpenAt(root, dirPath, unix.O_PATH|unix.O_DIRECTORY)
	if err != nil {
		return nil, workspaceDirectoryStamp{}, false, errWorkspaceChanged
	}
	defer unix.Close(finalFD)
	final, err := workspaceStamp(finalFD)
	if err != nil || final != stamp {
		return nil, workspaceDirectoryStamp{}, false, errWorkspaceChanged
	}
	return entries, stamp, truncated, nil
}

// workspaceTreeCached serves a paginated directory listing using the
// fsnotify-invalidated directory cache while preserving kernel path checks and
// stamp-checked cursor conflict detection.
func workspaceTreeCached(cache *workspaceTreeCache, ws Workspace, root *os.File, path string, cursor *workspaceTreeCursor) ([]workspaceEntry, *workspaceTreeCursor, error) {
	if cache == nil {
		return workspaceTree(root, path, cursor)
	}
	dirPath := path
	if dirPath == "" {
		dirPath = "."
	}
	refFD, err := workspaceOpenAt(root, dirPath, unix.O_PATH|unix.O_DIRECTORY)
	if err != nil {
		return nil, nil, err
	}
	stamp, err := workspaceStamp(refFD)
	_ = unix.Close(refFD)
	if err != nil {
		return nil, nil, err
	}
	if cursor != nil && cursor.Directory != stamp {
		return nil, nil, errWorkspaceChanged
	}
	// If a legacy/kernel-cookie cursor is passed (Cached == false), fall back
	// directly to workspaceTree so existing cookie pagination stays identical.
	if cursor != nil && !cursor.Cached {
		return workspaceTree(root, path, cursor)
	}

	entries, hit := cache.getDir(ws.ID, ws.Directory, path, stamp)
	if !hit {
		full, builtStamp, truncated, err := workspaceTreeFull(root, path)
		if err != nil {
			return nil, nil, err
		}
		if truncated {
			// Directory exceeded single-directory scan cap; fall back to streaming cursor.
			return workspaceTree(root, path, nil)
		}
		if builtStamp != stamp {
			return nil, nil, errWorkspaceChanged
		}
		cache.putDir(ws.ID, ws.Directory, path, stamp, full)
		entries = full
	}

	start := 0
	if cursor != nil {
		if cursor.Offset < 0 || int(cursor.Offset) > len(entries) {
			return nil, nil, errWorkspaceChanged
		}
		start = int(cursor.Offset)
	}
	end := min(len(entries), start+workspaceTreePageSize)
	page := slices.Clone(entries[start:end])
	var next *workspaceTreeCursor
	if end < len(entries) {
		next = &workspaceTreeCursor{Directory: stamp, Offset: int64(end), Cached: true}
	}
	return page, next, nil
}

// workspaceFlatFilesCached builds or serves a cached flat file inventory of
// the workspace (up to workspaceFlatFileCap files) using per-directory caching.
func workspaceFlatFilesCached(ctx context.Context, cache *workspaceTreeCache, ws Workspace, root *os.File) ([]workspaceEntry, bool, error) {
	rootFD, err := workspaceOpenAt(root, ".", unix.O_PATH|unix.O_DIRECTORY)
	if err != nil {
		return nil, false, err
	}
	rootStamp, err := workspaceStamp(rootFD)
	_ = unix.Close(rootFD)
	if err != nil {
		return nil, false, err
	}
	if files, partial, ok := cache.getFlat(ws.ID, ws.Directory, rootStamp); ok {
		return files, partial, nil
	}

	dirs := []string{""}
	files := make([]workspaceEntry, 0, 256)
	visited := 0
	partial := false
	for len(dirs) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		dir := dirs[0]
		dirs = dirs[1:]

		var dirEntries []workspaceEntry
		if cache != nil {
			dPath := dir
			if dPath == "" {
				dPath = "."
			}
			if fd, openErr := workspaceOpenAt(root, dPath, unix.O_PATH|unix.O_DIRECTORY); openErr == nil {
				st, stErr := workspaceStamp(fd)
				_ = unix.Close(fd)
				if stErr == nil {
					if cached, hit := cache.getDir(ws.ID, ws.Directory, dir, st); hit {
						dirEntries = cached
					} else if full, builtStamp, trunc, scanErr := workspaceTreeFull(root, dir); scanErr == nil {
						if !trunc && builtStamp == st {
							cache.putDir(ws.ID, ws.Directory, dir, st, full)
						}
						if trunc {
							partial = true
						}
						dirEntries = full
					} else {
						if dir == "" {
							return nil, false, scanErr
						}
						partial = true
						continue
					}
				}
			} else if dir == "" {
				return nil, false, openErr
			} else {
				partial = true
				continue
			}
		} else {
			full, _, trunc, scanErr := workspaceTreeFull(root, dir)
			if scanErr != nil {
				if dir == "" {
					return nil, false, scanErr
				}
				partial = true
				continue
			}
			if trunc {
				partial = true
			}
			dirEntries = full
		}

		for _, e := range dirEntries {
			visited++
			if visited > workspaceFlatFileCap {
				partial = true
				break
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
			if e.Kind == "file" {
				files = append(files, e)
			}
		}
		if visited > workspaceFlatFileCap {
			break
		}
	}
	cache.putFlat(ws.ID, ws.Directory, rootStamp, files, partial)
	return files, partial, nil
}
