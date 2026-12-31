package ade

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// A workspace-scoped Native read can overlap the SSE subscription or detach.
// Keep the newer observations and retry any read that crossed a change.
type sessionExecution struct {
	tracker    executionTracker
	revision   uint64
	pending    bool
	retryAfter time.Time
}

func (s *State) executionFor(key string) *sessionExecution {
	record := s.executions[key]
	if record == nil {
		record = &sessionExecution{pending: true}
		s.executions[key] = record
	}
	return record
}

func wakeExecution(p *Provider) {
	select {
	case p.recovery <- struct{}{}:
	default:
	}
}

func (s *State) executionChanged(row Session, record *sessionExecution) {
	record.revision++
	s.dirtyExecutions[row.Key] = true
	s.cacheDirty[row.Provider] = true
	s.emit("", "execution", obj{"session": row.Key})
}

func (s *State) observeExecutionSummary(p *Provider, row Session) {
	record := s.executionFor(row.Key)
	if record.tracker.reconcile(p, row) {
		s.executionChanged(row, record)
	}
	s.observeChild(p, row, "rest.session.list", row.Updated)
	if record.pending {
		wakeExecution(p)
	}
}

func (s *State) observeChild(p *Provider, row Session, source string, observed int64) {
	parent := row.ParentNative
	if parent != "" && parent != row.Native {
		parentRow, ok := s.sessions[p.ID+"~"+parent]
		if ok && parentRow.Workspace == row.Workspace && parentRow.Project == row.Project {
			parentRecord := s.executionFor(parentRow.Key)
			if parentRecord.tracker.child(row.Native, parent, row.Title, row.Status, source, observed) {
				s.executionChanged(parentRow, parentRecord)
			}
		}
	}
}

func (s *State) observeExecutionEvent(p *Provider, row Session, typ string, data, event obj) {
	record := s.executionFor(row.Key)
	if record.tracker.apply(p, row, typ, data, event) {
		s.executionChanged(row, record)
	}
}

func (s *State) queueExecutionRecovery(p *Provider) {
	for key, row := range s.sessions {
		if row.Provider == p.ID {
			s.executionFor(key).pending = true
		}
	}
	wakeExecution(p)
}

// The subscription continues receiving Native events while this worker reads
// histories. Only one history request per provider is in flight at a time.
func (s *State) recoverExecutions(ctx context.Context, p *Provider) {
	retry := time.NewTicker(10 * time.Second)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
		case <-p.recovery:
		}
		s.mu.Lock()
		keys := make([]string, 0)
		for key, record := range s.executions {
			if s.sessions[key].Provider == p.ID && record.pending && !time.Now().Before(record.retryAfter) {
				keys = append(keys, key)
			}
		}
		slices.SortFunc(keys, func(a, b string) int { return cmp.Compare(s.sessions[b].Updated, s.sessions[a].Updated) })
		s.mu.Unlock()
		for _, key := range keys {
			if ctx.Err() != nil {
				return
			}
			s.recoverExecution(ctx, p, key)
		}
	}
}

func (s *State) recoverExecution(ctx context.Context, p *Provider, key string) {
	s.mu.Lock()
	record := s.executions[key]
	row := s.sessions[key]
	workspace, ok := s.projects[row.Project].workspace(row.Workspace)
	if record == nil || !record.pending || !ok || s.providers[p.ID] != p {
		s.mu.Unlock()
		return
	}
	record.pending = false
	version := record.revision
	s.mu.Unlock()

	scope := p.inWorkspace(row.Project, workspace)
	beforeJobs := p.jobSupport.Load()
	events, err := scope.executionHistory(ctx, row)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.providers[p.ID] != p || record != s.executions[key] || row.Workspace != s.sessions[key].Workspace || ctx.Err() != nil {
		return
	}
	if beforeJobs != p.jobSupport.Load() {
		s.emit("", "providers", s.providerViews())
	}
	if err != nil {
		record.retryAfter = time.Now().Add(30 * time.Second)
		record.pending = true
		if len(events) == 0 {
			return
		}
	}
	if record.revision != version || row.Status != s.sessions[key].Status {
		record.pending = true
		wakeExecution(p)
		return
	}
	changed := false
	row = s.sessions[key]
	events = s.withoutLostJobs(p, events)
	for _, event := range events {
		typ := str(event["type"])
		data := object(event["data"])
		if record.tracker.apply(p, row, typ, data, event) {
			changed = true
		}
	}
	if record.tracker.reconcile(p, row) {
		changed = true
	}
	if changed {
		s.executionChanged(row, record)
	}
	if err == nil {
		s.recoverProgress(row, events)
	}
}

