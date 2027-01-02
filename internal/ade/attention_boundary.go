package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"ez-code/internal/shellpaths"
)

// What a request for a permission has to do with other Projects.
//
// First the request is read: which files and folders does it use (readScope)?
// For one of OpenCode that follows from what it names and from the call of the
// tool it is about, for one of another agent from what its adapter found in it
// (attentionReach). Then this is held against the registered Projects and what
// the user allowed (classifyAttention). The disk, Native and the app database
// are read for both, so neither is done under State.mu. The card, the check of
// an answer and the answers the Daemon gives by itself all go by the result.
//
// The other Projects a request uses and the user has not allowed are its
// targets. "access" lets it pass this once and remembers them for the Project
// (project_access.go). "unknown" does the same for commands whose folders nobody
// can tell. "session" and "project" are answers of pages from before v0.15.0 and
// keep their narrower meaning (boundary_grants.go, project_grants.go).
//
// ez-code raises such a question only in OpenCode and Claude Code. Codex, Pi,
// OMP and other agents ask when they see fit; then the card names the Projects,
// and what they do without a question nobody here knows.
const (
	decideAccess  = "access"
	decideUnknown = "unknown"
)

// BoundaryProject is another Project, as a request names it.
type BoundaryProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// attentionReach is what an adapter found in a request of its agent, under the
// key "reach". Nothing is read from that key in a request of OpenCode's.
type attentionReach struct {
	Directory string   `json:"directory,omitempty"` // of the session
	Commands  []string `json:"commands,omitempty"`
	// Starts are the folders that the agent says the commands start in, and Beside
	// is what else it gives them (startsIn).
	Starts []string `json:"starts,omitempty"`
	Beside []string `json:"beside,omitempty"`
	Paths  []string `json:"paths,omitempty"`
	// Texts can have the folder of a Project written in them. A tool whose input
	// nobody here can read has only these.
	Texts []string `json:"texts,omitempty"`
	// Unknown says that a command uses more than what is here, or that the agent
	// does not tell what it runs or where that starts.
	Unknown bool `json:"unknown,omitempty"`
	// PlaceOnly says that the agent asks about nothing but the place.
	PlaceOnly bool `json:"placeOnly,omitempty"`
	// Mode is the one the session was in when it asked. Decision says that the
	// user has to decide something more than whether a tool may be used, and
	// Person that the agent wants nobody but a person to answer.
	Mode     string `json:"mode,omitempty"`
	Decision bool   `json:"decision,omitempty"`
	Person   bool   `json:"person,omitempty"`
}

// readScope finds the files and folders a request uses.
func (p *Provider) readScope(ctx context.Context, req *AttentionRequest, data obj) {
	if !isAgentProtocol(p.Protocol) {
		if message := str(data["message"]); p.scopeHook != nil && (message == scopeAsked || message == scopeUnavailable) {
			req.scopeMessage = message
		}
		known, err := p.calledWith(ctx, req.toolCall())
		req.command = req.Title == "shell"
		place := req.Title == "external_directory"
		if req.command || place {
			req.Called = known.shown()
		}
		req.byCommand = req.command || place && slices.Contains([]string{"shell", "bash"}, known.tool)
		// Never seen in 2.2.5 to 2.6.7, but it is in their configuration.
		req.decision = req.Title == "doom_loop"
		req.mode, req.unread = known.agent, err != nil
		req.scopePaths = p.scopeOf(*req, known, object(data["metadata"]))
		return
	}
	var reach attentionReach
	raw, err := json.Marshal(data["reach"])
	if err == nil {
		err = json.Unmarshal(raw, &reach)
	}
	req.scopePaths = p.reachPaths(reach)
	req.scopePaths.uncertain = req.scopePaths.uncertain || err != nil
	req.command, req.placeOnly = len(reach.Commands) > 0, reach.PlaceOnly
	req.byCommand = req.command || reach.Unknown
	req.mode, req.decision, req.required = reach.Mode, reach.Decision, reach.Person
}

