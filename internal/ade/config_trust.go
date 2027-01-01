package ade

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// configTrust is what the registry says about the repository config of each
// registered directory: whether the user accepted it for the directory's
// Project.
//
// A Provider that reads project config (useProjectConfig) loads a
// directory's plugins, MCP commands and permission rules with the first
// request that names the directory: one scoped to it, or one that carries it
// as its location. It reads those of every folder above the directory as
// well, up to the root: past the Git root and past the home folder (seen on
// 2.2.5, 2.4.3 and 2.5.1). The plugins and commands then run with the user's
// rights, and the rules can switch the approval prompt off. Registering a
// path is therefore not enough for such a Provider to be asked about it.
// Provider.request refuses, whoever asked (a browser, the refresh loop, a
// schedule, A2A):
//
//   - every request of a Provider scoped to a directory that is not accepted
//     (not registered, registered without the answer, below or inside a
//     registered folder without it, or not copied yet), and
//   - every request that names, as its location, a directory at or below a
//     workspace of a Project without the answer, or one that left the
//     registry while the Daemon ran (errConfigLeft). A location that was
//     never registered is not refused here: the Daemon names none but
//     Native's own start folder (runtimeLocations).
//
// A folder above a registered one that is not registered itself is read
// too, and nobody was asked about it: registering a folder is the user's
// word about what is in it, and the Daemon cannot ask about what it does not
// know.
//
// A request that names only a session carries no folder, and Native reads
// the session's folder for some of them (the pending permissions of the
// session before 2.6.7, a prompt, a command, a compaction, a fork: seen on
// the binaries with a folder that had been dropped). Provider.request goes by
// the folder of the Daemon's row for the session. A session the Daemon has
// no row for is asked only what Native answers without reading its folder
// (sessionReads). The routes that send one for a session row also ask
// withheld first, so that they say why, and scripts/config-trust-test.py
// sends every route of the Daemon for a session of an unanswered Project on
// each pinned binary.
//
// A folder that leaves the registry is dropped from each Provider that read
// it (forgetLocations) once the requests about it that the gate let through
// before have their answer: every request is on record by the folders it
// names (fly) from before the gate looks at it.
//
// The folders are copied from State.projects whenever that changes, and the
// sessions from State.sessions wherever a row's workspace is set. Folder
// keys are cleaned paths: a row from an older registry may end with a
// slash, and Native names the same folder without it.
type configTrust struct {
	mu      sync.RWMutex
	folders map[string]trustFolder
	// During withdrawal, do not let the refresh loop reload locations
	// between the Native check and publication of the new registry row.
	withdrawing map[trustWithdrawal]bool
	// carriers are the Providers a trust that came over from before the
	// question covers (applyProjectConfigCarry).
	carriers map[string]bool
	// claude are the Providers that run Claude Code. They read other files
	// than the usual question names, so they go by an answer of their own.
	claude map[string]bool
	// workspaces maps a workspace ID to its folder, and sessions a session
	// key (provider~native) to its workspace ID.
	workspaces map[string]string
	sessions   map[string]string
	// left are the folders that left the registry while the Daemon ran and
	// were not registered again.
	left map[string]bool

	// flights counts the requests on their way to a Provider by Provider and
	// folder named (provider + "\x00" + folder), and landing is closed when
	// one of them lands.
	flightMu sync.Mutex
	flights  map[string]int
	landing  chan struct{}
}

// trustFolder is what the registry says of a registered folder's Project.
type trustFolder struct {
	project, name string
	answered      bool
	// carried: the answer came over from before the question, and covers
	// only the carriers.
	carried bool
	// claude is the answer about the files of Claude Code.
	claude bool
}

// accepts reports whether provider may read the folder's config.
func (t *configTrust) accepts(folder trustFolder, provider string) bool {
	if t.withdrawing[trustWithdrawal{folder.project, t.claude[provider]}] {
		return false
	}
	if t.claude[provider] {
		return folder.claude
	}
	return folder.answered && (!folder.carried || t.carriers[provider])
}

// guard has p ask t before each of its requests.
func (t *configTrust) guard(p *Provider) {
	if p.trust = t; t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.claude == nil {
		t.claude = map[string]bool{}
	}
	t.claude[p.ID] = p.Protocol == protocolClaude
}

