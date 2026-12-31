package ade

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"ez-code/internal/shellpaths"
)

const (
	scopeAsked       = "ez-code:project-scope-v2"
	scopeUnavailable = "ez-code:scope-unavailable"
)

// A hook belongs to one process AND one location. Plugin setup can succeed
// in one location and fail in another, and a reload can change the answer.
type workspaceHooks struct{ active sync.Map }

func (p *Provider) hasScopeHook() bool {
	if p.scopeHook == nil {
		return false
	}
	result, _ := p.scopeHook.active.Load(p.workspaceID)
	return result == true
}

func (p *Provider) verifyScopeHook(ctx context.Context) bool {
	if p.scopeHook == nil || p.workspaceID == "" {
		return false
	}
	// A newly opened location returns an empty inventory until even its
	// built-ins have loaded. A cold location can take several seconds.
	// Leave time in applyProjectScope for installing the fallback rules.
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for attempt := 0; ; attempt++ {
		raw, err := p.call(ctx, http.MethodGet, "/api/plugin?location%5Bdirectory%5D="+url.QueryEscape(p.workspace), nil)
		if err != nil {
			return false
		}
		plugins := rows(p.unwrap(raw))
		for _, v := range plugins {
			item := object(v)
			source := object(item["source"])
			if item["id"] != "ez-code-project-scope" || object(item["state"])["status"] != "active" || source["type"] != "local" {
				continue
			}
			path := str(source["path"])
			dir := filepath.Join(p.Profile, boundaryPluginDir)
			return path == dir || path == filepath.Join(dir, "boundary.mjs")
		}
		if len(plugins) > 0 {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond << min(attempt, 3)):
		}
	}
}

// A hook may add a question, never answer a permission requested by Native.
// The broker reads consent here on every access, including forking,
// subagents and queued turns. No session contains a permanent allow rule.
func (b *surfaceBroker) nativeProjectScope(w http.ResponseWriter, r *http.Request, p *Provider, _ string) {
	var in struct {
		Session   string   `json:"session"`
		Directory string   `json:"directory"`
		Action    string   `json:"action"`
		Resources []string `json:"resources"`
		// The call of the tool, and what it was given when it is a command.
		Message string `json:"message"`
		Call    string `json:"call"`
		Command string `json:"command"`
		Workdir string `json:"workdir"`
	}
	// A command is in it twice: in parts and as a whole.
	if !inputLimit(w, r, &in, 256<<10) {
		return
	}
	if !historyMessageID(in.Session) || len(in.Resources) == 0 || in.Directory == "" || p.scopeHook == nil {
		http.Error(w, "invalid scope request", http.StatusBadRequest)
		return
	}
	row, root, ok := b.scopeHookOwner(r.Context(), p, in.Session, in.Directory)
	if !ok {
		http.Error(w, "scope unavailable", http.StatusConflict)
		return
	}
	// OpenCode names the parts of a command, without the "cd" between them. The
	// plugin sends the whole one. An earlier file of it does not, and it keeps
	// the latest ones only.
	call := toolCall{in.Session, in.Message, in.Call}
	known := p.calls.get(call)
	if in.Action == "shell" && in.Command == "" {
		known = p.calledWith(r.Context(), call)
		in.Command, in.Workdir = known.command, known.workdir
	}
	paths := resolveScopePaths(shellpaths.Place{Dir: in.Directory, Home: p.toolHome(), Command: in.Command, Workdir: in.Workdir}, in.Action, in.Resources)
	if in.Action == "shell" && in.Command == "" {
		paths.uncertain = true
	}
	// External file tools already made a separate external_directory
	// request for absolute paths outside the location. Check relative and
	// nested paths here (including symlinks leading out of the location).
	if in.Action == "read" || in.Action == "edit" {
		paths = paths.internalFiles(in.Directory, in.Resources)
	}
	decision := "pass"
	if b.state.boundaryRequired(r.Context(), row, root, in.Action, paths, known.once) {
		decision = "ask"
		if in.Command != "" {
			p.calls.know(call, in.Command, in.Workdir)
		}
	}
	writeJSON(w, obj{"text": decision})
}