// scopeOf is what a request of OpenCode uses. Of a command it has the parts,
// without the "cd" between them. The whole one is in the call of the tool. about
// is the metadata.
func (p *Provider) scopeOf(req AttentionRequest, known calledTool, about obj) (paths scopePaths) {
	place := p.scopePlace()
	switch req.Title {
	case "read", "edit", "external_directory":
		return resolveScopePaths(place, req.Title, req.Resources)
	case "shell":
		place.Command, place.Workdir = known.command, known.workdir
		paths = resolveScopePaths(place, "shell", req.Resources)
		paths.uncertain = paths.uncertain || known.command == ""
	case "glob", "grep":
		// What it looks for in the files says nothing about them. A pattern for
		// their names can begin with a folder.
		folder := cmp.Or(str(about["path"]), known.path)
		// Without one it looks where the session is, if that is how it was called.
		paths.uncertain = folder == "" && (!known.read || known.cut)
		folder = inPlace(place, cmp.Or(folder, place.Dir))
		paths.add(folder)
		for _, pattern := range req.Resources {
			first := strings.IndexAny(pattern, "*?[{")
			if req.Title == "grep" || first < 0 {
				continue
			}
			if at := strings.LastIndexByte(pattern[:first], '/'); at >= 0 {
				paths.add(inPlace(shellpaths.Place{Dir: folder, Home: place.Home}, pattern[:at+1]))
			}
			paths.uncertain = paths.uncertain || strings.Contains(pattern[first:], "..")
		}
	case "subagent", "skill", "question", "todowrite":
		// What comes of it asks by itself.
	default:
		// The network, or a tool that nobody here knows: like that of another
		// agent it uses the folders that are written in what it is given.
		texts, whole := textsIn([]any{about, req.Resources})
		if _, told := about["input"]; !told && req.Title != "webfetch" && req.Title != "websearch" {
			texts, whole = slices.Concat(texts, known.texts), whole && known.read && !known.cut
		}
		paths.uncertain = !whole
		paths.given(place, nil, texts, nil)
	}
	return paths
}

func (req AttentionRequest) toolCall() toolCall { return toolCall{req.Native, req.Message, req.Call} }

// startsIn are the folders that the commands can start in, "" for the session's.
// When the agent names none that is there, any that stands beside them can be it.
func (reach attentionReach) startsIn(place shellpaths.Place) []string {
	if slices.ContainsFunc(reach.Starts, func(dir string) bool { return folderThere(inPlace(place, dir)) }) {
		return reach.Starts
	}
	return slices.Concat([]string{""}, reach.Starts, startsOf(place, nil, reach.Beside).folders[1:])
}

func (p *Provider) reachPaths(reach attentionReach) (out scopePaths) {
	const most = 8 // each takes time to read
	place := shellpaths.Place{Dir: reach.Directory, Home: p.toolHome()}
	starts := reach.startsIn(place)
	out.uncertain = reach.Unknown || len(starts) > most
	starts = starts[:min(most, len(starts))]
	for _, command := range reach.Commands {
		for _, start := range starts {
			place.Command, place.Workdir = command, start
			read := resolveScopePaths(place, "shell", []string{command})
			out.paths, out.texts, out.named = slices.Concat(out.paths, read.paths), slices.Concat(out.texts, read.texts), slices.Concat(out.named, read.named)
			out.uncertain, out.pattern = out.uncertain || read.uncertain, out.pattern || read.pattern
			out.expression = cmp.Or(out.expression, read.expression)
		}
	}
	var files []string
	for _, path := range reach.Paths {
		if !filepath.IsAbs(path) && strings.Contains(path, "://") {
			reach.Texts = append(reach.Texts, path)
		} else {
			files = append(files, path)
		}
	}
	out.given(place, files, reach.Texts, reach.Beside)
	return out
}

// asker is the session a request comes from. Its root has the consents that a
// page before v0.15.0 gave for a session. asks says that a session which started
// it is one to plan or to read (asksInMode), and lost that nobody can tell, since
// not all of those are known.
type asker struct {
	row        Session
	root       string
	asks, lost bool
}

