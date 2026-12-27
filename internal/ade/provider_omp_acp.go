package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ez-code/internal/acp"
	"ez-code/internal/compat"
)

// ompCLI is OMP. It speaks ACP, keeps its sessions in JSONL files and has
// methods of its own under _omp/.
var ompCLI = &acpCLI{
	name:     "omp",
	vendor:   "omp",
	args:     []string{"acp"},
	todo:     true,
	history:  func(a *acpAdapter) acpHistory { return ompHistory{a} },
	models:   readAgentModelMetadata,
	update:   ompUpdate,
	notified: ompNotified,
	routes:   ompRoutes,
	own:      ompOwnCall,
	probe:    ompProbe,
}

// ompProbe checks OMP-specific _omp/* RPC endpoints sequentially at startup
// with bounded per-call timeouts so capability status reflects actual binary
// support deterministically without blocking startup on minimal servers.
func ompProbe(ctx context.Context, a *acpAdapter) map[string]compat.Observation {
	probe := func(method string) bool {
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var res obj
		return a.call(probeCtx, method, obj{}, &res) == nil
	}
	extOK := probe("_omp/extensions")
	quotaOK := probe("_omp/usage")
	return map[string]compat.Observation{
		"agentExtensions": {Observed: true, OK: extOK, Source: compat.SourceACPProbe, Reason: condReason(extOK, "이 OMP 버전에서 _omp/extensions 요청을 확인하지 못했습니다.")},
		"quota":           {Observed: true, OK: quotaOK, Source: compat.SourceACPProbe, Reason: condReason(quotaOK, "이 OMP 버전에서 _omp/usage 요청을 확인하지 못했습니다.")},
	}
}

// ompHistory reads the files OMP writes.
type ompHistory struct{ a *acpAdapter }

func (h ompHistory) list(_ context.Context, dir string) ([]agentSessionSummary, error) {
	return h.a.store.list(sessionStorage(h.a.cfg), dir)
}

func (h ompHistory) find(id string) (agentSessionSummary, bool) {
	file := findAgentSessionFile(sessionStorage(h.a.cfg), id)
	if file == "" {
		return agentSessionSummary{}, false
	}
	parsed, err := readJSONLFile(file, summaryOnly)
	if err != nil {
		return agentSessionSummary{}, false
	}
	return parsed.Summary, true
}

// file remembers where the session is. OMP creates the file with the first run.
func (h ompHistory) file(s *acpSession) string {
	if s.FilePath != "" {
		return s.FilePath
	}
	file := findAgentSessionFile(sessionStorage(h.a.cfg), s.nativeID())
	h.a.mu.Lock()
	defer h.a.mu.Unlock()
	if live := h.a.sessions[s.ID]; live != nil && file != "" {
		live.FilePath = file
	}
	return file
}

func (h ompHistory) messages(_ context.Context, s *acpSession) ([]obj, error) {
	return h.a.store.readHistory(s.nativeID(), s.Directory, h.file(s))
}

func (h ompHistory) serveIndexed(w http.ResponseWriter, r *http.Request, s *acpSession, enrich func([]obj)) (bool, error) {
	return h.a.store.serveIndexedHistory(w, r, s.ID, s.nativeID(), s.Directory, h.file(s), enrich)
}

func (h ompHistory) remove(_ context.Context, s *acpSession) error {
	return removeAgentHistory(sessionStorage(h.a.cfg), s.nativeID(), s.Directory, s.FilePath)
}

func (h ompHistory) forget(_ context.Context, id string) {
	if file := findAgentSessionFile(sessionStorage(h.a.cfg), id); file != "" {
		_ = os.Remove(file)
		_ = os.Remove(filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".lock.os"))
		_ = os.Remove(filepath.Dir(file))
	}
}

// OMP writes down itself what follows from these.
func (h ompHistory) opened(_, _ *acpSession)        {}
func (h ompHistory) replay(string) func(error)      { return func(error) {} }
func (h ompHistory) end(*acpSession, *agentFailure) {}

