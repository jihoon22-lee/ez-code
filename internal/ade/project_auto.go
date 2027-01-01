package ade

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
)

// "묻지 않고 진행": a Project whose agents the user lets go on without asking.
//
// An agent asks before it runs a command, changes a file, reaches the network or
// uses a tool of an MCP server. While the switch of its Project is on, the Daemon
// allows that once, in every session, subagent and scheduled run of the Project
// (attention_auto.go). So the agent CLI keeps nothing, and turning the switch off
// holds from the next request on. The user turns it on in the web, in answer to a
// question that says all this. Nothing an agent, a Surface, a repository or a
// Provider sends can do that.
//
// Some requests still go to the user (autoHold):
//
//   - questions, forms and what is a decision more than a permission: another
//     mode, a message to another chat, whether to go on after the same failure,
//     what an MCP server or an extension wants confirmed (attentionReach.Decision);
//   - all of a session that plans or only reads, and of what it started;
//   - what the agent, or a policy of it, wants a person to answer, what cannot be
//     shown as it is, and what the agent has no way to allow once;
//   - what uses another Project that the user has not allowed. With a consent
//     for that one nothing is asked there either: the switch of the Project that
//     asks counts, and not the one of the Project that is used;
//   - commands of which nobody can tell whether they do, until the user allowed
//     those (accessUnknown).

const (
	autoSwitch autoReason = "auto"
	// autoTurn: Codex keeps what it is allowed besides its sandbox until its
	// turn ends.
	autoTurn autoReason = "turn"
)

// autoHold is what keeps the switch of a Project from answering a request.
type autoHold string

const (
	holdNone    autoHold = ""
	holdUnknown autoHold = "unknown" // the consent for such commands would be enough
	holdUnread  autoHold = "unread"  // Native did not tell all of it this time
	holdUser    autoHold = "user"
)

// The words for the card of a request that the switch leaves to the user where
// the request itself does not say why.
const (
	leftByMode     = "계획하거나 읽기만 하는 세션의 요청은 ‘묻지 않고 진행’을 켜도 확인합니다."
	leftByPolicy   = "CLI가 사람의 답을 요구한 요청이라 ‘묻지 않고 진행’을 켜도 확인합니다."
	leftAsDecision = "권한이 아니라 직접 정할 일이라 ‘묻지 않고 진행’을 켜도 확인합니다."
	leftForChoice  = "이 CLI는 ‘이번만 허용’을 제공하지 않아 ‘묻지 않고 진행’을 켜도 확인합니다."
	leftUnclear    = "어느 프로젝트의 파일을 쓰는지 모두 알 수 없어 ‘묻지 않고 진행’을 켜도 확인합니다."
)

// leftToUser says why a request is not for the switch of any Project, or "".
func leftToUser(p *Provider, who asker, req AttentionRequest) string {
	switch {
	case req.decision:
		return leftAsDecision
	case req.required:
		return leftByPolicy
	case who.asks || who.row.ReadOnlyReview || asksInMode(p.Protocol, cmp.Or(req.mode, who.row.Agent)):
		return leftByMode
	case slices.Contains(req.Decisions, "always") && !slices.Contains(req.Decisions, "once"):
		return leftForChoice
	case req.scopePaths.elsewhere || req.scopePaths.uncertain && !req.byCommand && !req.unread:
		return leftUnclear
	}
	return ""
}

// autoOn reports whether the agents of a Project go on without asking.
func (s *State) autoOn(project string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projects[project].Auto
}

// asksInMode reports whether a session in mode is there to plan or to read. Its
// requests are asked about although its Project goes on without. The modes of an
// ACP agent have names of its own.
func asksInMode(protocol, mode string) bool {
	switch protocol {
	case protocolClaude:
		return mode == claudePlan
	case protocolCodex:
		return mode == codexPlan || mode == codexReadOnly
	case protocolOpenCodeV2:
		return mode == "plan"
	}
	name := strings.ToLower(mode[strings.LastIndexAny(mode, "#/:")+1:])
	return slices.Contains([]string{"plan", "read-only", "readonly", "read_only", "ask", "chat", "architect", "review"}, name)
}

func askingAgents(protocol string, agents []string) (asking []string) {
	for _, agent := range agents {
		if asksInMode(protocol, agent) {
			asking = append(asking, agent)
		}
	}
	return asking
}

