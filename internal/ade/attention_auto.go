package ade

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Answers the Daemon gives in place of the user.
//
// The user answers what an agent asks (AGENTS.md). In a Project whose agents they
// let go on without asking, the Daemon answers as long as they do
// (project_auto.go). In the others there is one kind of question they have
// answered before: may this Project use that one? A request that asks nothing
// else, about Projects they allowed or the session's own, is answered as well.
//
// The answer is "once". So Native keeps nothing, and taking the consent back or
// turning the switch off holds from the next request on. What asks nothing else:
//
//   - a question of ez-code's own check, once nothing is left of it: several can
//     wait while the user allows the Project in one of them;
//   - external_directory, for registered folders, unless a rule denies it. When
//     the user has OpenCode ask about every folder outside of the session's, the
//     consent is their answer to that;
//   - a command that ez-code's rule asks about because of a name in its text,
//     when the rules of all others allow it;
//   - the same three of Claude Code, which tells what it asks about
//     (claudeProcess.placeOnly).
//
// OpenCode does not tell. The rules are read again for it, and with a plugin that
// could have asked as well the user decides.
//
// It happens before a request is counted, shown or announced (refreshScope), so
// that nobody is called for nothing. What goes wrong leaves an ordinary request.
// When something was in the way only for now, the next look at the workspace tries
// again (pollScopes), unless the user has answered by then. The use of the tool
// gets a mark, which goes with its session.

// autoReason is why the user was not asked, as the mark says.
type autoReason string

const autoAccess autoReason = "access"

// autoReadTime is for all that is read to answer one request, on a computer that
// has other work as well. Until it is over the request is not shown.
const autoReadTime = 10 * time.Second

// judgedRequest is one that the user has to answer. It is looked at again when
// what the user allowed or registered has changed, which generation counts.
type judgedRequest struct {
	generation uint64
	held       string
}

const heldByPlugins = "허락한 프로젝트만 쓰지만, 다른 플러그인이 물었을 수도 있어 대신 답하지 않았습니다."

// errUnread: nobody can tell yet what one request is about.
var errUnread = errors.New("the call of the tool could not be read")

// answerForUser answers those of the requests of a refresh that the user need
// not see, and returns the others. They went through classifyAttention after
// generation was read. The caller holds lock.
func (s *State) answerForUser(ctx context.Context, p *Provider, lock *scopeRefresh, requests []AttentionRequest, askers map[string]asker, list []any, generation uint64) (open []AttentionRequest) {
	judged, answered, blocked := map[attentionKey]judgedRequest{}, false, false
	for i := range requests {
		req := &requests[i]
		who, known := askers[req.Native]
		if !known {
			open = append(open, *req)
			continue
		}
		key := attentionKey{who.row.Key, req.Kind, req.ID}
		s.mu.Lock()
		delivery := s.deliveries[key]
		s.mu.Unlock()
		if delivery == "accepted" { // and Native still lists it
			continue
		}
		before, seen := lock.judged[key]
		if !seen || before.generation != generation {
			status, held := "", ""
			switch {
			case delivery != "":
				status = "judged" // it has an answer of the user's, or one that may have arrived
			case !blocked:
				status, held = s.answerOnce(ctx, p, who, key, *req, list, generation)
			}
			switch status {
			case "accepted", "expired":
				answered = true
				continue
			case "unread": // the others can be
				open = append(open, *req)
				continue
			case "", "pending": // not now, and the others would only wait for the same
				blocked = true
				open = append(open, *req)
				continue
			case "judged":
			default:
				blocked = true
			}
			before = judgedRequest{generation, held}
		}
		judged[key], req.BoundaryHeld = before, before.held
		open = append(open, *req)
	}
	lock.judged = judged
	if answered {
		// The run goes on, and can have asked something else.
		select {
		case p.refreshRequests <- p:
		default:
		}
	}
	return open
}

