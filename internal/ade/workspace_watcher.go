package ade

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const workspaceWatchDebounce = 350 * time.Millisecond

var watchSkipDirs = map[string]bool{
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".next":        true,
	"target":       true,
	"vendor":       true,
	".venv":        true,
	"__pycache__":  true,
	".cache":       true,
}

type watchedWorkspace struct {
	id     string
	dir    string
	gitDir string
}

type workspaceWatcher struct {
	state   *State
	watcher *fsnotify.Watcher
	done    chan struct{}

	mu      sync.Mutex
	byPath  map[string]watchedWorkspace // watched dir -> workspace metadata
	wsDirs  map[string][]string         // workspaceID -> watched dirs
	pending map[string]*pendingWatchEmit
	closed  bool
}

type pendingWatchEmit struct {
	ws    watchedWorkspace
	files bool
	git   bool
	timer *time.Timer
}

func newWorkspaceWatcher(s *State) (*workspaceWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	ww := &workspaceWatcher{
		state:   s,
		watcher: w,
		done:    make(chan struct{}),
		byPath:  map[string]watchedWorkspace{},
		wsDirs:  map[string][]string{},
		pending: map[string]*pendingWatchEmit{},
	}
	go ww.loop()
	return ww, nil
}

func (ww *workspaceWatcher) close() {
	if ww == nil {
		return
	}
	ww.mu.Lock()
	if ww.closed {
		ww.mu.Unlock()
		return
	}
	ww.closed = true
	for _, p := range ww.pending {
		p.timer.Stop()
	}
	clear(ww.pending)
	ww.mu.Unlock()
	_ = ww.watcher.Close()
	<-ww.done
}

func resolveGitMetadataDir(dir string) string {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return filepath.Clean(target)
}

// sync updates watched directories to match currently registered workspaces.
func (ww *workspaceWatcher) sync(projects []Project) {
	if ww == nil {
		return
	}
	desired := map[string]watchedWorkspace{}
	for _, p := range projects {
		for _, ws := range p.Workspaces {
			if ws.ID == "" || ws.Directory == "" {
				continue
			}
			clean := filepath.Clean(ws.Directory)
			desired[ws.ID] = watchedWorkspace{
				id:     ws.ID,
				dir:    clean,
				gitDir: resolveGitMetadataDir(clean),
			}
		}
	}

	ww.mu.Lock()
	if ww.closed {
		ww.mu.Unlock()
		return
	}
	// Remove unwatched workspaces
	for wsID, dirs := range ww.wsDirs {
		if _, ok := desired[wsID]; !ok {
			for _, d := range dirs {
				_ = ww.watcher.Remove(d)
				delete(ww.byPath, d)
			}
			delete(ww.wsDirs, wsID)
		}
	}
	// Add new workspaces (root + .git + .git/refs/heads + shallow top-level source dirs)
	for wsID, meta := range desired {
		if _, exists := ww.wsDirs[wsID]; exists {
			continue
		}
		var added []string
		addDir := func(d string) {
			if d == "" {
				return
			}
			if _, already := ww.byPath[d]; already {
				return
			}
			if err := ww.watcher.Add(d); err == nil {
				ww.byPath[d] = meta
				added = append(added, d)
			}
		}
		addDir(meta.dir)
		if meta.gitDir != "" {
			addDir(meta.gitDir)
			addDir(filepath.Join(meta.gitDir, "refs", "heads"))
		}
		// Watch immediate non-skipped subdirectories (capped at 48 to stay well under inotify limits)
		if entries, err := os.ReadDir(meta.dir); err == nil {
			count := 0
			for _, e := range entries {
				if count >= 48 || !e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasPrefix(name, ".") || watchSkipDirs[name] {
					continue
				}
				addDir(filepath.Join(meta.dir, name))
				count++
			}
		}
		ww.wsDirs[wsID] = added
	}
	ww.mu.Unlock()
}

func (ww *workspaceWatcher) loop() {
	defer close(ww.done)
	for {
		select {
		case ev, ok := <-ww.watcher.Events:
			if !ok {
				return
			}
			ww.handleEvent(ev)
		case _, ok := <-ww.watcher.Errors:
			if !ok {
				return
			}
		}
	}
}

func (ww *workspaceWatcher) handleEvent(ev fsnotify.Event) {
	if ev.Op == 0 || ev.Op == fsnotify.Chmod {
		return
	}
	name := filepath.Clean(ev.Name)
	parent := filepath.Dir(name)
	base := filepath.Base(name)
	// Ignore temporary git lock files and swap files
	if strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".swp") || strings.HasSuffix(base, "~") {
		return
	}

	ww.mu.Lock()
	if ww.closed {
		ww.mu.Unlock()
		return
	}
	meta, ok := ww.byPath[parent]
	if !ok {
		meta, ok = ww.byPath[name]
	}
	if !ok {
		ww.mu.Unlock()
		return
	}

	isGit := meta.gitDir != "" && (name == meta.gitDir || strings.HasPrefix(name, meta.gitDir+string(os.PathSeparator)))
	// Ignore noisy git object/log writes; react to HEAD, index, refs, and working tree edits
	if isGit {
		rel, _ := filepath.Rel(meta.gitDir, name)
		if rel != "HEAD" && rel != "index" && !strings.HasPrefix(rel, "refs"+string(os.PathSeparator)) {
			ww.mu.Unlock()
			return
		}
	}

	p, exists := ww.pending[meta.id]
	if !exists {
		wsCopy := meta
		p = &pendingWatchEmit{ws: wsCopy}
		p.timer = time.AfterFunc(workspaceWatchDebounce, func() {
			ww.flush(wsCopy.id)
		})
		ww.pending[meta.id] = p
	} else {
		p.timer.Reset(workspaceWatchDebounce)
	}
	if isGit {
		p.git = true
	} else {
		p.files = true
		p.git = true
	}
	ww.mu.Unlock()
}

func (ww *workspaceWatcher) flush(wsID string) {
	ww.mu.Lock()
	p, ok := ww.pending[wsID]
	if !ok || ww.closed {
		ww.mu.Unlock()
		return
	}
	delete(ww.pending, wsID)
	ww.mu.Unlock()

	invalidateBranchCache(p.ws.dir)
	branch := workspaceGitBranch(p.ws.dir)
	kinds := make([]string, 0, 2)
	if p.files {
		kinds = append(kinds, "files")
	}
	if p.git {
		kinds = append(kinds, "git")
	}
	if len(kinds) == 0 {
		kinds = append(kinds, "git")
	}
	payload := obj{"workspace": wsID, "kinds": kinds}
	if branch != "" {
		payload["branch"] = branch
	}
	ww.state.mu.Lock()
	ww.state.emit("", "workspace-changed", payload)
	ww.state.mu.Unlock()
}
