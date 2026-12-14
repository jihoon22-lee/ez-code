package ade

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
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
// The sets are copied from State.projects whenever that changes. Their keys
// are cleaned paths: a row from an older registry may end with a slash, and
// Native names the same folder without it.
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
			if filepath.IsAbs(ws.Directory) {
				into[filepath.Clean(ws.Directory)] = true
			}
		}
	}
	t.mu.Lock()
	t.dirs, t.held = dirs, held
	t.mu.Unlock()
}

func (t *configTrust) allows(directory string) bool {
	if !filepath.IsAbs(directory) {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.dirs[filepath.Clean(directory)]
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

// covers reports whether directory is a workspace of a Project that has the
// answer, or lies below one. The nearest registered folder decides, as in
// holds.
func (t *configTrust) covers(directory string) bool {
	if !filepath.IsAbs(directory) {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for at := filepath.Clean(directory); ; at = filepath.Dir(at) {
		if t.dirs[at] {
			return true
		}
		if t.held[at] || at == filepath.Dir(at) {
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

// forgetLocations has a Provider drop every folder it has loaded that the
// Daemon would not ask it about: the folder of a Project that was left, or
// left and registered again without the answer. Native keeps a folder it has
// read until it is told to drop it, and a reload that names no location,
// which the Daemon sends after a skill change, runs the config of every
// folder Native holds: seen on 2.2.5, 2.4.3 and 2.5.1 with a Project that had
// been left. What was seen of a drop is that the folder leaves Native's list
// and a later reload does not run its config. Native's own start folder
// stays. The request names only folders Native listed as loaded. On
// those binaries one that names a folder Native does not hold is answered
// 204 and reads nothing, so two of these at once do no harm, and one whose
// folder is gone from the disk is answered 204 and leaves the list. Every
// folder is asked about even when one does not go; the caller holds its
// reload back on any error.
//
// Only a Provider ez-code manages is told: an external serve is the
// operator's, other clients may be working in those folders, and the Daemon
// sends it no reload.
func (s *State) forgetLocations(ctx context.Context, p *Provider) error {
	if p == nil || p.trust == nil || p.Management == "external" || !useProjectConfig(p.Config) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	loaded, err := p.call(ctx, http.MethodGet, "/api/debug/location", nil)
	if err != nil {
		return err
	}
	own := ""
	var kept []error
	for _, item := range rows(loaded) {
		dir := str(object(item)["directory"])
		if !filepath.IsAbs(dir) || p.trust.covers(dir) {
			continue
		}
		if own == "" {
			at, err := p.call(ctx, http.MethodGet, "/api/location", nil)
			if err != nil {
				return err
			}
			if own = str(object(at)["directory"]); !filepath.IsAbs(own) {
				return errors.New("native did not name its own location")
			}
		}
		if dir == own {
			continue
		}
		// The gate would refuse a request that names a folder without the
		// answer; this one is what takes the folder away from Native.
		query := url.Values{"location[directory]": {dir}}.Encode()
		if _, err := p.trusting().call(ctx, http.MethodDelete, "/api/debug/location?"+query, nil); err != nil {
			kept = append(kept, err)
		}
	}
	return errors.Join(kept...)
}

// forgetLeft is called, without State.mu, after a Project or a workspace
// left the registry: what a running Provider read of it goes with it. A
// Provider that could not be told is noted; a restart of it does the same.
// The folder has left the registry by then, so this runs to its end even
// when whoever asked for that is gone (each Provider has its own time).
func (s *State) forgetLeft(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	ids := make([]string, 0, len(s.providers))
	for id := range s.providers {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	slices.Sort(ids)
	for _, id := range ids {
		p := s.onlineProvider(id)
		if p == nil {
			continue
		}
		if err := s.forgetLocations(ctx, p); err != nil {
			s.note("warn", "provider.location", diagEvent{Provider: id,
				Message: "등록을 해제한 경로의 저장소 설정을 Provider에서 내리지 못했습니다. Provider를 다시 시작하면 내려갑니다."})
		}
	}
}

// projectsChanged is called with State.mu held after State.projects changed.
func (s *State) projectsChanged() {
	s.trust.follow(s.projects)
}