// agentStartTime is how long, in ms, the run of an agent may take to begin
// after its job has.
const agentStartTime = 30_000

// withoutLostJobs takes agents that work no more out of a read of a session's
// background work. OpenCode 2.3.2 and 2.4.3 list the job of an agent that was
// stopped as running once they are started again, and never as anything else.
// The session would wait for it for good, and so would the prompts in its queue.
func (s *State) withoutLostJobs(p *Provider, events []obj) []obj {
	now, lost := time.Now().UnixMilli(), map[any]bool{}
	for _, event := range events {
		info := object(object(event["data"])["info"])
		started, _ := object(info["time"])["started"].(float64)
		if info["status"] == "running" && s.agentRests(p.ID+"~"+str(info["childSessionID"]), int64(started), now) {
			lost[info["id"]] = true
		}
	}
	return slices.DeleteFunc(events, func(event obj) bool {
		data := object(event["data"])
		if ids, ok := data["ids"].([]any); ok {
			data["ids"] = slices.DeleteFunc(ids, func(id any) bool { return lost[id] })
		}
		return lost[object(data["info"])["id"]]
	})
}

// agentRests reports whether an agent's session does nothing, and nothing works
// for it either, though its job is said to run since the time given.
func (s *State) agentRests(key string, started, now int64) bool {
	row, ok := s.sessions[key]
	if !ok || executing(row.Status) || s.agentsAtWork(key) {
		return false
	}
	r := s.progress[key]
	return now-started > agentStartTime || r != nil && r.tracker.Ended() >= started
}

type scopedExecution struct {
	ExecutionItem
	Session  string `json:"session"`
	Project  string `json:"project"`
	Provider string `json:"provider"`
}

func (s *State) executionRoutes(mux *http.ServeMux) {
	serve := func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		s.mu.Lock()
		session, ok := s.sessions[key]
		if key != "" && !ok {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		items := []scopedExecution{}
		for id, record := range s.executions {
			if key != "" && key != id {
				continue
			}
			row, ok := s.sessions[id]
			if !ok {
				continue
			}
			for _, item := range record.tracker.items() {
				items = append(items, scopedExecution{item, id, row.Project, row.Provider})
			}
		}
		revision := s.revision
		s.mu.Unlock()
		if key != "" && !acceptSessionStore(w, r, session.StorageScope) {
			return
		}
		slices.SortFunc(items, func(a, b scopedExecution) int {
			if n := cmp.Compare(b.Observed, a.Observed); n != 0 {
				return n
			}
			if n := cmp.Compare(a.Session, b.Session); n != 0 {
				return n
			}
			return cmp.Compare(a.ID, b.ID)
		})
		result := obj{"revision": revision, "total": len(items)}
		if key == "" {
			offset, limit := 0, 100
			var err error
			if value := r.URL.Query().Get("offset"); value != "" {
				offset, err = strconv.Atoi(value)
			}
			if err != nil || offset < 0 {
				http.Error(w, "잘못된 작업 목록 위치입니다.", 400)
				return
			}
			if value := r.URL.Query().Get("limit"); value != "" {
				limit, err = strconv.Atoi(value)
			}
			if err != nil || limit < 1 || limit > 512 {
				http.Error(w, "작업 조회 개수는 1~512입니다.", 400)
				return
			}
			offset = min(offset, len(items))
			end := min(offset+limit, len(items))
			if end < len(items) {
				result["nextOffset"] = end
			}
			items = items[offset:end]
		}
		result["items"] = items
		writeJSON(w, result)
	}
	mux.HandleFunc("GET /api/tasks", serve)
	mux.HandleFunc("GET /api/sessions/{key}/execution", serve)
}

func (s *State) advanceExecutions(p *Provider) {
	defer s.cutProgress(p.ID)
	for key, record := range s.executions {
		row := s.sessions[key]
		if row.Provider == p.ID && record.tracker.advance(p.epoch) {
			s.executionChanged(row, record)
		}
	}
}
