package ade

import (
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// configTrust is what the registry says about the repository config of each
// registered directory: the directories of the Projects the user accepted it
// for, and those of the Projects still without the answer.
//
// A Provider that reads project config (useProjectConfig) loads a
// directory's plugins, MCP commands and permission rules with the first
// request that names the directory: one scoped to it, or one that carries it
// as its location. The plugins and commands then run with the user's
// rights, and the rules can switch the approval prompt off. Registering a
// path is therefore not enough for such a Provider to be asked about it.
// Provider.request refuses, whoever asked (a browser, the refresh loop, a
// schedule, A2A):
//
//   - every request of a Provider scoped to a directory that is not accepted
//     (not registered, registered without the answer, or not copied yet), and
//   - every request that names, as its location, a directory at or below a
//     workspace of a Project without the answer. A location that is not
//     registered at all is not refused here: Native lists the locations it
//     has already loaded, its own start folder among them, and the Daemon
//     addresses those by name.
//
// A request that names only a session carries no folder to look at. The
// routes that send one for a session row ask withheld first, and
// scripts/config-trust-test.py sends every GET route of the Daemon for a
// session of an unanswered Project on each pinned binary.
//
// The sets are copied from State.projects whenever that changes.
type configTrust struct {
	mu   sync.RWMutex
	dirs map[string]bool
	held map[string]bool
}

// follow replaces the sets with the workspaces of the registered Projects.
func (t *configTrust) follow(projects map[string]Project) {
	if t == nil {
		return
	}
	dirs, held := map[string]bool{}, map[string]bool{}
	for _, project := range projects {
		into := held
		if project.ConfigTrusted {
			into = dirs
		}
		for _, ws := range project.Workspaces {
			into[ws.Directory] = true
		}
	}
	t.mu.Lock()
	t.dirs, t.held = dirs, held
	t.mu.Unlock()
}

func (t *configTrust) allows(directory string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.dirs[directory]
}

// holds reports whether directory is a workspace of a Project without the
// answer, or lies below one: OpenCode reads the config of the repository a
// directory belongs to. The nearest registered folder decides, so a trusted
// Project inside an unanswered one is not held.
func (t *configTrust) holds(directory string) bool {
	if !filepath.IsAbs(directory) {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for at := filepath.Clean(directory); ; at = filepath.Dir(at) {
		if t.dirs[at] {
			return false
		}
		if t.held[at] {
			return true
		}
		if at == filepath.Dir(at) {
			return false
		}
	}
}

// errConfigUntrusted is what a request scoped to an untrusted directory ends
// with, before anything is sent to Native (codeProjectUntrusted).
var errConfigUntrusted = errors.New("이 Project의 저장소 설정(OpenCode 플러그인, MCP 명령, 권한 규칙)을 아직 신뢰하지 않았습니다. Project 설정에서 신뢰한 뒤 사용하세요.")

// configUntrusted reports whether p is scoped to a directory that this
// Provider would read config from and that the user has not accepted.
// A Provider that was started without project config reads none, and one
// outside a Daemon (trust is nil) is not held to a registry. The folder a
// process was started in is not a scope to keep it out of: it read that
// folder when it started.
func (p *Provider) configUntrusted() bool {
	return p.trust != nil && p.workspace != "" && p.workspace != p.startDirectory && !p.trustSaid &&
		useProjectConfig(p.Config) && !p.trust.allows(p.workspace)
}

// withholds reports whether p would read the config of a directory that
// belongs to a Project without the answer, were it asked about it by name.
func (p *Provider) withholds(directory string) bool {
	return p.trust != nil && !p.trustSaid && useProjectConfig(p.Config) && p.trust.holds(directory)
}

// withheld answers the refusal for a route that would ask p about a session
// by its ID, when the session's workspace belongs to a Project without the
// answer. Such a request names no folder for Provider.request to see.
func withheld(w http.ResponseWriter, p *Provider, directory string) bool {
	if !p.withholds(directory) {
		return false
	}
	nativeError(w, errConfigUntrusted)
	return true
}

// refuses reports whether a request for path must not be sent: p is scoped
// to a directory that is not accepted, or the request names one of a Project
// without the answer as its location.
func (p *Provider) refuses(path string) bool {
	if p.configUntrusted() {
		return true
	}
	_, raw, found := strings.Cut(path, "?")
	if !found || p.trust == nil {
		return false
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		// Native would read it its own way.
		return useProjectConfig(p.Config) && !p.trustSaid
	}
	for _, name := range []string{"location[directory]", "directory"} {
		if slices.ContainsFunc(query[name], p.withholds) {
			return true
		}
	}
	return false
}

// trusting is p for a directory the user accepted in the request being
// served, before the directory is registered: an import reads the sessions
// it is about to register.
func (p *Provider) trusting() *Provider {
	scoped := *p
	scoped.trustSaid = true
	return &scoped
}

// projectsChanged is called with State.mu held after State.projects changed.
func (s *State) projectsChanged() {
	s.trust.follow(s.projects)
}