func (h ompHistory) begin(ctx context.Context, s *acpSession, id, text string, input obj) error {
	return h.a.store.beginTurn(ctx, s.ID, s.nativeID(), s.Directory, h.file(s), id, text, input)
}

// entry finds the message a starting call is part of. OMP writes the message
// to the session file before it starts the message's tools.
func (h ompHistory) entry(s *acpSession, u *acp.Update) storedMessage {
	if u.Kind != acp.ToolStart {
		return storedMessage{}
	}
	h.a.mu.Lock()
	active, file, search := s.Active, s.FilePath, !s.fileSought
	s.fileSought = s.fileSought || active
	h.a.mu.Unlock()
	if !active {
		return storedMessage{}
	}
	if file == "" && search {
		if file = findAgentSessionFile(sessionStorage(h.a.cfg), s.nativeID()); file != "" {
			h.a.mu.Lock()
			s.FilePath = file
			h.a.mu.Unlock()
		}
	}
	return findStoredCall(file, u.ID)
}

// ompUpdate reads the notes, the reminders and the subagents OMP reports.
func ompUpdate(a *acpAdapter, s *acpSession, u *acp.Update) bool {
	switch u.Kind {
	case acp.UserChunk:
		// OMP put a note into the running conversation.
		a.mu.Lock()
		active := s.Active
		a.mu.Unlock()
		if text := strings.TrimSpace(u.Content.Text()); active && text != "" {
			a.hub.emit("session.notice", s.ID, obj{"level": "info", "message": text, "source": a.cli.name})
		}
		return false
	case acp.PlanUpdate:
		if ompReminder(s.plan, u.Entries) {
			return false
		}
		s.plan = u.Entries // only the reader of OMP's output uses it
	case acp.ToolUpdate:
		a.mu.Lock()
		active, call := s.Active, s.call(u.ID)
		a.mu.Unlock()
		if agents := ompSubagents(u.RawOutput); active && len(agents) > 0 {
			a.hub.emit("session.subagent.updated", s.ID, obj{"assistantMessageID": call.message, "id": u.ID, "agents": agents})
		}
	}
	return true
}

// ompNotified reads retries and compactions, which ACP has no words for.
func ompNotified(a *acpAdapter, method string, params json.RawMessage) {
	var p struct {
		SessionID    string  `json:"sessionId"`
		Attempt      float64 `json:"attempt"`
		DelayMs      float64 `json:"delayMs"`
		ErrorMessage string  `json:"errorMessage"`
		Success      bool    `json:"success"`
		FinalError   string  `json:"finalError"`
		Reason       string  `json:"reason"`
		Action       string  `json:"action"`
		Aborted      bool    `json:"aborted"`
	}
	_ = acp.Decode(params, &p)
	if p.SessionID == "" {
		return
	}
	sid, _ := a.publicSession(p.SessionID)
	failure := strings.TrimSpace(p.ErrorMessage)
	switch method {
	case "_omp/retry/start":
		a.hub.emit("session.retry.scheduled", sid, obj{
			"attempt": p.Attempt,
			"at":      float64(time.Now().UnixMilli() + int64(p.DelayMs)),
			"error":   obj{"message": clippedText(p.ErrorMessage, 300)},
		})
	case "_omp/retry/end":
		if final := strings.TrimSpace(p.FinalError); p.Success {
			a.hub.emit("session.step.started", sid, obj{})
		} else if final != "" {
			a.hub.emit("session.step.failed", sid, obj{"error": obj{"message": clippedText(final, 512)}})
		}
	case "_omp/compaction/start":
		reason := p.Reason
		if reason == "" {
			reason = p.Action
		}
		a.hub.emit("session.compaction.started", sid, obj{"reason": reason})
	case "_omp/compaction/end":
		if p.Aborted && failure == "" {
			failure = "컴팩션이 중단되었습니다."
		}
		if failure != "" {
			a.hub.emit("session.compaction.failed", sid, obj{"reason": p.Action, "error": obj{"message": clippedText(failure, 300)}})
		} else {
			a.hub.emit("session.compaction.ended", sid, obj{"reason": p.Action})
		}
	}
}