// answerOnce answers a request that the user need not see. It sends the answer
// the way one of the user is sent, and marks the use of the tool. The status is
// that of dispatchAttention, "judged" when the user has to answer, "unread" when
// Native did not tell what this one is about, or "" when nobody can tell or
// nothing can be sent now. held is for the card, if there is something to say.
func (s *State) answerOnce(ctx context.Context, p *Provider, who asker, key attentionKey, req AttentionRequest, list []any, generation uint64) (status, held string) {
	readCtx, cancel := context.WithTimeout(ctx, autoReadTime)
	defer cancel()
	reason, held, err := s.autoReason(readCtx, p, who, req)
	if errors.Is(err, errUnread) {
		return "unread", ""
	} else if err != nil {
		return "", ""
	}
	if reason == "" {
		return "judged", held
	}
	leave, err := s.admission.enterForRun(ctx)
	if err != nil {
		return "", ""
	}
	defer leave()
	// Whoever unregisters the Project has its lock and waits for this refresh,
	// so none of these is waited for.
	lock := s.projectLock(who.row.Project)
	if lock == nil || !lock.TryRLock() {
		return "", ""
	}
	defer lock.RUnlock()
	current, release, refusal := s.admitProvider(p.ID)
	if refusal != nil {
		return "", ""
	}
	defer release()

	s.mu.Lock()
	_, registered := s.projects[who.row.Project].workspace(who.row.Workspace)
	switch {
	case !registered || current.epoch != p.epoch || s.deliveries[key] != "" || !s.importAllows(p.workspaceID, p.ID, req.Native):
		status = "judged" // the user was faster, or it is no longer here to be answered
	case s.projectScope.current() == generation:
		status, s.deliveries[key] = "sending", "sending"
	}
	s.mu.Unlock()
	if status != "sending" {
		return status, ""
	}

	status, _ = s.dispatchAttention(ctx, readCtx, p, key, req, AttentionReply{Action: "once"}, &standIn{list, generation, reason})
	if status == "accepted" {
		s.markAnswered(ctx, who.row, req, reason)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch status {
	case "accepted", "expired":
		s.deliveries[key] = "accepted"
		if s.inbox[key] != nil { // it waited for the user until now
			delete(s.inbox, key)
			s.emit("", "attention", obj{"session": key.Session})
		}
	case "uncertain":
		s.deliveries[key] = status
	default:
		delete(s.deliveries, key)
	}
	return status, ""
}

// autoReason says why the user need not see a request, or "" when they have to.
// held is for the card then, if there is something to say. With an error nobody
// can tell yet.
func (s *State) autoReason(ctx context.Context, p *Provider, who asker, req AttentionRequest) (reason autoReason, held string, err error) {
	st, project := s.projectScope, who.row.Project
	if st == nil || req.Kind != "permission" || len(req.BoundaryTargets) > 0 {
		return "", "", nil
	}
	if s.autoOn(project) {
		switch st.autoHold(project, req, p.calls.get(req.toolCall()).once) {
		case holdNone:
			if req.OnceScope == "turn" {
				return autoTurn, "", nil
			}
			return autoSwitch, "", nil
		case holdUnread:
			return "", "", errUnread
		}
		held = req.left
	}
	if !slices.Contains(req.Decisions, "once") || req.required || req.Unsure || req.replyTo != "" || who.row.ReadOnlyReview || req.BoundaryUnknown {
		return "", held, nil
	}
	if isAgentProtocol(p.Protocol) {
		if req.placeOnly && st.within(project, req.scopePaths, req.command) {
			return autoAccess, "", nil
		}
		return "", held, nil
	}
	raised, place := req.scopeMessage != "", req.Title == "external_directory"
	switch {
	case raised:
	case place && st.within(project, req.scopePaths, false):
	case req.command && !p.hasScopeHook() && st.within(project, req.scopePaths, true):
	default:
		return "", held, nil
	}
	if !raised { // the check itself leaves alone what the rules do not allow
		all, others, err := s.askingRules(ctx, p, who, req)
		if errors.Is(err, errRulesUnknown) {
			return "", held, nil
		} else if err != nil {
			return "", "", err
		}
		asked := false
		for _, resource := range req.Resources {
			asked = asked || nativeRuling(all, req.Title, resource) == "ask"
			if ruling := nativeRuling(others, req.Title, resource); ruling != "allow" && !(place && ruling == "ask") {
				return "", held, nil
			}
		}
		if !asked { // something else than a rule did
			return "", held, nil
		}
	}
	if others, err := p.otherPlugins(ctx); err != nil {
		return "", "", err
	} else if others {
		return "", heldByPlugins, nil
	}
	return autoAccess, "", nil
}

// within reports whether all that a request uses belongs to project or to
// Projects it is allowed to use, and so does all that lies in there. With
// anywhere it can also use folders that are registered nowhere, and ones nobody
// can tell if the user allowed that for commands.
func (st *projectScopeState) within(project string, paths scopePaths, anywhere bool) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if paths.elsewhere || !anywhere && len(paths.paths) == 0 || paths.uncertain && !(anywhere && st.allowedLocked(project, "", accessUnknown)) {
		return false
	}
	for _, path := range slices.Concat(paths.paths, paths.named) {
		if _, found := st.ownerOfLocked(path); !found && !anywhere {
			return false
		}
		for _, owner := range st.reachedLocked(path, project) {
			if !st.allowedLocked(project, owner.id, accessUse) {
				return false
			}
		}
	}
	return true
}