// Native may run a child's first tool before our session.created refresh
// has finished. Wait only for that registration, never borrow the parent
// session or infer the owner solely from a submitted path.
func (b *surfaceBroker) scopeHookOwner(ctx context.Context, p *Provider, id, directory string) (Session, string, bool) {
	s := b.state
	key := p.ID + "~" + id
	for attempt := 0; ; attempt++ {
		s.mu.Lock()
		owner, current, ok := b.ownerLocked(key)
		row, known := s.sessions[key]
		root := storedKey(row.StorageScope, s.rootSessionLocked(row))
		s.mu.Unlock()
		if known || attempt >= 8 {
			active, _ := p.scopeHook.active.Load(row.Workspace)
			return row, root, ok && current == p && active == true && directory == owner.Directory &&
				row.StorageScope == p.storageScope && !row.ReadOnlyReview
		}
		select {
		case <-ctx.Done():
			return Session{}, "", false
		case <-time.After(20 * time.Millisecond << min(attempt, 4)):
		}
	}
}

func (paths scopePaths) internalFiles(directory string, resources []string) scopePaths {
	for _, resource := range resources {
		if !filepath.IsAbs(resource) || resource == directory || below(resource, directory) ||
			filepath.Clean(resource) != resource || !slices.Contains(paths.paths, resource) {
			return paths
		}
	}
	paths.paths = nil
	return paths
}

// boundaryNeeds are the other Projects a request uses that nothing the user
// allowed covers, and whether nobody can tell if it uses more. once has what
// the user allowed for this one call of a tool, "" for folders nobody can tell.
// The question to the user and the answer to the hook both follow from it.
func (s *State) boundaryNeeds(ctx context.Context, row Session, root, action string, paths scopePaths, once []string) (targets []scopeOwner, unknown bool) {
	st := s.projectScope
	session := st.applied(root)
	st.mu.Lock()
	allowed := func(target, kind string) bool {
		return !row.ReadOnlyReview && st.allowedLocked(row.Project, target, kind)
	}
	uses := st.foreignUsesLocked(row.Project, paths)
	// The consent for what nobody can tell is one for commands.
	if paths.uncertain && !slices.Contains(once, "") && !(action == "shell" && allowed("", accessUnknown)) {
		for _, owner := range st.owners {
			unknown = unknown || owner.id != row.Project
		}
	}
	uses = slices.DeleteFunc(uses, func(use foreignUse) bool {
		return slices.Contains(once, use.owner.id) || allowed(use.owner.id, accessUse)
	})
	st.mu.Unlock()
	covered := map[scopeOwner]bool{}
	for _, use := range uses {
		if slices.Contains(targets, use.owner) || sessionCovers(session, action, use.owner, use.path) {
			continue
		}
		given, looked := covered[use.owner]
		if !looked {
			given = s.projectGrantCovers(ctx, row, use.owner, action)
			covered[use.owner] = given
		}
		if !given {
			targets = append(targets, use.owner)
		}
	}
	return targets, unknown
}

// boundaryRequired reports whether the user has to be asked before a tool is
// used. A consent that is taken back at the same time counts.
func (s *State) boundaryRequired(ctx context.Context, row Session, root, action string, paths scopePaths, once []string) bool {
	st := s.projectScope
	for range 3 {
		generation := st.generation.Load()
		targets, unknown := s.boundaryNeeds(ctx, row, root, action, paths, once)
		if st.generation.Load() == generation {
			return unknown || len(targets) > 0
		}
	}
	return true
}

func sessionCovers(grants []scopeGrant, action string, target scopeOwner, path string) bool {
	for _, g := range grants {
		dir, ok := g.folder()
		if !ok {
			continue
		}
		if action == "shell" {
			if (g.action == "shell" || g.action == hookShell) && dir == target.directory {
				return true
			}
		} else if (g.action == "external_directory" || g.action == hookFiles) && g.pattern == dir+"/*" &&
			(dir == target.directory || below(dir, target.directory)) && (dir == path || below(path, dir)) {
			return true
		}
	}
	return false
}

// This is the exact, user-visible scope of a proposed grant. It is included
// in the card version and recalculated from Native on reply.
type projectGrantTarget struct {
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Directory string `json:"directory"`
	Action    string `json:"action" ts:"'files' | 'shell'"`
}

