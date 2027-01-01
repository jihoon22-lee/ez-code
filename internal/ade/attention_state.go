package ade

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"
)

type attentionKey struct{ Session, Kind, ID string }
type inboxEntry struct {
	Version string `json:"version"`
	AttentionRequest
	Session          string `json:"session"`
	Project          string `json:"project"`
	Workspace        string `json:"workspace"`
	Provider         string `json:"provider"`
	Epoch            string `json:"epoch"`
	BoundaryExisting string `json:"boundaryExisting,omitempty" ts:"'shell' | 'files'"`
	Status           string `json:"status"`
	Since            int64  `json:"since"` // when this Daemon first saw it, in ms
}

// Each list is authoritative only for sessions verified in its workspace.
// A Native event arriving during the list read schedules another reconciliation.
func (s *State) syncAttention(p *Provider, requests []AttentionRequest, known bool, changed map[string]bool) {
	requests = slices.Clone(requests)
	s.classifyAttention(context.Background(), p, requests, nil)
	s.mu.Lock()
	stale, fresh := s.syncAttentionLocked(p, requests, known, changed)
	s.mu.Unlock()
	for _, key := range stale {
		_ = s.clearReceipt(p, key)
	}
	for _, msg := range fresh {
		s.push.post(msg)
	}
}

// syncAttentionLocked takes requests that went through classifyAttention. It
// also returns a notification for each one it sees for the first time since the
// Daemon started; the push service drops those it announced before a restart.
func (s *State) syncAttentionLocked(p *Provider, requests []AttentionRequest, known bool, changed map[string]bool) ([]attentionKey, []pushMessage) {
	seen := map[attentionKey]bool{}
	notify := map[string]bool{}
	var fresh []pushMessage
	if known {
		for _, req := range requests {
			session := p.ID + "~" + req.Native
			row, ok := s.sessions[session]
			if !ok || row.Project != p.projectID || row.Workspace != p.workspaceID || changed[req.Native] {
				continue
			}
			key := attentionKey{session, req.Kind, req.ID}
			seen[key] = true
			status := s.deliveries[key]
			if status == "accepted" {
				continue
			}
			if status == "" {
				status = "pending"
			}
			mac := hmac.New(sha256.New, s.attentionSecret)
			mac.Write([]byte(p.epoch))
			mac.Write(req.digest[:])
			if req.Boundary != "" {
				// An answer is one to these Projects, and to no others.
				_ = json.NewEncoder(mac).Encode([]any{req.BoundaryProject, req.BoundaryTargets, req.BoundaryUnknown, req.BoundaryExpression, req.BoundaryReason, req.BoundaryTarget, req.Decisions})
			}
			// The user decides by what these look like.
			req.Title, req.Resources, req.SaveResources = visibleText(req.Title), visibleTexts(req.Resources), visibleTexts(req.SaveResources)
			next := inboxEntry{Version: hex.EncodeToString(mac.Sum(nil)), AttentionRequest: req, Session: session, Project: row.Project, Workspace: row.Workspace, Provider: p.ID, Epoch: p.epoch, Status: status, Since: time.Now().UnixMilli()}
			previous := s.inbox[key]
			if previous != nil {
				next.Since = previous.Since
			}
			if previous == nil && status == "pending" {
				fresh = append(fresh, attentionPush(next, row.Title))
			}
			if previous == nil || !reflect.DeepEqual(*previous, next) {
				s.inbox[key] = &next
				notify[session] = true
			}
		}
	}
	for key, item := range s.inbox {
		if item.Provider != p.ID || item.Project != p.projectID || item.Workspace != p.workspaceID || changed[item.Native] || seen[key] {
			continue
		}
		if !known {
			if item.Status != "offline" && item.Status != "sending" && item.Status != "uncertain" {
				next := *item
				next.Status = "offline"
				s.inbox[key] = &next
				notify[key.Session] = true
			}
			continue
		}
		delete(s.inbox, key)
		notify[key.Session] = true
	}
	// Known, confirmed absence closes local delivery tombstones. An in-flight
	// reply can disappear from the list before its HTTP response reaches us.
	var stale []attentionKey
	if known {
		for key, status := range s.deliveries {
			row, ok := s.sessions[key.Session]
			if !ok || row.Provider != p.ID || row.Project != p.projectID || row.Workspace != p.workspaceID ||
				changed[row.Native] || seen[key] || status == "sending" {
				continue
			}
			delete(s.deliveries, key)
			stale = append(stale, key)
		}
	}
	for session := range notify {
		s.emit("", "attention", obj{"session": session})
	}
	return stale, fresh
}