// carry replaces the Providers a carried trust covers.
func (t *configTrust) carry(carriers map[string]bool) {
	t.mu.Lock()
	t.carriers = carriers
	t.mu.Unlock()
}

// carrier reports whether provider is one of them.
func (t *configTrust) carrier(provider string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.carriers[provider]
}

// narrow drops the carriers reading does not name and returns the rest.
// Before the first carry there are none to narrow: loaded is false.
func (t *configTrust) narrow(reading map[string]bool) (kept map[string]bool, loaded bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.carriers == nil {
		return nil, false
	}
	kept = map[string]bool{}
	for id := range t.carriers {
		if reading[id] {
			kept[id] = true
		}
	}
	t.carriers = kept
	return kept, true
}

// follow replaces the folders with the workspaces of the registered
// Projects.
func (t *configTrust) follow(projects map[string]Project) {
	if t == nil {
		return
	}
	folders, workspaces := map[string]trustFolder{}, map[string]string{}
	for _, project := range projects {
		for _, ws := range project.Workspaces {
			if filepath.IsAbs(ws.Directory) {
				folders[filepath.Clean(ws.Directory)] = trustFolder{project: project.ID, name: project.Name, answered: project.ConfigTrusted,
					carried: project.ConfigTrustCarried, claude: project.ConfigTrustClaude}
				workspaces[ws.ID] = filepath.Clean(ws.Directory)
			}
		}
	}
	t.mu.Lock()
	if t.left == nil {
		t.left = map[string]bool{}
	}
	for folder := range t.folders {
		if _, kept := folders[folder]; !kept {
			t.left[folder] = true
		}
	}
	for folder := range folders {
		delete(t.left, folder)
	}
	t.folders, t.workspaces = folders, workspaces
	t.mu.Unlock()
}

// leftAt reports whether directory is a folder that left the registry, or
// lies below one.
func (t *configTrust) leftAt(directory string) bool {
	if !filepath.IsAbs(directory) {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for at := filepath.Clean(directory); ; at = filepath.Dir(at) {
		if t.left[at] {
			return true
		}
		if at == filepath.Dir(at) {
			return false
		}
	}
}

// place records the workspace of the session of key, "" when the Daemon
// forgets the session. It is called with State.mu held wherever a row of
// State.sessions gets its workspace or goes.
func (t *configTrust) place(key, workspace string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if workspace == "" {
		delete(t.sessions, key)
		return
	}
	if t.sessions == nil {
		t.sessions = map[string]string{}
	}
	t.sessions[key] = workspace
}

// sessionFolder is the folder of the workspace of the session of key, ""
// when the Daemon has no row for it or its workspace is not registered.
func (t *configTrust) sessionFolder(key string) string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.workspaces[t.sessions[key]]
}