// autoHold says whether the switch of a Project answers a request of its
// sessions, which went through classifyAttention. It does not ask whether the
// switch is on, so the question before that counts by it too. once is what the
// user allowed for the same call of a tool.
func (st *projectScopeState) autoHold(project string, req AttentionRequest, once []string) autoHold {
	switch {
	case req.Kind != "permission" || !slices.Contains(req.Decisions, "once") || req.left != "" || req.Unsure || req.replyTo != "" ||
		len(req.BoundaryTargets) > 0:
		return holdUser
	case req.unread:
		return holdUnread
	case !req.scopePaths.uncertain && len(st.holding(project, req.scopePaths, once)) == 0:
		return holdNone
	case !req.byCommand:
		return holdUser
	case slices.Contains(once, "") || st.allowed(project, "", accessUnknown):
		return holdNone
	}
	return holdUnknown
}

// holding are the Projects that lie in a folder which is used, unless the user
// allowed them. Whether a command goes that far down nobody can tell. A folder of
// a registered Workspace is one of its Project's, whatever lies in there, as it
// is for the boundary check. And only paths that are used count: "cut -d/" has
// the name of the folder of all folders in it.
func (st *projectScopeState) holding(project string, paths scopePaths, once []string) (owners []scopeOwner) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, path := range paths.paths {
		if _, registered := st.ownerOfLocked(path); registered {
			continue
		}
		for _, owner := range st.reachedLocked(path, project) {
			if !slices.Contains(owners, owner) && !slices.Contains(once, owner.id) && !st.allowedLocked(project, owner.id, accessUse) {
				owners = append(owners, owner)
			}
		}
	}
	return owners
}

// projectAutoView is what the question before the switch is turned on says, and
// the settings of the Project.
type projectAutoView struct {
	On bool `json:"on"`
	// Unknown is the consent for commands whose folders nobody can tell.
	Unknown bool `json:"unknown"`
	// Allowed are the Projects in which nothing is asked either.
	Allowed []BoundaryProject `json:"allowed"`
	// Waiting are the requests that are allowed with the switch, and
	// WaitingUnknown those that also need the consent for unknown folders.
	Waiting        int `json:"waiting"`
	WaitingUnknown int `json:"waitingUnknown"`
	// Silent are the Providers of the Project's sessions that ask when they see
	// fit. What they do without a question ez-code does not learn.
	Silent []autoSilent `json:"silent"`
}

type autoSilent struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
}

func (s *State) projectAutoRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/{project}/auto", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		view, ok := s.projectAutoLocked(r.PathValue("project"))
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, view)
	})
}

func (s *State) projectAutoLocked(id string) (projectAutoView, bool) {
	project, ok := s.projects[id]
	if !ok {
		return projectAutoView{}, false
	}
	st := s.projectScope
	view := projectAutoView{On: project.Auto, Unknown: st.allowed(id, "", accessUnknown), Allowed: []BoundaryProject{}, Silent: []autoSilent{}}
	for target := range st.usable(id) {
		if other, ok := s.projects[target]; ok {
			view.Allowed = append(view.Allowed, BoundaryProject{target, other.Name})
		}
	}
	slices.SortFunc(view.Allowed, func(a, b BoundaryProject) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	for _, item := range s.inbox {
		p := s.providers[item.Provider]
		if item.Project != id || item.Status != "pending" || p == nil || p.epoch != item.Epoch {
			continue
		}
		switch st.autoHold(id, item.AttentionRequest, p.calls.get(item.toolCall()).once) {
		case holdNone:
			view.Waiting++
		case holdUnknown:
			view.WaitingUnknown++
		}
	}
	used := map[string]bool{project.DefaultProvider: true}
	for _, row := range s.sessions {
		used[row.Provider] = used[row.Provider] || row.Project == id
	}
	for id, p := range s.providers {
		if used[id] && isAgentProtocol(p.Protocol) && p.Protocol != protocolClaude {
			view.Silent = append(view.Silent, autoSilent{cmp.Or(s.providerViewConfig(id, p).Name, p.Name, id), p.Protocol})
		}
	}
	slices.SortFunc(view.Silent, func(a, b autoSilent) int { return strings.Compare(a.Name, b.Name) })
	return view, true
}