// markAnswered keeps for a use of a tool that the user was not asked about it.
// Without the mark the conversation only says less.
func (s *State) markAnswered(ctx context.Context, row Session, req AttentionRequest, reason autoReason) {
	if req.Message == "" || req.Call == "" {
		return
	}
	if s.registry != nil {
		if _, err := s.registry.db.ExecContext(ctx, `INSERT OR IGNORE INTO auto_answers(session,message,call,request,reason,created) VALUES(?,?,?,?,?,?)`,
			storedKey(row.StorageScope, row.Key), req.Message, req.Call, req.ID, reason, time.Now().UnixMilli()); err != nil {
			s.note("warn", "store.unsaved", diagEvent{Provider: row.Provider, Session: row.Key, Message: "대신 허용한 도구 호출의 표시를 저장하지 못했습니다."})
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emit("", "auto-answer", autoAnswer{row.Key, req.Message, req.Call, reason})
}

// autoAnswer tells the pages about a mark as it is made.
type autoAnswer struct {
	Session string     `json:"session"`
	Message string     `json:"message"`
	Call    string     `json:"call"`
	Reason  autoReason `json:"reason" ts:"'access' | 'auto' | 'turn'"`
}

// showAnswered puts the marks of a session on the uses of tools in messages.
func (s *State) showAnswered(ctx context.Context, session string, messages []historyMessage) {
	var ids []string
	for _, message := range messages {
		if len(message.Parts) > 0 {
			ids = append(ids, message.ID)
		}
	}
	if s.registry == nil || len(ids) == 0 {
		return
	}
	wanted, _ := json.Marshal(ids)
	found, err := s.registry.db.QueryContext(ctx, `SELECT message,call,reason FROM auto_answers WHERE session=? AND message IN (SELECT value FROM json_each(?))`, session, string(wanted))
	if err != nil {
		return
	}
	defer found.Close()
	marks := map[[2]string]autoReason{}
	for found.Next() {
		var message, call string
		var reason autoReason
		if found.Scan(&message, &call, &reason) == nil {
			marks[[2]string{message, call}] = reason
		}
	}
	for i := range messages {
		for j := range messages[i].Parts {
			if part := &messages[i].Parts[j]; part.Call != "" {
				part.Auto = marks[[2]string{messages[i].ID, part.Call}]
			}
		}
	}
}
