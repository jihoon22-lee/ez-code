package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Session struct {
	Key      string `json:"key"`
	Project  string `json:"project"`
	Native   string `json:"native"`
	Provider string `json:"provider"`
	Title    string `json:"title"`
	Agent    string `json:"agent"`
	Status   string `json:"status"`
	Updated  int64  `json:"updated"`
}
type Health struct {
	Process bool `json:"process"`
	API     bool `json:"api"`
	Stream  bool `json:"stream"`
}
type Event struct {
	Seq       uint64
	Key, Kind string
	Data      json.RawMessage
}
type State struct {
	mu         sync.Mutex
	generation string
	projects   map[string]Project
	registry   *projectRegistry
	providers  map[string]*Provider
	health     map[string]Health
	live       map[string]Message
	textParts  map[string]string
	sessions   map[string]Session
	revision   uint64
	history    []Event
	wake       chan struct{}
	requests   atomic.Uint64
}

func newState() *State {
	return &State{projects: map[string]Project{}, live: map[string]Message{}, textParts: map[string]string{}, generation: token()[:16], providers: map[string]*Provider{}, health: map[string]Health{}, sessions: map[string]Session{}, wake: make(chan struct{})}
}
func (s *State) emit(key, kind string, data any) {
	b, _ := json.Marshal(data)
	s.revision++
	s.history = append(s.history, Event{s.revision, key, kind, b})
	if len(s.history) > 512 {
		s.history = s.history[1:]
	}
	close(s.wake)
	s.wake = make(chan struct{})
}
func (s *State) summaries() []Session {
	all := make([]Session, 0, len(s.sessions))
	for _, session := range s.sessions {
		all = append(all, session)
	}
	slices.SortFunc(all, func(a, b Session) int {
		if n := cmp.Compare(b.Updated, a.Updated); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	return all
}
func (s *State) providerViews() []obj {
	result := []obj{}
	for k, p := range s.providers {
		result = append(result, obj{"id": k, "name": p.Name, "version": p.Version, "agents": p.agents, "models": p.models, "health": s.health[k], "pid": p.pid, "epoch": p.epoch})
	}
	slices.SortFunc(result, func(a, b obj) int { return strings.Compare(str(a["id"]), str(b["id"])) })
	return result
}
func (s *State) snapshot() obj {
	return obj{"epoch": s.generation, "revision": s.revision, "workspace": "demo", "projects": s.projectList(), "cloneRoot": s.cloneDirectory(), "providers": s.providerViews(), "sessions": s.summaries()}
}
func (s *State) setHealth(p *Provider, change func(*Health)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.health[p.ID]
	change(&h)
	if h != s.health[p.ID] {
		s.health[p.ID] = h
		s.emit("", "providers", s.providerViews())
	}
}
func (s *State) save(p *Provider, m obj, status string) {
	id := str(m["id"])
	if id == "" {
		return
	}
	key := p.ID + "~" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.sessions[key]
	if status == "" {
		status = old.Status
	}
	if status == "" {
		status = "idle"
	}
	ms, _ := object(m["time"])["updated"].(float64)
	agent := str(m["agent"])
	if agent == "" {
		agent = old.Agent
	}
	next := Session{Key: key, Native: id, Provider: p.ID, Project: p.projectID, Title: str(m["title"]), Agent: agent, Status: status, Updated: int64(ms)}
	if old != next {
		s.sessions[key] = next
		s.emit("", "session", next)
	}
}
func (s *State) cloneDirectory() string {
	if s.registry == nil {
		return ""
	}
	return s.registry.cloneRoot
}
func (s *State) reconcile(ctx context.Context, p *Provider) error {
	s.mu.Lock()
	projects := s.projectList()
	s.mu.Unlock()
	var firstError error
	for _, project := range projects {
		if _, err := os.Stat(project.Directory); err != nil {
			continue
		}
		if err := s.reconcileProject(ctx, p.inProject(project)); err != nil && firstError == nil {
			firstError = err
		}
	}
	return firstError
}
func (s *State) reconcileProject(ctx context.Context, p *Provider) error {
	s.mu.Lock()
	existing := map[string]bool{}
	for k, row := range s.sessions {
		if row.Provider == p.ID && row.Project == p.projectID {
			existing[k] = true
		}
	}
	s.mu.Unlock()
	list, err := p.list(ctx)
	if err != nil {
		return err
	}
	raw, err := p.call(ctx, "GET", p.path("/session/status", "/api/session/active"), nil)
	if err != nil {
		return err
	}
	active := object(p.unwrap(raw))
	seen := map[string]bool{}
	for _, v := range list {
		m := object(v)
		dir := str(m["directory"])
		if p.v2() {
			dir = str(object(m["location"])["directory"])
		}
		if dir != "" && dir != p.workspace {
			continue
		}
		id := str(m["id"])
		seen[p.ID+"~"+id] = true
		status := "idle"
		if out := str(m["outcome"]); out != "" {
			status = out
		}
		if a := object(active[id]); a != nil {
			status = str(a["type"])
		}
		s.save(p, m, status)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, row := range s.sessions {
		if row.Provider == p.ID && row.Project == p.projectID && existing[key] && !seen[key] {
			delete(s.sessions, key)
			delete(s.live, key)
			delete(s.textParts, key)
			s.emit("", "remove", key)
		}
	}
	return nil
}
func (s *State) monitor(ctx context.Context, p *Provider) {
	// Serialize native events and reconciliation for this provider.
	ch := make(chan obj, 256)
	connected := make(chan struct{}, 1)
	go func() {
		for ctx.Err() == nil {
			p.subscribe(ctx, func() {
				s.setHealth(p, func(h *Health) { h.Stream = true })
				select {
				case connected <- struct{}{}:
				default:
				}
			}, func(e obj) {
				select {
				case ch <- e:
				case <-ctx.Done():
				}
			})
			s.setHealth(p, func(h *Health) { h.Stream = false })
			select {
			case <-p.exited:
				return
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	seen := map[string]bool{}
	var ids []string
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.exited:
			s.setHealth(p, func(h *Health) { *h = Health{} })
			return
		case <-connected:
			s.reconcile(ctx, p)
			s.mu.Lock()
			s.emit("", "resync", nil)
			s.mu.Unlock()
		case <-tick.C:
			_, err := p.health(ctx)
			s.setHealth(p, func(h *Health) { h.API = err == nil; h.Process = true })
			if err == nil {
				s.reconcile(ctx, p)
			}
		case e := <-ch:
			eventID := str(e["id"])
			if eventID != "" {
				if seen[eventID] {
					continue
				}
				seen[eventID] = true
				ids = append(ids, eventID)
				if len(ids) > 512 {
					delete(seen, ids[0])
					ids = ids[1:]
				}
			}
			s.nativeEvent(ctx, p, e)
		}
	}
}
func (s *State) nativeEvent(ctx context.Context, p *Provider, e obj) {
	typ := str(e["type"])
	data := object(e[p.path("properties", "data")])
	id := str(data["sessionID"])
	for _, field := range []string{"info", "part", "session"} {
		if id == "" {
			id = str(object(data[field])["sessionID"])
		}
	}
	if typ == "session.created" || typ == "session.updated" || typ == "session.deleted" || typ == "session.renamed" {
		s.reconcile(ctx, p)
		return
	}
	if id == "" {
		return
	}
	key := p.ID + "~" + id
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.sessions[key]
	if !ok {
		return
	}
	// V1 exposes text and reasoning through the same delta type. Pin the text part first.
	if typ == "message.part.updated" {
		part := object(data["part"])
		if part["type"] == "text" {
			s.textParts[key] = str(part["id"])
		}
	}
	if typ == "session.text.delta" || typ == "message.part.delta" {
		mid := str(data["assistantMessageID"])
		if !p.v2() {
			if data["field"] != "text" || str(data["partID"]) != s.textParts[key] {
				return
			}
			mid = str(data["messageID"])
		}
		if mid == "" {
			return
		}
		msg := s.live[key]
		if msg.ID != mid {
			msg = Message{ID: mid, Role: "assistant"}
		}
		if len(msg.Text)+len(str(data["delta"])) <= 64<<10 {
			msg.Text += str(data["delta"])
			s.live[key] = msg
			s.emit(key, "text", msg)
		}
		return
	}
	status := ""
	switch typ {
	case "session.execution.started":
		status = "running"
	case "session.execution.succeeded":
		status = "succeeded"
	case "session.execution.failed", "session.error":
		status = "failed"
	case "session.execution.interrupted":
		status = "interrupted"
	case "session.status":
		status = str(object(data["status"])["type"])
	}
	if status != "" && status != row.Status {
		if status == "idle" || status == "succeeded" || status == "interrupted" || status == "failed" {
			delete(s.live, key)
			delete(s.textParts, key)
		}
		row.Status = status
		s.sessions[key] = row
		s.emit("", "session", row)
	}
	// Send only selected session detail notices; canonical history comes from native REST.
	if strings.HasPrefix(typ, "message.") || strings.HasPrefix(typ, "session.") {
		s.emit(key, "detail", obj{"key": key})
	}
}
func surface(session Session, offline bool, structure bool) []obj {
	id := "status-" + session.Key
	labels := map[string]string{"idle": "대기", "busy": "실행 중", "running": "실행 중", "succeeded": "완료", "interrupted": "중단", "failed": "실패", "retry": "재시도 중"}
	label := labels[session.Status]
	if label == "" {
		label = "상태 확인 중"
	}
	if offline {
		label = "오프라인"
	}
	result := []obj{}
	if structure {
		result = append(result, obj{"version": "1.0", "createSurface": obj{"surfaceId": id, "catalogId": "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json"}}, obj{"version": "1.0", "updateComponents": obj{"surfaceId": id, "components": []obj{{"id": "root", "component": "Text", "text": obj{"@path": "/status"}}}}})
	}
	return append(result, obj{"version": "1.0", "updateDataModel": obj{"surfaceId": id, "path": "/status", "value": label}})
}
func (s *State) events(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("session")
	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	var epoch string
	var seq uint64
	if cut := strings.IndexByte(cursor, ':'); cut >= 0 {
		epoch = cursor[:cut]
		fmt.Sscan(cursor[cut+1:], &seq)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fl := w.(http.Flusher)
	send := func(n uint64, kind string, b []byte) {
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		fmt.Fprintf(w, "id: %s:%d\nevent: %s\ndata: %s\n\n", s.generation, n, kind, b)
	}
	heartbeat := time.NewTicker(12 * time.Second)
	defer heartbeat.Stop()
	for {
		s.mu.Lock()
		wake := s.wake
		rev := s.revision
		reset := epoch != s.generation || seq > rev || len(s.history) > 0 && seq+1 < s.history[0].Seq
		var snapshot []byte
		var pending []Event
		if reset {
			snapshot, _ = json.Marshal(s.snapshot())
			epoch = s.generation
		} else {
			for _, e := range s.history {
				if e.Seq > seq && (e.Key == "" || e.Key == key) {
					pending = append(pending, e)
				}
			}
		}
		s.mu.Unlock()
		if reset {
			send(rev, "snapshot", snapshot)
		} else {
			for _, e := range pending {
				send(e.Seq, e.Kind, e.Data)
			}
		}
		seq = rev
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-heartbeat.C:
			http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		}
	}
}