func ompRoutes(a *acpAdapter) {
	registerAdapterRoute(a.mux, "GET", "/api/plugin", func(w http.ResponseWriter, r *http.Request) {
		params := obj{}
		if dir := r.URL.Query().Get("location[directory]"); dir != "" {
			params["cwd"] = dir
		} else if dir := r.URL.Query().Get("cwd"); dir != "" {
			params["cwd"] = dir
		}
		var res obj
		if err := a.call(r.Context(), "_omp/extensions", params, &res); err != nil {
			writeWrappedJSON(w, []any{})
			return
		}
		writeWrappedJSON(w, normalizeOMPExtensions(rows(res["extensions"])))
	})
	registerAdapterRoute(a.mux, "POST", "/api/plugin/toggle", func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		providerID := strings.TrimSpace(str(body["providerId"]))
		if providerID == "" {
			http.Error(w, "providerId required", http.StatusBadRequest)
			return
		}
		enabled, _ := body["enabled"].(bool)
		var res obj
		if err := a.call(r.Context(), "_omp/extensions/toggle", obj{"providerId": providerID, "enabled": enabled}, &res); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeWrappedJSON(w, res)
	})
	registerAdapterRoute(a.mux, "GET", "/api/usage/quota", func(w http.ResponseWriter, r *http.Request) {
		var res struct {
			Reports []any `json:"reports"`
		}
		_ = a.call(r.Context(), "_omp/usage", obj{}, &res)
		writeWrappedJSON(w, obj{"reports": nonNilSlice(res.Reports)})
	})

	registerAdapterRoute(a.mux, "POST", "/api/session/{id}/speed", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		s := a.getOrLoadSessionState(sid)
		if s == nil {
			http.NotFound(w, r)
			return
		}
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		tier := strings.ToLower(strings.TrimSpace(str(body["tier"])))
		var cmd string
		switch tier {
		case "fast":
			cmd = "/fast"
		case "ultrafast":
			cmd = "/ultrafast"
		case "standard", "off", "normal":
			tier = "standard"
			cmd = "/fast off"
		default:
			http.Error(w, "tier must be standard, fast, or ultrafast", http.StatusBadRequest)
			return
		}
		release, ok := a.claim(w, s) // it is a prompt as well
		if !ok {
			return
		}
		defer release()
		if err := a.ensureLoaded(r.Context(), s); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		var res obj
		if err := a.call(r.Context(), "session/prompt", acp.PromptParams{SessionID: s.nativeID(), Prompt: []acp.Block{acp.Text(cmd)}}, &res); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeWrappedJSON(w, obj{
			"ok":     true,
			"tier":   tier,
			"result": res,
		})
	})
}

func normalizeOMPExtensions(raw []any) []obj {
	out := make([]obj, 0, len(raw))
	for _, item := range raw {
		e := object(item)
		if e == nil {
			continue
		}
		id := str(e["id"])
		if id == "" {
			id = str(e["providerId"])
		}
		if id == "" {
			id = str(e["name"])
		}
		if id == "" {
			continue
		}
		providerID := str(e["providerId"])
		if providerID == "" {
			providerID = id
		}
		name := str(e["name"])
		if name == "" {
			name = id
		}
		enabled := true
		if v, ok := e["enabled"].(bool); ok {
			enabled = v
		} else if v, ok := e["disabled"].(bool); ok {
			enabled = !v
		}
		out = append(out, obj{
			"id":          id,
			"providerId":  providerID,
			"name":        name,
			"enabled":     enabled,
			"source":      str(e["source"]),
			"description": str(e["description"]),
		})
	}
	return out
}