func (req AttentionRequest) sessionGrant() scopeGrant {
	t := req.BoundaryTarget
	if t.Action == "shell" {
		return scopeGrant{hookShell, shellGrantPattern(t.Directory)}
	}
	dir := t.Directory
	// Keep a request for one subfolder as narrow as it was on the card.
	if req.Title == "external_directory" && len(req.scopePaths.paths) == 1 && below(req.scopePaths.paths[0], dir) {
		dir = req.scopePaths.paths[0]
	}
	return scopeGrant{hookFiles, dir + "/*"}
}

func (st *projectScopeState) classifyFor(req *AttentionRequest, p *Provider, project string) {
	if st == nil || req.Kind != "permission" {
		return
	}
	if !p.hasScopeHook() && req.scopeMessage == "" {
		st.classify(req, project)
		if req.Boundary == "project" && p.Protocol == protocolOpenCodeV2 {
			req.BoundaryReason = "이 작업 경로에서 정밀 경계 검사를 확인하지 못해 기본 규칙을 적용했습니다. 상위 폴더와 이름이 겹치는 경로도 포함될 수 있습니다."
			if p.PluginPolicy == "disabled" && !p.BoundaryPlugin {
				req.BoundaryReason = "기본 경계 검사에서는 상위 폴더도 포함될 수 있습니다. Provider 편집에서 ‘프로젝트 경계 검사만 켜기’를 선택하고 재시작하면 경로를 구분하고 허용을 기억할 수 있습니다."
			}
		}
		return
	}
	switch req.Title {
	case "read", "edit", "shell", "external_directory":
	default:
		return
	}
	owners := st.scopeTargets(project, req.scopePaths)
	if len(owners) == 0 && req.scopeMessage == "" && !req.scopePaths.uncertain {
		// Even if the requested path is local, never persist a Native
		// external_directory wildcard covering another project.
		if req.Title == "external_directory" {
			st.classify(req, project)
			if req.Boundary != "" {
				req.Decisions = slices.DeleteFunc(req.Decisions, func(d string) bool { return d == "session" })
			}
		}
		return
	}
	var names []string
	for _, owner := range owners {
		if !slices.Contains(names, owner.name) {
			names = append(names, owner.name)
		}
	}
	req.Boundary = "project"
	req.BoundaryProject = strings.Join(names, ", ")
	once := slices.Contains(req.Decisions, "once")
	req.Decisions = []string{"reject"}
	if !once {
		return
	}
	req.Decisions = []string{"once", "reject"}
	// Only a question raised by the active hook can offer new consent.
	// Otherwise the original Native policy would still ask on every use.
	if req.scopeMessage != scopeAsked || !p.hasScopeHook() || len(owners) != 1 || req.scopePaths.uncertain || req.scopePaths.pattern || req.Unsure || req.replyTo != "" {
		switch {
		case req.scopeMessage == scopeUnavailable:
			req.BoundaryReason = "프로젝트 경계 검사에 연결하지 못해 이번 요청만 확인합니다."
		case req.scopePaths.expression != "":
			req.BoundaryReason = "‘" + req.scopePaths.expression + "’의 실제 경로를 확인할 수 없습니다. 명령에 ./README.md처럼 경로를 직접 쓰면 소속을 확인할 수 있습니다."
		case req.scopePaths.pattern:
			req.BoundaryReason = "파일 목록은 바뀔 수 있어 이번 요청만 확인합니다. 경로를 직접 쓰면 허용 범위를 확인할 수 있습니다."
		case req.scopeMessage == "":
			req.BoundaryReason = "OpenCode에서도 승인을 요청했습니다. 이 요청은 프로젝트 허용으로 저장할 수 없습니다."
		default:
			req.BoundaryReason = "대상 작업 경로를 하나로 확정할 수 없어 이번 요청만 확인합니다."
		}
		return
	}
	owner := owners[0]
	if owner.workspace == "" || !literalScopeDirectory(owner.directory) {
		req.BoundaryReason = "작업 경로를 안전하게 저장할 수 없어 이번 요청만 확인합니다."
		return
	}
	action := "files"
	if req.Title == "shell" {
		action = "shell"
	}
	req.BoundaryTarget = &projectGrantTarget{owner.id, owner.workspace, owner.directory, action}
	req.Decisions = []string{"once"}
	if st.grantable(req.sessionGrant(), project) {
		req.Decisions = append(req.Decisions, "session")
	}
	req.Decisions = append(req.Decisions, "project", "reject")
}
