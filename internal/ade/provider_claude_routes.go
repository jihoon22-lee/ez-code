package ade

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The Daemon talks to every Provider through the API of OpenCode V2.
func (a *claudeAdapter) routes() {
	mux := http.NewServeMux()
	a.mux = mux
	get := func(path string, answer func(*http.Request) any) {
		registerAdapterRoute(mux, "GET", path, func(w http.ResponseWriter, r *http.Request) { writeWrappedJSON(w, answer(r)) })
	}
	get("/api/info", func(*http.Request) any { return obj{"version": a.version, "protocol": protocolClaude} })
	get("/api/model", func(r *http.Request) any {
		a.refresh(r.Context())
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.catalog.views()
	})
	get("/api/agent", func(*http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		agents := []obj{}
		for _, mode := range a.catalog.modes {
			about := claudeModeEffects[mode]
			if mode == claudeDefault {
				about += " 지금은 ‘" + claudeModeTexts[claudeModeName(a.catalog.mode, "")] + "’입니다. 저장소 설정에 다른 모드가 있으면 새 세션은 그 모드로 시작하고, 바뀐 모드를 표시합니다."
			}
			agents = append(agents, obj{"id": mode, "name": claudeModeTexts[mode], "description": about, "mode": "primary", "hidden": false})
		}
		return agents
	})
	registerAdapterRoute(mux, "GET", "/api/config", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		model := a.catalog.standard
		a.mu.Unlock()
		if model != "" {
			model = claudeProvider + "/" + model
		}
		writeAdapterConfig(w, model, true)
	})
	get("/api/command", func(r *http.Request) any { return a.commandsIn(r.Context(), r.URL.Query().Get("location[directory]")) })
	get("/api/session/active", func(*http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		active := obj{}
		for id, c := range a.chats {
			if c.running() || len(c.held) > 0 {
				active[id] = obj{"type": "busy"}
			}
		}
		return active
	})
	get("/api/usage/quota", func(*http.Request) any { return obj{"reports": a.quota()} })
	for _, path := range []string{"permission/saved", "project", "skill", "mcp", "plugin"} {
		get("/api/"+path, func(*http.Request) any { return []any{} })
	}
	for path, kind := range map[string]string{"permission/request": "permission", "form": "form"} {
		get("/api/"+path, func(r *http.Request) any { return a.attn.list(kind, r.URL.Query().Get("location[directory]")) })
	}
	a.jobRoutes(get)

	registerAdapterRoute(mux, "GET", "/api/session", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		dir := cmp.Or(query.Get("directory"), query.Get("location[directory]"))
		if dir == "" {
			claudeSay(w, http.StatusBadRequest, "directory required")
			return
		}
		list, err := a.list(dir)
		if err != nil {
			claudeRefuse(w, err)
			return
		}
		writeWrappedJSON(w, list)
	})
	registerAdapterRoute(mux, "POST", "/api/session", a.startSession)
	registerAdapterRoute(mux, "POST", "/api/session/{id}/prompt", func(w http.ResponseWriter, r *http.Request) { a.prompt(w, r, false) })
	registerAdapterRoute(mux, "POST", "/api/session/{id}/command", func(w http.ResponseWriter, r *http.Request) { a.prompt(w, r, true) })

	a.route("GET", "", func(w http.ResponseWriter, _ *http.Request, c *claudeChat, _ obj) error {
		writeWrappedJSON(w, a.viewOf(c))
		return nil
	})
	a.route("PATCH", "", a.patch)
	a.route("DELETE", "", func(http.ResponseWriter, *http.Request, *claudeChat, obj) error { return claudeNoDelete })
	a.route("POST", "/model", func(w http.ResponseWriter, r *http.Request, c *claudeChat, body obj) error {
		ref := object(body["model"])
		want := a.settingsOf(c)
		want.model, want.thinking = str(ref["providerID"])+"/"+str(ref["id"]), str(ref["variant"])
		if err := a.choose(r.Context(), c, want); err != nil {
			return err
		}
		a.hub.emit("session.model.selected", c.id, obj{"model": ref})
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	a.route("POST", "/agent", func(w http.ResponseWriter, r *http.Request, c *claudeChat, body obj) error {
		want := a.settingsOf(c)
		want.mode = str(body["agent"])
		if err := a.choose(r.Context(), c, want); err != nil {
			return err
		}
		a.hub.emit("session.agent.selected", c.id, obj{"agent": want.mode})
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	a.route("POST", "/fork", a.fork)

	// The rest must not wait for a request that changes the chat.
	open := func(method, path string, serve func(http.ResponseWriter, *http.Request, *claudeChat)) {
		registerAdapterRoute(mux, method, "/api/session/{id}"+path, func(w http.ResponseWriter, r *http.Request) {
			if c := a.session(w, r); c != nil {
				serve(w, r, c)
			}
		})
	}
	open("POST", "/interrupt", func(w http.ResponseWriter, r *http.Request, c *claudeChat) {
		if err := a.interrupt(c); err != nil {
			claudeRefuse(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	open("POST", "/compact", func(w http.ResponseWriter, _ *http.Request, c *claudeChat) {
		if err := a.compact(c); err != nil {
			claudeRefuse(w, err)
			return
		}
		writeWrappedJSON(w, obj{"status": "started"})
	})
	history := func(w http.ResponseWriter, r *http.Request, c *claudeChat) {
		if q := r.URL.Query(); q.Get("type") == "assistant" && q.Get("order") == "desc" && !q.Has("cursor") {
			if limit, err := strconv.Atoi(q.Get("limit")); err == nil && limit > 0 {
				if items := a.latest(c, limit+1); items != nil {
					serveAgentHistory(w, r, items, nil)
					return
				}
			}
		}
		items, err := a.history(r.Context(), c)
		serveAgentHistory(w, r, items, err)
	}
	open("GET", "/message", history)
	open("GET", "/message/{msgID}", history)
	open("GET", "/inbox", func(w http.ResponseWriter, _ *http.Request, c *claudeChat) {
		a.mu.Lock()
		defer a.mu.Unlock()
		waiting := []obj{}
		// One that is being sent is in both.
		for _, q := range slices.Compact(slices.Concat(c.queue, c.held)) {
			waiting = append(waiting, obj{"id": claudePublic(q.uuid), "sessionID": c.id, "type": "user", "payload": obj{"text": q.written}})
		}
		writeWrappedJSON(w, waiting)
	})
	open("GET", "/context", func(w http.ResponseWriter, _ *http.Request, c *claudeChat) {
		if err := a.sync(c); err != nil {
			claudeRefuse(w, err)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		used, model := c.log.context()
		writeWrappedJSON(w, obj{"used": used, "limit": a.catalog.window(model)})
	})
	registerAdapterRoute(mux, "GET", "/api/experimental/session/{id}/context/usage", func(w http.ResponseWriter, r *http.Request) {
		c := a.session(w, r)
		if c == nil {
			return
		}
		usage, err := a.contextUsage(r.Context(), c)
		if err != nil {
			claudeRefuse(w, err)
			return
		}
		writeWrappedJSON(w, usage)
	})
	answer := func(method, path, kind string, read func(obj) pendingAttentionAnswer) {
		registerAdapterRoute(mux, method, "/api/session/{id}/"+kind+"/{aid}"+path, func(w http.ResponseWriter, r *http.Request) {
			var body obj
			if err := decodeBodyJSON(r, &body); err != nil {
				claudeSay(w, http.StatusBadRequest, "invalid json")
				return
			}
			if !a.attn.reply(r.PathValue("id"), r.PathValue("aid"), kind, read(body)) {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	answer("POST", "/reply", "permission", func(body obj) pendingAttentionAnswer {
		return pendingAttentionAnswer{Action: str(body["decision"])}
	})
	answer("POST", "/reply", "form", func(body obj) pendingAttentionAnswer {
		return pendingAttentionAnswer{Action: "submit", Answers: object(body["answer"])}
	})
	answer("DELETE", "", "form", func(obj) pendingAttentionAnswer { return pendingAttentionAnswer{Action: "reject"} })
}

// jobRoutes are about what goes on beside a chat, and about the folders
// Claude Code works in.
func (a *claudeAdapter) jobRoutes(get func(string, func(*http.Request) any)) {
	get("/api/shell", func(*http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		shells := []obj{}
		for _, id := range slices.Sorted(maps.Keys(a.chats)) {
			c := a.chats[id]
			for _, t := range c.log.sorted() {
				if t.isAgent() || !t.running() {
					continue
				}
				command := t.title
				if call := c.log.calls[t.call]; call != nil {
					command = cmp.Or(str(call.input["command"]), command)
				}
				shells = append(shells, obj{"id": t.id, "status": "running", "command": command, "cwd": c.dir, "metadata": obj{"sessionID": c.id}})
			}
		}
		return shells
	})
	get("/api/experimental/job", func(r *http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		jobs := []obj{}
		if c := a.chats[r.URL.Query().Get("sessionID")]; c != nil {
			for _, t := range c.log.sorted() {
				if !t.isAgent() && t.behind && !t.ambient {
					jobs = append(jobs, c.job(t))
				}
			}
		}
		return jobs
	})
	registerAdapterRoute(a.mux, "POST", "/api/experimental/job/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var p *claudeProcess
		a.mu.Lock()
		for _, c := range a.chats {
			if t := c.log.tasks[id]; t != nil && t.running() {
				p = c.proc
			}
		}
		a.mu.Unlock()
		if p == nil {
			http.NotFound(w, r)
			return
		}
		if _, err := p.ask(r.Context(), obj{"subtype": "stop_task", "task_id": id}); err != nil {
			claudeRefuse(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// A folder that leaves the registry is given up here. These three answer as
	// OpenCode does, without the usual wrapping.
	registerAdapterRoute(a.mux, "GET", "/api/location", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, obj{"directory": a.neutral})
	})
	registerAdapterRoute(a.mux, "GET", "/api/debug/location", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		folders := map[string]bool{}
		for dir := range a.commands {
			folders[dir] = true
		}
		for _, c := range a.chats {
			if c.proc != nil {
				folders[c.dir] = true
			}
		}
		list := []obj{}
		for _, dir := range slices.Sorted(maps.Keys(folders)) {
			list = append(list, obj{"directory": dir})
		}
		writeJSON(w, list)
	})
	registerAdapterRoute(a.mux, "DELETE", "/api/debug/location", func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("location[directory]")
		a.release(time.Now().Add(claudeIdle), dir) // also what was used a moment ago
		a.mu.Lock()
		delete(a.commands, dir)
		held := false
		for _, c := range a.chats {
			held = held || c.dir == dir && (c.proc != nil || c.opening)
		}
		a.mu.Unlock()
		if held {
			claudeRefuse(w, errClaudeBusy)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (a *claudeAdapter) session(w http.ResponseWriter, r *http.Request) *claudeChat {
	if c := a.find(r.PathValue("id")); c != nil {
		return c
	}
	http.NotFound(w, r)
	return nil
}

// route serves a request about one chat, one at a time for each.
func (a *claudeAdapter) route(method, path string, serve func(http.ResponseWriter, *http.Request, *claudeChat, obj) error) {
	registerAdapterRoute(a.mux, method, "/api/session/{id}"+path, func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			claudeSay(w, http.StatusBadRequest, "invalid json")
			return
		}
		c := a.session(w, r)
		if c == nil {
			return
		}
		if method != http.MethodGet {
			c.op.Lock()
			defer c.op.Unlock()
		}
		if err := serve(w, r, c, body); err != nil {
			claudeRefuse(w, err)
		}
	})
}

// claudeRefusal is why something cannot be done, in words for the user: those
// of Claude Code, or ez-code's own.
type claudeRefusal string

func (e claudeRefusal) Error() string { return string(e) }

const (
	errClaudeGone      = claudeRefusal("Claude Code 프로세스가 종료되었습니다.")
	errClaudeStopped   = claudeRefusal("보내기 전에 중단했습니다.")
	errClaudeSlow      = claudeRefusal("Claude Code가 제한 시간 안에 준비되지 않았습니다. SessionStart Hook이나 MCP 서버가 오래 걸리는지 확인하세요.")
	errClaudeDeaf      = claudeRefusal("Claude Code가 입력을 받지 않아 프로세스를 종료했습니다. 다시 보내면 대화를 이어 갑니다.")
	errClaudeDenied    = claudeRefusal("허용하지 않아 명령을 보내지 않았습니다.")
	errClaudeBusy      = claudeRefusal("실행 중인 세션입니다. 끝난 뒤 다시 시도하세요.")
	errClaudeFull      = claudeRefusal("Claude Code 세션은 동시에 8개까지 실행할 수 있습니다. 실행 중인 세션이 끝난 뒤 다시 시도하세요.")
	errClaudeSource    = claudeRefusal("분기할 원래 대화를 찾을 수 없습니다.")
	errClaudeFolder    = claudeRefusal("세션의 폴더를 찾을 수 없습니다.")
	errClaudeElsewhere = claudeRefusal("이 대화는 다른 Claude Code에서 열려 있습니다. 그쪽을 닫고 다시 시도하거나, 이 세션을 분기해 계속하세요.")
	errClaudeMode      = claudeRefusal("Claude Code 설정에 정한 권한 모드를 확인하지 못했습니다. 다시 시도하거나 다른 모드를 고르세요.")
	errClaudeEmpty     = claudeRefusal("대화 이력이 없는 세션입니다. 메시지를 먼저 보내세요.")
	errClaudeCut       = claudeRefusal("Claude Code가 첫 메시지를 저장하기 전에 끝나 이 세션을 이어 갈 수 없습니다. 새 세션을 만들거나 원래 대화를 다시 분기하세요.")
	claudeNoDelete     = claudeRefusal("Claude Code는 대화를 하나씩 삭제하는 기능을 제공하지 않습니다. 오래된 대화는 Claude Code 설정에 따라 정리됩니다.")
	claudeNoReview     = claudeRefusal("Claude Code 세션에는 사용자의 Hook과 MCP 서버가 적용되어 읽기 전용 리뷰로 사용할 수 없습니다.")
	claudeNoUsage      = claudeRefusal("Claude Code가 이 세션에서 실행 중일 때 확인할 수 있습니다. 메시지를 보낸 뒤 다시 확인하세요.")
)

func claudeReason(err error) string { return clippedText(terminalText(err.Error()), 500) }

// claudeSay answers with a reason in the form the Daemon passes on.
func claudeSay(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSON(w, obj{"message": text})
}

func claudeRefuse(w http.ResponseWriter, err error) {
	refused, status := claudeRefusal(""), http.StatusBadGateway
	switch {
	case errors.Is(err, errAgentSelection):
		rejectAgentSelection(w)
		return
	case errors.Is(err, errClaudeEmpty):
		status = http.StatusBadRequest
	case errors.As(err, &refused):
		status = http.StatusConflict
	}
	claudeSay(w, status, claudeReason(err))
}

func (a *claudeAdapter) idle(c *claudeChat) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c.running() || len(c.held) > 0 {
		return errClaudeBusy
	}
	return nil
}

func (a *claudeAdapter) viewOf(c *claudeChat) obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.view(c)
}

func (a *claudeAdapter) settingsOf(c *claudeChat) agentSettings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return c.settings
}

// accepts reports whether a chat can run with these settings. One it already
// has stays, though Claude Code may not offer it any more.
func (a *claudeAdapter) accepts(want, have agentSettings) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if want.mode != have.mode && !slices.Contains(a.catalog.modes, want.mode) {
		return errAgentSelection
	}
	if want.model == have.model && want.thinking == have.thinking {
		return nil
	}
	provider, id := splitModelID(want.model)
	m := a.catalog.model(id)
	if provider != claudeProvider || m == nil || want.thinking != "" && !slices.Contains(m.efforts, want.thinking) {
		return errAgentSelection
	}
	return nil
}

// choose sets what the chat runs with, at once when it runs.
func (a *claudeAdapter) choose(ctx context.Context, c *claudeChat, want agentSettings) error {
	have := a.settingsOf(c)
	if want == have {
		return nil
	}
	err := a.accepts(want, have)
	if err != nil {
		return err
	}
	set := func(s agentSettings) *claudeProcess {
		a.mu.Lock()
		defer a.mu.Unlock()
		c.settings = s
		return c.proc
	}
	if p := set(want); p != nil {
		err = a.adjust(ctx, c, p)
	}
	if err == nil || errors.Is(err, errClaudeGone) {
		err = a.store.saveSettings(ctx, want)
	}
	if err != nil {
		set(have)
	}
	return err
}

func (a *claudeAdapter) startSession(w http.ResponseWriter, r *http.Request) {
	var body obj
	if err := decodeBodyJSON(r, &body); err != nil {
		claudeSay(w, http.StatusBadRequest, "invalid json")
		return
	}
	dir := str(object(body["location"])["directory"])
	if dir == "" {
		claudeSay(w, http.StatusBadRequest, "directory required")
		return
	}
	metadata, ref := object(body["metadata"]), object(body["model"])
	if metadata["ezCodeReadOnlyReview"] == true {
		claudeSay(w, http.StatusUnprocessableEntity, claudeNoReview.Error())
		return
	}
	a.mu.Lock()
	have := agentSettings{mode: claudeDefault}
	if a.catalog.standard != "" {
		have.model = claudeProvider + "/" + a.catalog.standard
	}
	a.mu.Unlock()
	want := have
	want.mode = cmp.Or(str(body["agent"]), want.mode)
	if id := str(ref["id"]); id != "" {
		want.model, want.thinking = str(ref["providerID"])+"/"+id, str(ref["variant"])
	}
	err := a.accepts(want, have)
	var c *claudeChat
	if err == nil {
		c, err = a.create(r.Context(), dir, want, nil)
	}
	if title := strings.TrimSpace(str(body["title"])); err == nil && title != "" && title != claudeUntitled {
		err = a.store.rename(r.Context(), c.id, title)
	}
	if err != nil {
		claudeRefuse(w, err)
		return
	}
	a.mu.Lock()
	c.metadata, c.permissions = metadata, rows(body["permissions"])
	view := a.view(c)
	a.mu.Unlock()
	a.hub.emit("session.created", c.id, obj{"info": view})
	writeWrappedJSON(w, view)
}

// patch takes the name the user gives a chat, and what the Daemon notes on it:
// the rules that keep it in its Project.
func (a *claudeAdapter) patch(w http.ResponseWriter, r *http.Request, c *claudeChat, body obj) error {
	title := strings.TrimSpace(str(body["title"]))
	if title != "" {
		if err := a.store.rename(r.Context(), c.id, title); err != nil {
			return err
		}
	}
	rules, metadata := rows(body["permissions"]), object(body["metadata"])
	a.mu.Lock()
	p, old := c.proc, c.permissions
	if rules != nil {
		c.permissions = rules
	}
	a.mu.Unlock()
	if p != nil && rules != nil {
		// New rules can come while a request waits: they are the user's answer
		// to it, and it goes on right after this.
		if err := a.adjust(r.Context(), c, p); err != nil && !errors.Is(err, errClaudeGone) {
			a.mu.Lock()
			c.permissions = old
			a.mu.Unlock()
			return err
		}
	}
	a.mu.Lock()
	if metadata != nil {
		c.metadata = metadata
	}
	view := a.view(c)
	a.mu.Unlock()
	if title != "" {
		a.hub.emit("session.updated", c.id, obj{"title": title, "info": view})
	}
	writeWrappedJSON(w, view)
	return nil
}

func (a *claudeAdapter) fork(w http.ResponseWriter, r *http.Request, c *claudeChat, _ obj) error {
	if err := a.idle(c); err != nil {
		return err
	}
	if err := a.sync(c); err != nil {
		return err
	}
	a.mu.Lock()
	empty, settings, title := c.draft(), c.settings, a.nameOf(c)+" (분기)"
	a.mu.Unlock()
	if empty {
		return errClaudeEmpty
	}
	copied, err := a.create(r.Context(), a.where(c), settings, c)
	if err != nil {
		return err
	}
	// The copy keeps the first message, and with it the same title.
	if err := a.store.rename(r.Context(), copied.id, title); err != nil {
		a.log("fork title: %v", err)
	}
	view := a.viewOf(copied)
	a.hub.emit("session.created", copied.id, obj{"info": view})
	writeWrappedJSON(w, view)
	return nil
}

// Names for the windows of the account's limits.
var claudeWindows = map[string]string{"five_hour": "5시간", "seven_day": "7일", "seven_day_opus": "7일 · Opus", "seven_day_sonnet": "7일 · Sonnet"}

// quota lists the account's limits as far as a run has told of them. Nobody is
// asked for more.
func (a *claudeAdapter) quota() []obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	reports := []obj{}
	for _, window := range slices.Sorted(maps.Keys(a.limits)) {
		info := a.limits[window]
		report := obj{"provider": claudeProvider, "window": window, "label": cmp.Or(claudeWindows[window], window, "사용 한도")}
		if used, ok := info["utilization"].(float64); ok {
			report["usedPercent"] = used * 100
		} else if info["status"] == "rejected" {
			report["usedPercent"] = 100
		}
		if at, _ := info["resetsAt"].(float64); at > 0 {
			report["resetsAt"] = time.Unix(int64(at), 0).UTC().Format(time.RFC3339)
		}
		reports = append(reports, report)
	}
	return reports
}

// contextUsage is what fills the context, as Claude Code counts it. Only a
// running process knows, and one is not started for that.
func (a *claudeAdapter) contextUsage(ctx context.Context, c *claudeChat) (obj, error) {
	if err := a.sync(c); err != nil {
		return nil, err
	}
	a.mu.Lock()
	p := c.proc
	a.mu.Unlock()
	if p == nil {
		return nil, claudeNoUsage
	}
	now, err := p.ask(ctx, obj{"subtype": "get_context_usage", "detail": "summary"})
	if err != nil {
		return nil, err
	}
	window := obj{"measured": now["totalTokens"], "limit": now["maxTokens"], "model": obj{"providerID": claudeProvider, "id": str(now["model"])}}
	if at := now["autoCompactThreshold"]; at != nil && now["isAutoCompactEnabled"] == true {
		window["compactionTrigger"] = at
	}
	buckets := []obj{}
	for _, v := range rows(now["categories"]) {
		// The others are free, reserved, or not in the context.
		if part := object(v); part["kind"] == "used" {
			buckets = append(buckets, obj{"id": part["id"], "tokens": part["tokens"]})
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	compactions, cache := c.log.cached()
	return obj{"sessionID": c.id, "compacted": compactions > 0, "compactionCount": compactions, "estimatedTotal": now["totalTokens"],
		"window": window, "cache": cache, "buckets": buckets}, nil
}