// askers finds the sessions of the requests. A tool can start one that asks
// before the Daemon has its row; that is in list, the sessions of Native.
func (s *State) askers(p *Provider, requests []AttentionRequest, list []any) map[string]asker {
	listed := map[string]obj{}
	for _, v := range list {
		m := object(v)
		listed[str(m["id"])] = m
	}
	found := map[string]asker{}
	s.mu.Lock()
	defer s.mu.Unlock()
	find := func(id string) (Session, bool) {
		if row, ok := s.sessions[p.ID+"~"+id]; ok {
			return row, true
		}
		m := listed[id]
		if id == "" || m == nil {
			return Session{}, false
		}
		row := Session{Key: p.ID + "~" + id, Native: id, Provider: p.ID, StorageScope: p.storageScope, ParentNative: str(m["parentID"]), Agent: str(m["agent"])}
		if p.sessionDirectory(m) == p.workspace {
			row.Project, row.Workspace = p.projectID, p.workspaceID
		}
		row.ReadOnlyReview = s.reviews[archiveKey{p.projectID, p.workspaceID, row.storedKey()}] || object(m["metadata"])["ezCodeReadOnlyReview"] == true
		return row, true
	}
	for _, req := range requests {
		if _, seen := found[req.Native]; seen || req.Kind != "permission" {
			continue
		}
		row, ok := find(req.Native)
		if !ok || row.Project != p.projectID || row.Workspace != p.workspaceID {
			continue
		}
		at, asks := row, false
		for range sessionDepth {
			parent, ok := find(at.ParentNative)
			if !ok {
				break
			}
			// What a review starts reads for the review.
			row.ReadOnlyReview, at = row.ReadOnlyReview || parent.ReadOnlyReview, parent
			asks = asks || asksInMode(p.Protocol, parent.Agent)
		}
		found[req.Native] = asker{row, storedKey(row.StorageScope, at.Key), asks, at.ParentNative != ""}
	}
	return found
}

// sessionDepth is how many sessions above one that asks are looked at.
const sessionDepth = 16

// lateSessions adds to list the sessions that ask, and those that started them,
// if neither list nor a row has them. A subagent asks as soon as it begins, which
// can be after Native gave the list. Without its session nobody could tell what
// the request is about, and the user would be called for one that the Daemon
// answers.
func (s *State) lateSessions(ctx context.Context, p *Provider, requests []AttentionRequest, list []any) []any {
	above := map[string]string{} // the session that started it
	for _, v := range list {
		m := object(v)
		above[str(m["id"])] = str(m["parentID"])
	}
	list = slices.Clip(list)
	for _, req := range requests {
		id := req.Native
		for range sessionDepth + 1 {
			if req.Kind != "permission" || id == "" || id == globalSession {
				break
			}
			parent, known := above[id]
			if !known {
				s.mu.Lock()
				row, saved := s.sessions[p.ID+"~"+id]
				s.mu.Unlock()
				if parent = row.ParentNative; !saved {
					if v, err := p.call(ctx, http.MethodGet, p.sessionPath(id), nil); err == nil {
						m := object(p.unwrap(v))
						list, parent = append(list, m), str(m["parentID"])
					}
				}
				above[id] = parent
			}
			id = parent
		}
	}
	return list
}

// classifyAttention finds the targets of the requests and the answers that go
// with them, and gives the sessions that ask. Each request may go through it once.
func (s *State) classifyAttention(ctx context.Context, p *Provider, requests []AttentionRequest, list []any) map[string]asker {
	if s.projectScope == nil {
		return nil
	}
	askers := s.askers(p, requests, list)
	for i := range requests {
		if who, ok := askers[requests[i].Native]; ok && requests[i].Kind == "permission" {
			s.classifyRequest(ctx, p, who, &requests[i])
		}
	}
	return askers
}

// current changes with the registered Projects and with every consent.
func (st *projectScopeState) current() uint64 {
	if st == nil {
		return 0
	}
	return st.generation.Load()
}

// reclassifyAfter has the workspace read again when something was allowed or
// registered since generation. A request that was not in the inbox yet is not
// known to whoever changed that (accessChanged).
func (s *State) reclassifyAfter(p *Provider, requests []AttentionRequest, generation uint64) {
	if s.projectScope.current() == generation || !slices.ContainsFunc(requests, func(req AttentionRequest) bool { return req.Kind == "permission" }) {
		return
	}
	select {
	case p.refreshRequests <- p:
	default:
	}
}

