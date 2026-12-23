package ade

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
)

type searchResult struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Project   string `json:"project"`
	Session   string `json:"session,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Status    string `json:"status,omitempty"`
	Epoch     string `json:"epoch,omitempty"`
	updated   int64
	score     int
}

func (s *State) search(w http.ResponseWriter, r *http.Request) {
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(query) > 512 {
		http.Error(w, "검색어를 줄여 주세요.", 400)
		return
	}
	words := strings.Fields(query)
	searchMessages := s.searchIndex != nil && len([]rune(query)) >= 2
	items := []searchResult{}
	var owners map[string]string
	match := func(item searchResult, metadata ...string) {
		// A word from Fields never spans two space-separated fields.
		// Normalize each field once without building a combined string.
		title := strings.ToLower(item.Title)
		fields := [...]string{
			title, strings.ToLower(item.ID), strings.ToLower(item.Project),
			strings.ToLower(item.Provider), strings.ToLower(item.Status),
		}
		for i, field := range metadata {
			metadata[i] = strings.ToLower(field)
		}
		for _, word := range words {
			has := func(field string) bool { return strings.Contains(field, word) }
			if !slices.ContainsFunc(fields[:], has) && !slices.ContainsFunc(metadata, has) {
				return
			}
		}
		if query != "" {
			switch {
			case title == query || strings.EqualFold(item.ID, query):
				item.score = 3
			case strings.HasPrefix(title, query):
				item.score = 2
			case strings.Contains(title, query):
				item.score = 1
			}
		}
		items = append(items, item)
	}
	s.mu.Lock()
	stores := make(map[string]string, len(s.providers))
	if searchMessages {
		owners = make(map[string]string, len(s.sessions))
		for id, p := range s.providers {
			if p != nil {
				stores[id] = p.storageKey()
			}
		}
	}
	for _, project := range s.projects {
		paths := []string{project.Repository, "프로젝트"}
		for _, ws := range project.Workspaces {
			paths = append(paths, ws.Directory)
		}
		match(searchResult{Kind: "project", ID: project.ID, Title: project.Name, Project: project.ID}, paths...)
	}
	for key, session := range s.sessions {
		project := s.projects[session.Project]
		ws, ok := project.workspace(session.Workspace)
		if !ok {
			continue
		}
		provider := s.providers[session.Provider]
		if provider == nil || session.StorageScope != provider.storageScope || !s.importAllows(ws.ID, provider.ID, session.Native) {
			continue
		}
		if !session.Archived && searchMessages {
			owners[session.storedKey()] = searchOwner(session, ws.Directory, stores[session.Provider])
		}
		status := session.Status
		if !s.health[session.Provider].API {
			status = "offline"
		}
		base := searchResult{Kind: "session", ID: key, Title: session.Title, Project: project.ID, Session: key, Workspace: ws.ID, Provider: session.Provider, Status: status, updated: session.Updated}
		match(base, project.Name, ws.Directory, provider.Name, session.Native, searchStatus(status), "세션")
		record := s.executions[key]
		if record == nil {
			continue
		}
		for _, entry := range record.tracker.rows {
			item := base
			item.Kind, item.ID, item.Epoch, item.Status, item.updated = "task", entry.ID, entry.Epoch, entry.Status, entry.Observed
			label := searchTaskKind(entry.Kind)
			item.Title = entry.Title
			if item.Title == "" {
				item.Title = session.Title + " · " + label
			}
			match(item, session.Title, project.Name, provider.Name, ws.Directory, label, entry.Kind, searchStatus(entry.Status), "작업")
		}
	}
	revision := s.revision
	s.mu.Unlock()
	slices.SortFunc(items, func(a, b searchResult) int {
		if n := cmp.Compare(b.score, a.score); n != 0 {
			return n
		}
		if n := cmp.Compare(b.updated, a.updated); n != 0 {
			return n
		}
		if n := strings.Compare(a.Kind, b.Kind); n != 0 {
			return n
		}
		if n := strings.Compare(a.Session, b.Session); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	// Reserve room for all three result types, even when a single session
	// has a long history of tool calls matching the same query.
	selected := make([]searchResult, 0, min(60, len(items)))
	counts := map[string]int{}
	for _, item := range items {
		if counts[item.Kind] >= 20 {
			continue
		}
		counts[item.Kind]++
		selected = append(selected, item)
	}
	var messages []messageSearchHit
	var coverage any
	if searchMessages {
		rawHits, done, err := s.searchIndex.search(r.Context(), query, 10, owners)
		if err != nil {
			http.Error(w, "대화 색인을 읽을 수 없습니다.", 500)
			return
		}
		coverage = obj{"complete": done, "sessions": len(owners), "characters": searchMessageLimit}
		s.mu.Lock()
		for _, h := range rawHits {
			_, public := splitStoredKey(h.Session)
			sess, ok := s.sessions[public]
			ws, registered := s.projects[sess.Project].workspace(sess.Workspace)
			p := s.providers[sess.Provider]
			if !ok || sess.Archived || !registered || p == nil || sess.StorageScope != p.storageScope {
				continue
			}
			if sess.storedKey() != h.Session || !s.importAllows(ws.ID, p.ID, sess.Native) ||
				searchOwner(sess, ws.Directory, p.storageKey()) != owners[h.Session] {
				continue
			}
			h.Session, h.Title = public, sess.Title
			messages = append(messages, h)
		}
		s.mu.Unlock()
	}
	writeJSON(w, obj{"items": selected, "messages": messages, "messageCoverage": coverage, "total": len(items), "revision": revision})
}
func searchStatus(status string) string {
	switch status {
	case "idle":
		return "대기"
	case "busy", "running":
		return "작업 중 실행 중"
	case "succeeded":
		return "완료 성공"
	case "failed":
		return "실패 오류"
	case "interrupted":
		return "중단"
	case "offline":
		return "오프라인"
	case "retry":
		return "재시도"
	case "unknown":
		return "확인 불가"
	}
	return status
}
func searchTaskKind(kind string) string {
	switch kind {
	case "run":
		return "실행"
	case "step":
		return "단계"
	case "job":
		return "백그라운드 작업"
	case "tool":
		return "도구"
	case "subagent":
		return "하위 세션"
	}
	return kind
}
