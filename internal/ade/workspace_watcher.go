package ade

import (
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const workspaceViewedDirs = 96

// A change is reported once the workspace has been quiet for the debounce,
// but no later than the maximum wait after the first unreported change, so
// a build or log that writes without pause still refreshes the UI.
var (
	workspaceWatchDebounce = 350 * time.Millisecond
	workspaceWatchMaxWait  = 2 * time.Second
)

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
	id           string
	dir          string
	gitDir       string
	gitCommonDir string
}

type workspaceWatcher struct {
	state   *State
	watcher *fsnotify.Watcher
	done    chan struct{}

	mu         sync.Mutex
	byPath     map[string]map[string]watchedWorkspace // A nested registration can share an inotify watch.
	registered map[string]watchedWorkspace
	recent     map[string][]string
	updates    chan struct{}
	pending    map[string]*pendingWatchEmit
	closed     bool
}

type pendingWatchEmit struct {
	ws    watchedWorkspace
	files bool
	paths map[string]bool
	git   bool
	timer *time.Timer
	first time.Time // when the oldest unreported change arrived
}

func newWorkspaceWatcher(s *State) (*workspaceWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	ww := &workspaceWatcher{
		state:      s,
		watcher:    w,
		done:       make(chan struct{}),
		byPath:     map[string]map[string]watchedWorkspace{},
		registered: map[string]watchedWorkspace{},
		recent:     map[string][]string{},
		updates:    make(chan struct{}, 1),
		pending:    map[string]*pendingWatchEmit{},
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

func (ww *workspaceWatcher) add(meta watchedWorkspace, dir string) bool {
	owners := ww.byPath[dir]
	if len(owners) == 0 {
		if err := ww.watcher.Add(dir); err != nil {
			return false
		}
		owners = map[string]watchedWorkspace{}
		ww.byPath[dir] = owners
	}
	owners[meta.id] = meta
	return true
}

func (ww *workspaceWatcher) remove(id, dir string) {
	owners := ww.byPath[dir]
	delete(owners, id)
	if len(owners) == 0 {
		_ = ww.watcher.Remove(dir)
		delete(ww.byPath, dir)
	}
}

func resolveGitCommonDir(gitDir string) string {
	if gitDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	target := strings.TrimSpace(string(raw))
	if target == "" {
		return gitDir
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(gitDir, target)
	}
	return filepath.Clean(target)
}

func (ww *workspaceWatcher) register(ws Workspace) watchedWorkspace {
	gitDir := resolveGitMetadataDir(ws.Directory)
	commonDir := resolveGitCommonDir(gitDir)
	meta := watchedWorkspace{id: ws.ID, dir: ws.Directory, gitDir: gitDir, gitCommonDir: commonDir}
	ww.registered[ws.ID] = meta
	ww.add(meta, meta.dir)
	if meta.gitDir != "" {
		ww.add(meta, meta.gitDir)
		refsDir := filepath.Join(meta.gitCommonDir, "refs", "heads")
		ww.add(meta, refsDir)
	}
	entries, _ := os.ReadDir(meta.dir)
	for _, entry := range entries {
		if len(ww.recent[ws.ID]) >= 48 {
			break
		}
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && !watchSkipDirs[entry.Name()] {
			ww.touch(meta, filepath.Join(meta.dir, entry.Name()))
		}
	}
	return meta
}

func (ww *workspaceWatcher) sync(projects []Project) {
	ww.mu.Lock()
	defer ww.mu.Unlock()
	if ww.closed {
		return
	}
	desired := map[string]Workspace{}
	for _, p := range projects {
		for _, ws := range p.Workspaces {
			if ws.ID != "" && ws.Directory != "" {
				desired[ws.ID] = ws
			}
		}
	}
	for id, meta := range ww.registered {
		if desired[id].Directory == meta.dir {
			continue
		}
		for dir, owners := range ww.byPath {
			if _, ok := owners[id]; ok {
				ww.remove(id, dir)
			}
		}
		if pending := ww.pending[id]; pending != nil {
			pending.timer.Stop()
			delete(ww.pending, id)
		}
		delete(ww.recent, id)
		delete(ww.registered, id)
		ww.state.treeCache.invalidateWorkspace(id)
	}
	for id, ws := range desired {
		if _, ok := ww.registered[id]; !ok {
			ww.register(ws)
		}
	}
}

func (ww *workspaceWatcher) touch(meta watchedWorkspace, dir string) {
	if !ww.add(meta, dir) {
		return
	}
	dirs := ww.recent[meta.id]
	if i := slices.Index(dirs, dir); i >= 0 {
		dirs = slices.Delete(dirs, i, i+1)
	}
	dirs = append(dirs, dir)
	if len(dirs) > workspaceViewedDirs {
		ww.remove(meta.id, dirs[0])
		dirs = slices.Delete(dirs, 0, 1)
	}
	ww.recent[meta.id] = dirs
}

// Called after a scoped tree/file read. Watch its ancestors too so a
// directory removed and recreated while open generates a fresh tree read.
func (ww *workspaceWatcher) observe(ws Workspace, path string) {
	if ww == nil || path == "." || path == "" || !validWorkspacePath(path) {
		return
	}
	ww.mu.Lock()
	defer ww.mu.Unlock()
	if ww.closed {
		return
	}
	meta, ok := ww.registered[ws.ID]
	if !ok {
		meta = ww.register(ws)
	}
	if meta.dir != ws.Directory {
		return
	}
	dir := meta.dir
	for _, part := range strings.Split(path, "/") {
		if watchSkipDirs[part] || part == ".git" {
			return
		}
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return
		}
		ww.touch(meta, dir)
	}
}

func (ww *workspaceWatcher) loop() {
	defer close(ww.done)
	for {
		select {
		case <-ww.updates:
			ww.state.mu.Lock()
			projects := ww.state.projectList()
			ww.state.mu.Unlock()
			ww.sync(projects)
		case ev, ok := <-ww.watcher.Events:
			if !ok {
				return
			}
			ww.handleEvent(ev)
		case err, ok := <-ww.watcher.Errors:
			if !ok {
				return
			}
			ww.handleError(err)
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
	owners := map[string]watchedWorkspace{}
	for id, meta := range ww.byPath[parent] {
		owners[id] = meta
	}
	for id, meta := range ww.byPath[name] {
		owners[id] = meta
	}
	if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
		if _, watched := ww.byPath[name]; watched {
			for id := range ww.byPath[name] {
				ww.recent[id] = slices.DeleteFunc(ww.recent[id], func(dir string) bool { return dir == name })
			}
			_ = ww.watcher.Remove(name)
			delete(ww.byPath, name)
		}
	}
	for _, meta := range owners {
		ww.schedule(meta, name)
	}
	ww.mu.Unlock()
}

func (ww *workspaceWatcher) schedule(meta watchedWorkspace, name string) {
	isGit := meta.gitDir != "" && (name == meta.gitDir || strings.HasPrefix(name, meta.gitDir+string(os.PathSeparator)))
	isCommonGit := !isGit && meta.gitCommonDir != "" && meta.gitCommonDir != meta.gitDir &&
		(name == meta.gitCommonDir || strings.HasPrefix(name, meta.gitCommonDir+string(os.PathSeparator)))
	// Ignore noisy git object/log writes; react to HEAD, index, refs, and working tree edits
	if isGit {
		rel, _ := filepath.Rel(meta.gitDir, name)
		if rel != "HEAD" && rel != "index" && !strings.HasPrefix(rel, "refs"+string(os.PathSeparator)) {
			return
		}
	} else if isCommonGit {
		rel, _ := filepath.Rel(meta.gitCommonDir, name)
		if !strings.HasPrefix(rel, "refs"+string(os.PathSeparator)) {
			return
		}
		isGit = true
	}

	p := ww.pendingFor(meta)
	if isGit {
		p.git = true
	} else {
		if p.paths != nil {
			rel, err := filepath.Rel(meta.dir, name)
			if err != nil || len(p.paths) >= 64 {
				p.paths = nil
			} else {
				p.paths[rel] = true
			}
		}
		p.files = true
		p.git = true
	}
}

// pendingFor returns the workspace's unreported change, created or with its
// flush pushed back by the debounce but never past the maximum wait.
// Callers hold ww.mu.
func (ww *workspaceWatcher) pendingFor(meta watchedWorkspace) *pendingWatchEmit {
	p, exists := ww.pending[meta.id]
	if !exists {
		wsCopy := meta
		p = &pendingWatchEmit{ws: wsCopy, paths: map[string]bool{}, first: time.Now()}
		target := p
		p.timer = time.AfterFunc(workspaceWatchDebounce, func() {
			ww.flush(wsCopy.id, target)
		})
		ww.pending[meta.id] = p
		return p
	}
	wait := min(workspaceWatchDebounce, time.Until(p.first.Add(workspaceWatchMaxWait)))
	p.timer.Reset(max(wait, 0))
	return p
}

// handleError refreshes every watched workspace in full after a watcher
// error. The usual one is an inotify queue overflow, which means events were
// lost and nobody knows which files changed.
func (ww *workspaceWatcher) handleError(err error) {
	log.Printf("workspace watcher: %v; refreshing every watched workspace", err)
	ww.mu.Lock()
	defer ww.mu.Unlock()
	if ww.closed {
		return
	}
	for _, meta := range ww.registered {
		p := ww.pendingFor(meta)
		p.files, p.git, p.paths = true, true, nil
	}
}

func (ww *workspaceWatcher) flush(wsID string, target *pendingWatchEmit) {
	ww.mu.Lock()
	p, ok := ww.pending[wsID]
	if !ok || p != target || ww.closed {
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
	var changedPaths []string
	if len(p.paths) > 0 {
		changedPaths = make([]string, 0, len(p.paths))
		for path := range p.paths {
			changedPaths = append(changedPaths, path)
		}
		slices.Sort(changedPaths)
		payload["paths"] = changedPaths
	}
	if p.files {
		ww.state.treeCache.invalidatePaths(wsID, changedPaths)
	}
	if branch != "" {
		payload["branch"] = branch
	}
	ww.state.mu.Lock()
	ww.state.emit("", "workspace-changed", payload)
	ww.state.mu.Unlock()
}