func (s *State) classifyRequest(ctx context.Context, p *Provider, who asker, req *AttentionRequest) {
	st, project, native := s.projectScope, who.row.Project, !isAgentProtocol(p.Protocol)
	raised, precise := req.scopeMessage != "", p.hasScopeHook()
	// The two that ez-code has rules in, which let a consent hold there.
	ruled := native || p.Protocol == protocolClaude && (req.Title == "shell" || req.Title == "external_directory")
	remembers := !req.Unsure && req.replyTo == "" && !who.row.ReadOnlyReview
	action := req.Title
	if req.command {
		action = "shell"
	}
	var once []string
	if native {
		once = p.calls.get(req.toolCall()).once
	}
	targets, unknown := s.boundaryNeeds(ctx, who, action, req.scopePaths, once, precise || raised)
	around, inside := st.around(*req, project, native, targets)
	offers := slices.Contains(req.Decisions, "once")
	req.unread = req.unread || who.lost
	req.BoundaryTargets, req.left = boundaryProjects(targets), leftToUser(p, who, *req)
	// Nothing but the consent for such commands keeps the switch from answering.
	unclear := s.autoOn(project) && st.autoHold(project, *req, once) == holdUnknown
	earlier := func() []string {
		if !ruled || !remembers {
			return nil
		}
		return st.earlierAnswers(p, req, project, targets)
	}

	switch {
	case len(targets) > 0:
		req.Boundary, req.BoundaryProject = "project", scopeNames(targets)
		if raised && unknown {
			req.BoundaryUnknown, req.BoundaryExpression = true, req.scopePaths.expression
		}
		switch {
		case offers:
			// What an agent remembers by itself nobody here could take back.
			req.Decisions = slices.Concat([]string{"once"}, earlier(), []string{"reject"})
			if remembers {
				req.Decisions = slices.Insert(req.Decisions, 0, decideAccess)
			}
		case ruled:
			req.Decisions = []string{"reject"} // the others are answered as "once"
		}
	case raised && unknown || !raised && unclear:
		req.Boundary, req.BoundaryUnknown, req.BoundaryExpression = "project", true, req.scopePaths.expression
		// A page before v0.15.0 has only this to show.
		req.BoundaryReason = "대상 작업 경로를 하나로 확정할 수 없어 이번 요청만 확인합니다."
		if req.BoundaryExpression != "" {
			req.BoundaryReason = "‘" + req.BoundaryExpression + "’의 실제 경로를 확인할 수 없습니다. 명령에 ./README.md처럼 경로를 직접 쓰면 소속을 확인할 수 있습니다."
		}
		req.Decisions = []string{"once", "reject"}
		if remembers && (req.command || unclear) {
			req.Decisions = []string{decideUnknown, "once", "reject"}
		}
		if unclear && !req.scopePaths.uncertain {
			inside = st.holding(project, req.scopePaths, once)
		}
	case raised:
		// ez-code's own check asked, and what it was about is allowed by now. For
		// Native the call is allowed, so there is nothing to remember there.
		req.Decisions = []string{"once", "reject"}
		if req.scopeMessage == scopeUnavailable {
			req.Boundary, req.BoundaryReason = "project", "프로젝트 경계 검사에 연결하지 못해 이번 요청만 확인합니다."
		}
	case ruled && req.command && !precise:
		// The rules for commands go by their text alone, and so can what Native
		// would remember.
		if named := st.namedOnly(*req, project, who.root); len(named) > 0 {
			req.Boundary, req.BoundaryProject = "project", scopeNames(named)
			req.BoundaryReason = "명령에 ‘" + req.BoundaryProject + "’ 프로젝트의 폴더 이름이 들어 있어 확인합니다."
			if native {
				req.BoundaryReason = "기본 경계 검사는 명령에 적힌 글자만 봅니다. ‘" + req.BoundaryProject + "’ 프로젝트의 폴더 이름이 들어 있어 확인합니다."
				if p.Management != "external" && p.PluginPolicy == "disabled" && !p.BoundaryPlugin {
					req.BoundaryReason += " Provider 편집에서 ‘프로젝트 경계 검사만 켜기’를 선택하고 재시작하면 실제로 쓰는 폴더로 구분합니다."
				}
			}
			if req.Decisions = []string{"reject"}; offers {
				req.Decisions = slices.Concat([]string{"once"}, earlier(), []string{"reject"})
			}
		}
	case ruled && len(around) > 0:
		// Saved, it would open the folder of another Project in every session.
		if req.Decisions = []string{"reject"}; offers {
			req.Decisions = []string{"once", "reject"}
		}
	}
	if len(inside) > 0 {
		if len(targets) == 0 {
			req.Boundary, req.BoundaryProject = "project", scopeNames(inside)
		}
		req.BoundaryReason = "이 폴더 안에 ‘" + scopeNames(inside) + "’ 프로젝트가 있습니다."
		req.BoundaryInside = boundaryProjects(inside)
	}
}