// look walks directory and every folder above it, as a Provider reads their
// config, for provider. nearest is the nearest registered one ("" when there
// is none), and held the nearest registered one whose config provider may
// not read ("" when there is none).
func (t *configTrust) look(provider, directory string) (nearest, held string) {
	if !filepath.IsAbs(directory) {
		return "", ""
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for at := filepath.Clean(directory); ; at = filepath.Dir(at) {
		if folder, ok := t.folders[at]; ok {
			if nearest == "" {
				nearest = at
			}
			if !t.accepts(folder, provider) {
				return nearest, at
			}
		}
		if at == filepath.Dir(at) {
			return nearest, ""
		}
	}
}

// allows reports whether directory is itself a registered folder whose
// config, and that of every registered folder above it, provider may read.
func (t *configTrust) allows(provider, directory string) bool {
	nearest, held := t.look(provider, directory)
	return nearest != "" && nearest == filepath.Clean(directory) && held == ""
}

// holds reports whether directory is a registered folder, or lies below one,
// whose config provider may not read: its own Project's or that of a
// registered folder above it.
func (t *configTrust) holds(provider, directory string) bool {
	_, held := t.look(provider, directory)
	return held != ""
}

// covers reports whether directory is a registered folder, or lies below
// one, and provider may read the config of every registered folder at or
// above it.
func (t *configTrust) covers(provider, directory string) bool {
	nearest, held := t.look(provider, directory)
	return nearest != "" && held == ""
}

// refusal is why provider may not be asked about directory, nil when it may:
// errConfigUntrusted for the directory's own Project, or a sentence that
// names the Project above it that waits for the answer.
func (t *configTrust) refusal(provider, directory string) error {
	nearest, held := t.look(provider, directory)
	if held == "" {
		if nearest == "" && t.leftAt(directory) {
			return errConfigLeft
		}
		return nil
	}
	t.mu.RLock()
	folder := t.folders[held]
	t.mu.RUnlock()
	switch {
	case held == nearest && folder.answered:
		return errConfigCarried
	case held == nearest:
		return errConfigUntrusted
	}
	name := folder.name
	return &configRefusal{above: true, sentence: "상위 폴더의 Project(" + name + ")가 저장소 설정(플러그인, MCP 명령, 권한 규칙)의 신뢰를 기다리고 있습니다. 에이전트는 상위 폴더의 설정도 함께 읽으므로 그 Project를 신뢰한 뒤 사용하세요."}
}

// errConfigUntrusted is what a request scoped to an untrusted directory ends
// with, before anything is sent to Native (codeProjectUntrusted). Every
// refusal of the gate is this error (errors.Is), some with a sentence of
// their own (configRefusal).
var errConfigUntrusted = errors.New("이 Project의 저장소 설정(플러그인, MCP 명령, 권한 규칙)을 아직 신뢰하지 않았습니다. Project 설정에서 신뢰한 뒤 사용하세요.")

// configRefusal is errConfigUntrusted with the sentence that says why.
type configRefusal struct {
	sentence string
	// above: the answer missing is that of a Project above the one asked
	// about, whose own answer is there.
	above bool
}

func (e *configRefusal) Error() string        { return e.sentence }
func (e *configRefusal) Is(target error) bool { return target == errConfigUntrusted }

// errConfigCarried refuses a Provider the Project's trust does not cover:
// the trust came over from before the question, and this Provider did not
// read the config then (applyProjectConfigCarry).
var errConfigCarried = &configRefusal{sentence: "이 Project의 저장소 설정(플러그인, MCP 명령, 권한 규칙)은 이전 버전에서 신뢰한 것으로 이어졌지만, 이 Provider는 아직 그 설정을 읽은 적이 없습니다. Project 설정에서 신뢰를 확인한 뒤 사용하세요."}

// errConfigLeft refuses a folder that left the registry, and those below it,
// until it is registered again: a request about it was looked up before it
// left, and Native would read the folder again for it after the drop.
var errConfigLeft = &configRefusal{sentence: "등록을 해제한 경로라 Provider에 요청하지 않았습니다. 프로젝트 목록을 새로고침한 뒤 다시 시도하세요."}

// trustSentence is what a route answers for a refusal of the gate.
func trustSentence(err error) string {
	var refusal *configRefusal
	if errors.As(err, &refusal) {
		return refusal.sentence
	}
	return errConfigUntrusted.Error()
}

// heldAbove reports whether err refuses a folder whose own Project has the
// answer because a Project above it does not. The Provider may have read
// and run what is there before that Project was registered.
func heldAbove(err error) bool {
	var refusal *configRefusal
	return errors.As(err, &refusal) && refusal.above
}

// configUntrusted reports whether p is scoped to a directory that this
// Provider would read config from and that the user has not accepted.
// A Provider that was started without project config reads none, and one
// outside a Daemon (trust is nil) is not held to a registry. The folder a
// process was started in is not a scope to keep it out of: it read that
// folder when it started.
func (p *Provider) configUntrusted() bool {
	return p.untrusted() != nil
}

// untrusted is the refusal of every request of p for its scope, nil when
// there is none (see configUntrusted).
func (p *Provider) untrusted() error {
	if p.trust == nil || p.workspace == "" || p.workspace == p.startDirectory || p.trustSaid || !useProjectConfig(p.Config) {
		return nil
	}
	if p.trust.allows(p.ID, p.workspace) {
		return nil
	}
	if err := p.trust.refusal(p.ID, p.workspace); err != nil {
		return p.worded(err)
	}
	// Not registered, or not copied yet.
	return p.worded(errConfigUntrusted)
}

// worded has a refusal name what p would read. Claude Code takes hooks, the
// permission mode, allow rules and MCP servers from .claude/settings.json,
// .claude/settings.local.json and .mcp.json, and starts the hooks and servers
// before the first message. Its agents and skills bring modes, rules and hooks
// of their own.
func (p *Provider) worded(err error) error {
	if err == nil || p.Protocol != protocolClaude {
		return err
	}
	if err == error(errConfigCarried) {
		err = errConfigUntrusted // the answer that is there is about other files
	}
	words := strings.NewReplacer("플러그인, MCP 명령, 권한 규칙", claudeRepository, "에이전트는", "Claude Code는")
	return &configRefusal{above: heldAbove(err), sentence: words.Replace(trustSentence(err))}
}

// claudeRepository is what a repository can bring for Claude Code.
const claudeRepository = "Claude Code Hook, MCP 서버, 권한 모드, 허용 규칙, 에이전트, 스킬"

// withholds reports whether p would read the config of a directory that
// belongs to a Project without the answer, or lies below the folder of one,
// were it asked about it by name.
func (p *Provider) withholds(directory string) bool {
	return p.withholding(directory) != nil
}

// withholding is the refusal of a request of p that names directory, nil
// when there is none (see withholds).
func (p *Provider) withholding(directory string) error {
	if p.trust == nil || p.trustSaid || !useProjectConfig(p.Config) {
		return nil
	}
	return p.worded(p.trust.refusal(p.ID, directory))
}

// withheld answers the refusal for a route that would ask p about a session
// by its ID, when the session's workspace belongs to a Project without the
// answer. Such a request names no folder for Provider.request to see.
func withheld(w http.ResponseWriter, p *Provider, directory string) bool {
	err := p.withholding(directory)
	if err == nil {
		return false
	}
	nativeError(w, err)
	return true
}

// refusal is why a request must not be sent, nil when it may: p is scoped
// to a directory that is not accepted, the request names one of a Project
// without the answer as its location (in the query or in the body), or it
// names a session in one, or a session the Daemon does not know for
// something Native reads the session's folder for.
func (p *Provider) refusal(method, path string, body []byte) error {
	if err := p.untrusted(); err != nil {
		return err
	}
	if p.trust == nil || !useProjectConfig(p.Config) {
		return nil
	}
	endpoint, raw, _ := strings.Cut(path, "?")
	session, shape := sessionNamed(endpoint)
	if p.trustSaid {
		// The answer in the request is about the folder it names: a session
		// the Daemon has no row for goes by the rule for such sessions.
		if session != "" && p.trust.sessionFolder(p.ID+"~"+session) == "" && !sessionReads[method+" "+shape] {
			return errSessionUnknown
		}
		return nil
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		// Native would read it its own way.
		return errConfigUntrusted
	}
	named := slices.Concat(query["location[directory]"], query["directory"], bodyFolders(body))
	for _, directory := range named {
		if err := p.withholding(directory); err != nil {
			return err
		}
	}
	if session == "" {
		return nil
	}
	if session == globalSession && query.Get("location[directory]") != "" {
		// "global" is every folder's, and the request says which one it
		// means: that one was looked at above (attention_global.go).
		return nil
	}
	if directory := p.trust.sessionFolder(p.ID + "~" + session); directory != "" {
		return p.withholding(directory)
	}
	if !sessionReads[method+" "+shape] {
		return errSessionUnknown
	}
	return nil
}

// errSessionUnknown refuses a request that would have Native read the
// folder of a session the Daemon has no row for.
var errSessionUnknown = &configRefusal{sentence: "Daemon이 알지 못하는 세션이라 Provider에 요청하지 않았습니다. 세션 목록을 새로고침한 뒤 다시 시도하세요."}

// sessionReads are the requests of the Native contract about a session that
// Native answers from its own store: a folder that had been dropped stayed
// dropped through each of them, its plugins did not run, and its MCP commands
// were not started (scripts/config-trust-test.py asks each on the pinned
// binaries). Any other request about a session the Daemon has no row for is
// refused.
var sessionReads = map[string]bool{
	"GET /api/session/{id}":                            true,
	"PATCH /api/session/{id}":                          true,
	"DELETE /api/session/{id}":                         true,
	"GET /api/session/{id}/message":                    true,
	"GET /api/session/{id}/message/{message}":          true,
	"GET /api/session/{id}/inbox":                      true,
	"GET /api/session/{id}/context":                    true,
	"POST /api/session/{id}/interrupt":                 true,
	"GET /api/experimental/session/{id}/context/usage": true,
}

// sessionNamed returns the session an endpoint is about and the endpoint
// with the session as {id} and one message of it as {message}; "" for one
// about none (a list, the active sessions, an import).
func sessionNamed(endpoint string) (session, shape string) {
	for _, prefix := range []string{"/api/session/", "/api/experimental/session/"} {
		rest, found := strings.CutPrefix(endpoint, prefix)
		if !found {
			continue
		}
		id, tail, _ := strings.Cut(rest, "/")
		if unescaped, err := url.PathUnescape(id); err == nil {
			id = unescaped
		}
		switch id {
		case "", "active", "import", "stats":
			return "", ""
		}
		if tail != "" {
			tail = "/" + tail
		}
		if message, one := strings.CutPrefix(tail, "/message/"); one && message != "" && !strings.Contains(message, "/") {
			tail = "/message/{message}"
		}
		return id, prefix + "{id}" + tail
	}
	return "", ""
}

// bodyFolders lists the folders a JSON request body names: its location,
// the folder it moves a session to or makes a worktree in, the working
// folder of a shell.
func bodyFolders(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var named struct {
		Location struct {
			Directory string `json:"directory"`
		} `json:"location"`
		Directory string `json:"directory"`
		Cwd       string `json:"cwd"`
	}
	if json.Unmarshal(body, &named) != nil {
		return nil
	}
	var folders []string
	for _, folder := range []string{named.Location.Directory, named.Directory, named.Cwd} {
		if folder != "" {
			folders = append(folders, folder)
		}
	}
	return folders
}

// trusting is p for a directory the user accepted in the request being
// served, before the directory is registered: an import reads the sessions
// it is about to register. A session the Daemon has no row for still goes by
// sessionReads.
func (p *Provider) trusting() *Provider {
	scoped := *p
	scoped.trustSaid = true
	return &scoped
}

// keepsFolders reports that p is not told to drop a folder: an external serve
// is the operator's. The processes of Claude Code are ez-code's own even when
// they work in the user's profile.
func (p *Provider) keepsFolders() bool {
	return p.Management == "external" && p.Protocol != protocolClaude
}

// flight is a request on its way to Native, on record by the folders it
// names until it lands; nil for one that names none or of a Provider whose
// folders are not dropped (forgetLocations).
type flight struct {
	trust *configTrust
	keys  []string
	once  sync.Once
}

// fly puts a request of p on record, before the gate looks at it
// (Provider.request): the folders of its scope, of its query and body, and
// of the Daemon's row for a session it names.
func (p *Provider) fly(path string, body []byte) *flight {
	if p.trust == nil || p.keepsFolders() || !useProjectConfig(p.Config) {
		return nil
	}
	folders := bodyFolders(body)
	// Native's own start folder is never dropped: what a Provider started
	// in a folder of its own keeps open there, such as its event stream,
	// holds back no drop.
	if p.workspace != "" && p.workspace != p.startDirectory {
		folders = append(folders, p.workspace)
	}
	endpoint, raw, _ := strings.Cut(path, "?")
	if query, err := url.ParseQuery(raw); err == nil {
		folders = slices.Concat(folders, query["location[directory]"], query["directory"])
	}
	if session, _ := sessionNamed(endpoint); session != "" {
		if folder := p.trust.sessionFolder(p.ID + "~" + session); folder != "" {
			folders = append(folders, folder)
		}
	}
	var keys []string
	for _, folder := range folders {
		if filepath.IsAbs(folder) {
			keys = append(keys, p.ID+"\x00"+filepath.Clean(folder))
		}
	}
	if len(keys) == 0 {
		return nil
	}
	t := p.trust
	t.flightMu.Lock()
	if t.flights == nil {
		t.flights = map[string]int{}
	}
	for _, key := range keys {
		t.flights[key]++
	}
	t.flightMu.Unlock()
	return &flight{trust: t, keys: keys}
}

// land takes the request off the record.
func (f *flight) land() {
	if f == nil {
		return
	}
	f.once.Do(func() {
		t := f.trust
		t.flightMu.Lock()
		defer t.flightMu.Unlock()
		for _, key := range f.keys {
			if t.flights[key]--; t.flights[key] <= 0 {
				delete(t.flights, key)
			}
		}
		if t.landing != nil {
			close(t.landing)
			t.landing = nil
		}
	})
}

// landWith has f land when the answer is closed or ctx ends, whichever comes
// first.
func (f *flight) landWith(ctx context.Context, answer io.ReadCloser) io.ReadCloser {
	if f == nil {
		return answer
	}
	return &landingAnswer{ReadCloser: answer, flight: f, stop: context.AfterFunc(ctx, f.land)}
}

type landingAnswer struct {
	io.ReadCloser
	flight *flight
	stop   func() bool
}

func (a *landingAnswer) Close() error {
	err := a.ReadCloser.Close()
	a.stop()
	a.flight.land()
	return err
}

// landed waits until no request of provider is on its way about a folder
// dropped reports, or ctx ends.
func (t *configTrust) landed(ctx context.Context, provider string, dropped func(folder string) bool) error {
	for {
		t.flightMu.Lock()
		var folders []string
		for key := range t.flights {
			if id, folder, _ := strings.Cut(key, "\x00"); id == provider {
				folders = append(folders, folder)
			}
		}
		if t.landing == nil {
			t.landing = make(chan struct{})
		}
		landing := t.landing
		t.flightMu.Unlock()
		if !slices.ContainsFunc(folders, dropped) {
			return nil
		}
		select {
		case <-landing:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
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
	if p == nil || p.trust == nil || p.keepsFolders() || !useProjectConfig(p.Config) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// The requests the gate let through while a folder was registered have
	// their answer first: Native reads the folder again for one on its way.
	if err := p.trust.landed(ctx, p.ID, func(folder string) bool { return !p.trust.covers(p.ID, folder) }); err != nil {
		return err
	}
	loaded, err := p.call(ctx, http.MethodGet, "/api/debug/location", nil)
	if err != nil {
		return err
	}
	own := ""
	var kept []error
	for _, item := range rows(loaded) {
		dir := str(object(item)["directory"])
		if !filepath.IsAbs(dir) || p.trust.covers(p.ID, dir) {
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

// betweenCarrierSteps is set by the package's tests, which hold one change
// of the carriers between its two steps.
var betweenCarrierSteps func()

// keepCarriers keeps the Providers a carried trust covers in step with the
// Provider configs: the ones of configs that read project config, of those
// the registry took (applyProjectConfigCarry). It is called without State.mu
// when the Daemon starts and, under providerFileMu, whenever providers.json
// is written, so the changes apply in the order the file had them.
//
// The first call takes the set the registry records, none when the registry
// cannot say. Every later one narrows the set in memory and then has the
// registry drop what memory no longer holds, both under carryMu: the set
// never widens, and a narrowing the registry failed to record is recorded
// with the next change.
func (s *State) keepCarriers(configs []Config) error {
	reading := map[string]bool{}
	for _, cfg := range configs {
		if cfg.ID != "" && useProjectConfig(cfg) {
			reading[cfg.ID] = true
		}
	}
	s.carryMu.Lock()
	defer s.carryMu.Unlock()
	kept, loaded := s.trust.narrow(reading)
	if betweenCarrierSteps != nil {
		betweenCarrierSteps()
	}
	carriers, err := s.registry.keepProjectConfigCarriers(func(id string) bool {
		if loaded {
			return kept[id]
		}
		return reading[id]
	})
	if !loaded {
		if err != nil {
			carriers = map[string]bool{}
		}
		s.trust.carry(carriers)
	}
	return err
}

// keepCarriersNoting is keepCarriers for the Daemon, which notes what the
// registry could not record.
func (s *State) keepCarriersNoting(configs []Config) {
	if s.registry == nil {
		return
	}
	if err := s.keepCarriers(configs); err != nil {
		s.note("warn", "provider.trust", diagEvent{Message: "Provider의 저장소 설정 신뢰 범위를 저장하지 못했습니다."})
	}
}

// projectsChanged is called with State.mu held after State.projects changed.
func (s *State) projectsChanged() {
	s.trust.follow(s.projects)
	s.projectScopeChangedLocked()
}