func (s *State) removeAttention(session string) {
	removed := false
	for key := range s.inbox {
		if key.Session == session {
			delete(s.inbox, key)
			removed = true
		}
	}
	if removed {
		s.emit("", "attention", obj{"session": session})
	}
}

func (s *State) clearReceipt(p *Provider, key attentionKey) error {
	if s.registry == nil {
		return nil
	}
	_, err := s.registry.db.Exec("DELETE FROM attention_delivery WHERE provider=? AND profile=? AND session=? AND kind=? AND request=?", p.ID, p.storageKey(), key.Session, key.Kind, key.ID)
	return err
}

func (s *State) receiptHeld(p *Provider, key attentionKey) (bool, error) {
	var n int
	err := s.registry.db.QueryRow("SELECT count(*) FROM attention_delivery WHERE provider=? AND profile=? AND session=? AND kind=? AND request=?", p.ID, p.storageKey(), key.Session, key.Kind, key.ID).Scan(&n)
	return n > 0, err
}

func (s *State) claimReceipt(p *Provider, key attentionKey) (bool, error) {
	result, err := s.registry.db.Exec("INSERT OR IGNORE INTO attention_delivery VALUES(?,?,?,?,?)", p.ID, p.storageKey(), key.Session, key.Kind, key.ID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *State) listAttention(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("session")
	s.mu.Lock()
	items := make([]inboxEntry, 0)
	var sources map[string]Session
	for _, entry := range s.inbox {
		if key != "" && entry.Session != key {
			continue
		}
		item := *entry
		p := s.providers[item.Provider]
		if p == nil || p.epoch != item.Epoch || !s.health[item.Provider].API {
			item.Status = "offline"
		}
		if item.BoundaryTarget != nil && item.Status == "pending" {
			if sources == nil {
				sources = map[string]Session{}
			}
			sources[item.Session] = s.sessions[item.Session]
		}
		items = append(items, item)
	}
	revision := s.revision
	s.mu.Unlock()
	// Look up a complementary grant in the exact same provider store, not
	// just another row bearing the same project and directory labels.
	for i, item := range items {
		row, ok := sources[item.Session]
		t := item.BoundaryTarget
		if !ok || t == nil || row.Project != item.Project || row.Provider != item.Provider {
			continue
		}
		owner := scopeOwner{id: t.Project, workspace: t.Workspace, directory: t.Directory}
		if t.Action == "files" && s.projectGrantCovers(r.Context(), row, owner, "shell") {
			items[i].BoundaryExisting = "shell"
		}
		if t.Action == "shell" && s.projectGrantCovers(r.Context(), row, owner, "read") {
			items[i].BoundaryExisting = "files"
		}
	}
	slices.SortFunc(items, func(a, b inboxEntry) int {
		if n := cmp.Compare(a.Project, b.Project); n != 0 {
			return n
		}
		if n := cmp.Compare(a.Session, b.Session); n != 0 {
			return n
		}
		if n := cmp.Compare(a.Kind, b.Kind); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	writeJSON(w, obj{"items": items, "revision": revision, "transfers": s.transfers.pending(key)})
}

func (s *State) attentionRoutes(mux *http.ServeMux, ctx context.Context) {
	mux.HandleFunc("GET /api/attention", s.listAttention)
	mux.HandleFunc("POST /api/sessions/{key}/attention/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		var inputBody struct {
			Epoch   string `json:"epoch"`
			Version string `json:"version"`
			AttentionReply
		}
		if !input(w, r, &inputBody) {
			return
		}
		key := attentionKey{r.PathValue("key"), r.PathValue("kind"), r.PathValue("id")}
		s.mu.Lock()
		row, ok := s.sessions[key.Session]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !acceptSessionStore(w, r, row.StorageScope) {
			return
		}
		lock := s.projectLock(row.Project)
		if lock == nil {
			http.NotFound(w, r)
			return
		}
		lock.RLock()
		defer lock.RUnlock()
		p, release := s.admit(w, row.Provider)
		if p == nil {
			return
		}
		defer release()

		s.mu.Lock()
		ws, registered := s.projects[row.Project].workspace(row.Workspace)
		entry := s.inbox[key]
		if !registered || entry == nil || p.epoch != inputBody.Epoch || entry.Epoch != p.epoch || entry.Workspace != ws.ID || entry.Version != inputBody.Version || entry.Status != "pending" || s.deliveries[key] != "" {
			s.mu.Unlock()
			http.Error(w, "요청이 만료되었거나 다른 창에서 처리 중입니다. 요청함을 확인하세요.", http.StatusConflict)
			return
		}
		original := entry.AttentionRequest
		if err := validateAttentionReply(original, inputBody.AttentionReply); err != nil {
			s.mu.Unlock()
			http.Error(w, err.Error(), 400)
			return
		}
		s.deliveries[key] = "sending"
		copy := *entry
		copy.Status = "sending"
		s.inbox[key] = &copy
		s.emit("", "attention", obj{"session": key.Session})
		s.mu.Unlock()

		scope := p.inWorkspace(row.Project, ws)
		status, err := s.dispatchAttention(ctx, r.Context(), scope, key, original, inputBody.AttentionReply, nil)
		s.mu.Lock()
		switch status {
		case "expired", "accepted":
			delete(s.inbox, key)
			s.deliveries[key] = "accepted"
		case "uncertain":
			s.deliveries[key] = status
		default:
			delete(s.deliveries, key)
		}
		if item := s.inbox[key]; item != nil {
			copy := *item
			copy.Status = status
			if status == "invalid" {
				copy.Status = "pending"
			} else if status == "changed" {
				copy.Status = "offline"
			}
			s.inbox[key] = &copy
		}
		s.markNativeChange(p.ID, ws.ID, row.Native)
		s.emit("", "attention", obj{"session": key.Session})
		s.mu.Unlock()
		// Re-read the remaining requests even if the submitting browser has gone.
		select {
		case p.refreshRequests <- scope:
		default:
		}
		if err == nil {
			w.WriteHeader(204)
			return
		}
		if errors.Is(err, errAccessUnsaved) {
			refuseWithCode(w, codeAccessUnsaved, err.Error(), http.StatusConflict)
			return
		}
		code := http.StatusConflict
		if status == "invalid" {
			code = http.StatusBadRequest
		} else if status == "pending" {
			code = http.StatusBadGateway
		}
		http.Error(w, err.Error(), code)
	})
}

// standIn is what the Daemon has judged a request by that it answers itself.
type standIn struct {
	list       []any  // the sessions of Native: it can be of one that has no row yet
	generation uint64 // of what the user allowed and registered
	reason     autoReason
}

// dispatchAttention sends reply to a request that was shown, or judged, as
// original: after another look at the request, at what the user allowed and at
// its session, and only once. judged is nil for an answer of the user.
func (s *State) dispatchAttention(ctx, readCtx context.Context, p *Provider, key attentionKey, original AttentionRequest, reply AttentionReply, judged *standIn) (status string, err error) {
	requests, err := p.attentionRequests(readCtx)
	if err != nil && !errors.Is(err, errAttentionItems) {
		return "pending", errors.New("Provider 대기 목록을 확인할 수 없습니다.")
	}
	var target *AttentionRequest
	for i := range requests {
		req := &requests[i]
		if req.ID == key.ID && req.Kind == key.Kind && req.Native == original.address() {
			if original.replyTo != "" {
				req.placeAs(&original)
			}
			target = req
			break
		}
	}
	if target == nil {
		return "expired", errors.New("이미 처리되었거나 만료된 요청입니다.")
	}
	one := []AttentionRequest{*target}
	var list []any
	if judged != nil {
		list = judged.list
	}
	s.classifyAttention(readCtx, p, one, list)
	if target = &one[0]; !original.covers(*target, reply.Action) || judged != nil && judged.reason != autoAccess &&
		s.projectScope.autoHold(p.projectID, *target, p.calls.get(target.toolCall()).once) != holdNone {
		return "changed", errors.New("요청 내용이 변경되었습니다. 새 내용을 확인하세요.")
	}
	// V1's request-ID reply path is global. Confirm the owning session still
	// belongs to the displayed workspace before submitting either protocol.
	value, err := p.call(readCtx, http.MethodGet, p.sessionPath(original.Native), nil)
	if err != nil {
		if nativeStatus(err) == http.StatusNotFound {
			return "expired", errors.New("요청을 보낸 세션이 더 이상 없습니다.")
		}
		return "pending", errors.New("세션의 작업 경로를 확인할 수 없습니다.")
	}
	info := object(p.unwrap(value))
	if info["id"] != original.Native || p.sessionDirectory(info) != p.workspace {
		return "changed", errors.New("요청의 작업 경로가 변경되었습니다. 원래 세션을 다시 확인하세요.")
	}
	// Without a row the gate does not know its folder, and lets no answer pass.
	s.trust.place(key.Session, p.workspaceID)
	if readCtx.Err() != nil {
		return "pending", errors.New("요청 확인이 취소되었습니다.")
	}
	given := reply
	switch reply.Action {
	case decideAccess, decideUnknown:
		reply = AttentionReply{Action: "once"} // and remembered once Native has it
	case "project":
		// A child may have asked before the background rules check wrote
		// its own marker. Verify this session, including the active plugin.
		s.mu.Lock()
		row, ok := s.sessions[key.Session]
		s.mu.Unlock()
		if !ok || !s.validProjectTarget(readCtx, p, *target) || s.ensureProjectScope(readCtx, p, row, nil) != nil || !p.hasScopeHook() {
			return "changed", errors.New("프로젝트 경계가 변경되었습니다. 요청을 다시 확인하세요.")
		}
		reply = AttentionReply{Action: "once"}
	case "session":
		// "이 세션에서 허용": the grant is in the rules of the session and of
		// its root, read back, before the request is answered once.
		if err := s.grantBoundary(readCtx, p, key.Session, *target); errors.Is(err, errBoundaryGrantLimit) {
			return "invalid", err
		} else if err != nil {
			return "pending", err
		}
		reply = AttentionReply{Action: "once"}
	}
	if judged != nil && judged.generation != s.projectScope.current() {
		return "changed", errors.New("허락이나 등록이 변경되었습니다.")
	}
	claimed, err := s.claimReceipt(p, key)
	recorded := err == nil
	if err != nil {
		// The store did not take the row (a full disk). It can still be
		// read: an earlier Daemon's row means that answer's fate is unknown,
		// as below. Without one the answer goes out unrecorded. Holding it
		// back would leave the run waiting with no way to refuse it, and
		// what the row guards against, a second send after a restart, is
		// refused by Native once the request is answered.
		var held bool
		held, err = s.receiptHeld(p, key)
		if err != nil {
			return "pending", errors.New("응답 전송 기록을 확인할 수 없습니다.")
		}
		claimed = !held
		if claimed {
			s.note("warn", "store.unsaved", diagEvent{Provider: p.ID, Session: key.Session, Message: "저장소에 기록하지 못한 채 요청 응답을 보냈습니다."})
		}
	}
	if !claimed {
		return "uncertain", errors.New("이전 응답의 전달 여부를 확인 중입니다.")
	}
	// The same call can lead to another question, as for the folder a command
	// starts in and then for the command. What was allowed once holds for both,
	// and the call can go on before the reply has come back.
	forget := func() {}
	if reply.Action == "once" {
		forget = p.calls.allow(target.toolCall(), target.usesOnce()...)
	}
	err = p.replyAttention(ctx, *target, reply)
	if err == nil {
		return "accepted", s.rememberAnswer(ctx, p, original, *target, given)
	}
	defer func() {
		if status != "uncertain" {
			forget()
		}
	}()
	// ez-code itself held the answer back: Native did not get it.
	if errors.Is(err, errConfigUntrusted) && (!recorded || s.clearReceipt(p, key) == nil) {
		return "pending", err
	}
	switch nativeStatus(err) {
	case http.StatusNotFound, http.StatusConflict, http.StatusGone:
		return "expired", errors.New("이미 처리되었거나 만료된 요청입니다.")
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		if !recorded || s.clearReceipt(p, key) == nil {
			return "invalid", errors.New("Provider가 응답을 거절했습니다. 최신 요청 내용을 확인하세요.")
		}
	}
	return "uncertain", errors.New("Provider의 응답을 확인할 수 없습니다. 전달 여부가 확인될 때까지 다시 전송하지 않습니다.")
}