// boundaryProjects are the Projects of registered folders, each of them once.
func boundaryProjects(owners []scopeOwner) (projects []BoundaryProject) {
	for _, owner := range owners {
		if project := (BoundaryProject{owner.id, owner.name}); !slices.Contains(projects, project) {
			projects = append(projects, project)
		}
	}
	return projects
}

// scopeNames are the names of Projects for one line.
func scopeNames(owners []scopeOwner) string {
	var names []string
	for _, owner := range owners {
		if !slices.Contains(names, owner.name) {
			names = append(names, owner.name)
		}
	}
	if len(names) > 3 {
		names = append(names[:3], fmt.Sprintf("외 %d개", len(names)-3))
	}
	return strings.Join(names, ", ")
}

// around are the other Projects that the folders open which a request asks for:
// those they lie in and those that lie in them. inside are the ones the user has
// not allowed, besides the targets. Of a command only what it names is known, and
// a tool of OpenCode's asks for the folders apart from its use.
func (st *projectScopeState) around(req AttentionRequest, project string, native bool, targets []scopeOwner) (around, inside []scopeOwner) {
	if req.command {
		return nil, nil
	}
	if native && req.Title != "external_directory" {
		return nil, slices.DeleteFunc(st.holding(project, req.scopePaths, nil), func(owner scopeOwner) bool {
			return slices.ContainsFunc(targets, func(target scopeOwner) bool { return target.id == owner.id })
		})
	}
	directories := slices.Clone(req.scopePaths.paths)
	if native {
		for _, pattern := range slices.Concat(req.Resources, req.SaveResources) {
			if pattern, here := onThisMachine(pattern); here {
				directories = append(directories, literalDirectory(pattern))
			}
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, directory := range directories {
		for _, owner := range st.reachedLocked(directory, project) {
			if slices.Contains(around, owner) {
				continue
			}
			around = append(around, owner)
			if !slices.ContainsFunc(targets, func(target scopeOwner) bool { return target.id == owner.id }) && !st.allowedLocked(project, owner.id, accessUse) {
				inside = append(inside, owner)
			}
		}
	}
	return around, inside
}

// reachedLocked are the other Projects with a registered folder at, above or
// below directory.
func (st *projectScopeState) reachedLocked(directory, project string) (owners []scopeOwner) {
	if owner, found := st.ownerOfLocked(directory); found && owner.id != project {
		owners = append(owners, owner)
	}
	for _, form := range slices.Sorted(maps.Keys(st.owners)) {
		if owner := st.owners[form]; owner.id != project && below(form, directory) && !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	return owners
}

// namedOnly are the other Projects whose rule for commands a command meets,
// since the name of a folder of theirs is in its text.
func (st *projectScopeState) namedOnly(req AttentionRequest, project, root string) (owners []scopeOwner) {
	granted := st.applied(root)
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, form := range st.commandFormsLocked(req.Resources, project) {
		owner := st.owners[form]
		if !st.allowedLocked(project, owner.id, accessUse) && !slices.Contains(granted, scopeGrant{"shell", shellGrantPattern(form)}) && !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	return owners
}

// earlierAnswers are the ones that pages before v0.15.0 offer besides, on the
// conditions they had. Those of the precise check need one certain target.
// The present page offers "session" too, where the basic check knows no more
// of a command than that a folder of another Project is named in it.
func (st *projectScopeState) earlierAnswers(p *Provider, req *AttentionRequest, project string, targets []scopeOwner) (answers []string) {
	if req.scopeMessage == "" {
		if p.hasScopeHook() || req.Title != "shell" && req.Title != "external_directory" {
			return nil
		}
		grants := st.grantsFor(*req, project)
		if len(grants) == 0 || slices.ContainsFunc(grants, func(g scopeGrant) bool { return !st.grantable(g, project) }) {
			return nil
		}
		return []string{"session"}
	}
	owners := st.scopeTargets(project, req.scopePaths)
	if req.scopeMessage != scopeAsked || !p.hasScopeHook() || req.scopePaths.uncertain || req.scopePaths.pattern || len(owners) != 1 || len(targets) != 1 ||
		owners[0].workspace == "" || !literalScopeDirectory(owners[0].directory) {
		return nil
	}
	req.BoundaryTarget = &projectGrantTarget{owners[0].id, owners[0].workspace, owners[0].directory, "files"}
	if req.command {
		req.BoundaryTarget.Action = "shell"
	}
	if st.grantable(req.sessionGrant(), project) {
		answers = append(answers, "session")
	}
	return append(answers, "project")
}

// covers reports whether an answer to what the user was shown is one to the
// request as it is now. What they allowed in the meantime it no longer needs.
func (req AttentionRequest) covers(now AttentionRequest, answer string) bool {
	req.BoundaryHeld = now.BoundaryHeld // about the Daemon, not about the request
	// Of the same call, if Native could be read, and of its session.
	req.Called, req.byCommand, req.unread, req.mode, req.left = now.Called, now.byCommand, now.unread, now.mode, now.left
	switch answer {
	case "reject":
		return req.digest == now.digest
	case "once", decideAccess, decideUnknown:
		for _, target := range now.BoundaryTargets {
			if !slices.Contains(req.BoundaryTargets, target) {
				return false
			}
		}
		if now.BoundaryUnknown && !req.BoundaryUnknown || now.Boundary != "" && now.BoundaryReason != req.BoundaryReason || !slices.Contains(now.Decisions, "once") {
			return false
		}
		// The rest has to be the same.
		req.Boundary, req.BoundaryProject, req.BoundaryReason = now.Boundary, now.BoundaryProject, now.BoundaryReason
		req.BoundaryTarget, req.BoundaryTargets, req.BoundaryInside = now.BoundaryTarget, now.BoundaryTargets, now.BoundaryInside
		req.BoundaryUnknown, req.BoundaryExpression, req.Decisions = now.BoundaryUnknown, now.BoundaryExpression, now.Decisions
		req.scopePaths = now.scopePaths
	case "session", "project":
	default:
		req.scopePaths = now.scopePaths // other files can match a pattern by now
	}
	return reflect.DeepEqual(req, now)
}

// rememberAnswer keeps what an answer allows from now on, after Native took it.
// shown is the request as the user saw it.
func (s *State) rememberAnswer(ctx context.Context, p *Provider, shown, req AttentionRequest, reply AttentionReply) error {
	err := error(nil)
	switch reply.Action {
	case "project":
		err = s.rememberProjectGrant(ctx, p, req, reply)
	case decideAccess:
		var targets []string
		for _, target := range shown.BoundaryTargets {
			targets = append(targets, target.ID)
		}
		err = s.allowAccess(ctx, p.projectID, accessUse, targets...)
	case decideUnknown:
		err = s.allowAccess(ctx, p.projectID, accessUnknown, "")
	}
	if err != nil {
		return errAccessUnsaved
	}
	return nil
}

// usesOnce are the Projects that a request may use when it is allowed once, and
// "" when its card says that nobody can tell if there are more.
func (req AttentionRequest) usesOnce() (once []string) {
	for _, target := range slices.Concat(req.BoundaryTargets, req.BoundaryInside) {
		once = append(once, target.ID)
	}
	if req.BoundaryUnknown {
		once = append(once, "")
	}
	return once
}
