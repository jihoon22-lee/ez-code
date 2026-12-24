package ade

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

const codexHealthFor = 5 * time.Second

// The Daemon talks to every Provider through the API of OpenCode V2.
func (a *codexAdapter) routes() {
	mux := http.NewServeMux()
	a.mux = mux
	get := func(path string, answer func(*http.Request) any) {
		registerAdapterRoute(mux, "GET", path, func(w http.ResponseWriter, r *http.Request) { writeWrappedJSON(w, answer(r)) })
	}
	registerAdapterRoute(mux, "GET", "/api/info", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), codexHealthFor)
		defer cancel()
		// Any answer will do.
		_, err := a.call(ctx, "thread/loaded/list", obj{"limit": 1})
		if refused := (*codexError)(nil); err != nil && !errors.As(err, &refused) {
			codexRefuse(w, err)
			return
		}
		writeWrappedJSON(w, obj{"version": a.version, "protocol": protocolCodex})
	})
	get("/api/model", func(r *http.Request) any {
		a.refresh(r.Context())
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.catalog.models
	})
	get("/api/agent", func(*http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		agents := []obj{}
		for _, mode := range a.catalog.modes {
			agents = append(agents, obj{"id": mode, "name": codexModeNames[mode], "description": codexModeEffects[mode], "mode": "primary", "hidden": false})
		}
		return agents
	})
	registerAdapterRoute(mux, "GET", "/api/config", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		model := a.catalog.defaultModel
		a.mu.Unlock()
		writeAdapterConfig(w, model, true)
	})
	get("/api/session/active", func(*http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		active := obj{}
		for id, t := range a.threads {
			if t.turn != "" || t.starting {
				active[id] = obj{"type": "busy"}
			}
		}
		return active
	})
	get("/api/usage/quota", func(r *http.Request) any { return obj{"reports": a.quota(r.Context())} })
	for _, path := range []string{"permission/saved", "experimental/job", "project", "command", "skill", "mcp", "plugin", "session/{id}/inbox"} {
		get("/api/"+path, func(*http.Request) any { return []any{} })
	}
	// The Daemon does not end a Provider or let go of a Project over these
	// without a word.
	get("/api/shell", func(*http.Request) any {
		a.mu.Lock()
		defer a.mu.Unlock()
		shells := []obj{}
		for _, t := range a.threads {
			for _, i := range t.commands() {
				if t.log.turn(i.turn).running() {
					continue
				}
				input := object(object(i.part["state"])["input"])
				shells = append(shells, obj{"id": i.id, "status": "running", "command": input["command"],
					"cwd": cmp.Or(str(input["workdir"]), t.dir), "metadata": obj{"sessionID": t.id}})
			}
		}
		return shells
	})
	for path, kind := range map[string]string{"permission/request": "permission", "form": "form"} {
		get("/api/"+path, func(r *http.Request) any { return a.attn.list(kind, r.URL.Query().Get("location[directory]")) })
	}

	registerAdapterRoute(mux, "GET", "/api/session", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		dir := query.Get("directory")
		if dir == "" {
			dir = query.Get("location[directory]")
		}
		if dir == "" {
			http.Error(w, "directory required", http.StatusBadRequest)
			return
		}
		a.store.mutations.Lock()
		defer a.store.mutations.Unlock()
		list, err := a.list(r.Context(), dir)
		if err != nil {
			codexRefuse(w, err)
			return
		}
		writeWrappedJSON(w, list)
	})
	registerAdapterRoute(mux, "POST", "/api/session", a.startSession)
	registerAdapterRoute(mux, "POST", "/api/session/{id}/prompt", func(w http.ResponseWriter, r *http.Request) { a.prompt(w, r, false) })
	registerAdapterRoute(mux, "POST", "/api/session/{id}/command", func(w http.ResponseWriter, r *http.Request) { a.prompt(w, r, true) })

	a.route("GET", "", func(w http.ResponseWriter, r *http.Request, t *codexThread, _ obj) error {
		a.mu.Lock()
		read, dir := t.read, t.dir
		a.mu.Unlock()
		if !read {
			// Usage is not to count the messages a copy brought along.
			_, _ = a.ask(r.Context(), t.id, dir)
		}
		writeWrappedJSON(w, a.viewOf(t))
		return nil
	})
	a.route("PATCH", "", func(w http.ResponseWriter, r *http.Request, t *codexThread, body obj) error {
		title := strings.TrimSpace(str(body["title"]))
		if title != "" {
			if err := a.rename(r.Context(), t, title); err != nil {
				return err
			}
		}
		a.mu.Lock()
		// ez-code's own notes. Codex has no rules of this kind.
		if v := rows(body["permissions"]); v != nil {
			t.permissions = v
		}
		if v := object(body["metadata"]); v != nil {
			t.metadata = v
		}
		a.mu.Unlock()
		view := a.viewOf(t)
		if title != "" {
			a.hub.emit("session.updated", t.id, obj{"title": title, "info": view})
		}
		writeWrappedJSON(w, view)
		return nil
	})
	a.route("DELETE", "", func(w http.ResponseWriter, r *http.Request, t *codexThread, _ obj) error {
		if err := a.idle(t); err != nil {
			return err
		}
		if _, err := a.call(r.Context(), "thread/delete", obj{"threadId": t.id}); err != nil {
			return err
		}
		a.mu.Lock()
		a.forget(t.id)
		a.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	a.route("POST", "/archive", func(w http.ResponseWriter, r *http.Request, t *codexThread, _ obj) error {
		return a.archive(r.Context(), w, t, "thread/archive", true)
	})
	a.route("POST", "/restore", func(w http.ResponseWriter, r *http.Request, t *codexThread, _ obj) error {
		return a.archive(r.Context(), w, t, "thread/unarchive", false)
	})
	a.route("POST", "/model", func(w http.ResponseWriter, r *http.Request, t *codexThread, body obj) error {
		ref := object(body["model"])
		want := t.settingsNow(a)
		want.model, want.thinking = str(ref["providerID"])+"/"+str(ref["id"]), str(ref["variant"])
		if err := a.choose(r.Context(), t, want); err != nil {
			return err
		}
		a.hub.emit("session.model.selected", t.id, obj{"model": ref})
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	a.route("POST", "/agent", func(w http.ResponseWriter, r *http.Request, t *codexThread, body obj) error {
		want := t.settingsNow(a)
		want.mode = str(body["agent"])
		if err := a.choose(r.Context(), t, want); err != nil {
			return err
		}
		a.hub.emit("session.agent.selected", t.id, obj{"agent": want.mode})
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	a.route("POST", "/fork", func(w http.ResponseWriter, r *http.Request, t *codexThread, _ obj) error {
		if err := a.idle(t); err != nil {
			return err
		}
		if err := a.open(r.Context(), t); err != nil {
			return err
		}
		copied, err := a.create(r.Context(), t.dir, t.settingsNow(a), t)
		if err != nil {
			return err
		}
		// The copy keeps the first message, and with it the same title.
		a.mu.Lock()
		title := t.title() + " (분기)"
		a.mu.Unlock()
		if err := a.rename(r.Context(), copied, title); err != nil {
			_, _ = a.logs.Write([]byte("[ez-code] codex fork title: " + err.Error() + "\n"))
		}
		view := a.viewOf(copied)
		a.hub.emit("session.created", copied.id, obj{"info": view})
		writeWrappedJSON(w, view)
		return nil
	})
	a.route("POST", "/compact", func(w http.ResponseWriter, r *http.Request, t *codexThread, _ obj) error {
		if err := a.idle(t); err != nil {
			return err
		}
		if err := a.open(r.Context(), t); err != nil {
			return err
		}
		if err := a.compact(r.Context(), t); err != nil {
			return err
		}
		writeWrappedJSON(w, obj{"status": "started"})
		return nil
	})

	// The rest must not wait for a request that changes the thread.
	registerAdapterRoute(mux, "POST", "/api/session/{id}/interrupt", func(w http.ResponseWriter, r *http.Request) {
		t := a.session(w, r)
		if t == nil {
			return
		}
		a.mu.Lock()
		// What is about to start is stopped as soon as it has.
		t.stop = t.starting || t.turn == "" && t.compacting != ""
		a.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), codexStopFor)
		defer cancel()
		if err := a.halt(ctx, t); err != nil {
			codexRefuse(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	history := func(w http.ResponseWriter, r *http.Request) {
		if t := a.session(w, r); t != nil {
			items, err := a.history(r.Context(), t)
			serveAgentHistory(w, r, items, err)
		}
	}
	registerAdapterRoute(mux, "GET", "/api/session/{id}/message", history)
	registerAdapterRoute(mux, "GET", "/api/session/{id}/message/{msgID}", history)
	registerAdapterRoute(mux, "GET", "/api/session/{id}/context", func(w http.ResponseWriter, r *http.Request) {
		if t := a.session(w, r); t != nil {
			a.mu.Lock()
			defer a.mu.Unlock()
			writeWrappedJSON(w, obj{"used": t.used, "limit": t.window})
		}
	})
	answer := func(method, path, kind string, read func(obj) pendingAttentionAnswer) {
		registerAdapterRoute(mux, method, "/api/session/{id}/"+kind+"/{aid}"+path, func(w http.ResponseWriter, r *http.Request) {
			var body obj
			if err := decodeBodyJSON(r, &body); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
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

var codexModeNames = map[string]string{
	codexDefault: "기본", codexPlan: "계획", codexReadOnly: "읽기 전용", codexWorkspace: "작업 폴더 쓰기",
}

var codexModeEffects = map[string]string{
	codexDefault:   "Codex 설정에 정한 샌드박스와 승인 방식을 따릅니다.",
	codexPlan:      "코드를 바꾸기 전에 계획을 세웁니다. 샌드박스는 Codex 설정을 따르고, 승인은 직접 합니다.",
	codexReadOnly:  "파일을 읽기만 합니다. 쓰기와 네트워크가 필요한 명령은 먼저 묻습니다.",
	codexWorkspace: "작업 폴더의 파일을 묻지 않고 고칩니다. 그 밖의 쓰기와 네트워크가 필요한 명령은 먼저 묻습니다.",
}

func (a *codexAdapter) session(w http.ResponseWriter, r *http.Request) *codexThread {
	id := r.PathValue("id")
	if historyMessageID(id) {
		t, err := a.find(r.Context(), id)
		if err != nil && !codexNotFound(err) {
			codexRefuse(w, err)
			return nil
		}
		if t != nil {
			return t
		}
	}
	http.NotFound(w, r)
	return nil
}

// route serves a request about one session, one at a time for each.
func (a *codexAdapter) route(method, path string, serve func(http.ResponseWriter, *http.Request, *codexThread, obj) error) {
	registerAdapterRoute(a.mux, method, "/api/session/{id}"+path, func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if err := decodeBodyJSON(r, &body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		t := a.session(w, r)
		if t == nil {
			return
		}
		if method != http.MethodGet {
			t.op.Lock()
			defer t.op.Unlock()
		}
		if err := serve(w, r, t, body); err != nil {
			codexRefuse(w, err)
		}
	})
}

var (
	errCodexBusy       = errors.New("실행 중인 세션입니다. 실행한 명령이나 보조 에이전트가 끝난 뒤 다시 시도하세요.")
	errCodexBackground = errors.New("백그라운드에서 실행 중인 명령이 있습니다. 명령이 끝나거나 세션을 중단한 뒤 다시 시도하세요.")
)

// codexRefuse answers in the form in which the Daemon passes a reason on to the
// user.
func codexRefuse(w http.ResponseWriter, err error) {
	if errors.Is(err, errAgentSelection) {
		rejectAgentSelection(w)
		return
	}
	status, reason := codexRefusal(err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSON(w, obj{"message": reason})
}

func codexRefusal(err error) (int, string) {
	refused := (*codexError)(nil)
	if errors.Is(err, errCodexBusy) || errors.Is(err, errCodexBackground) || errors.Is(err, errCodexStop) || errors.As(err, &refused) {
		return http.StatusConflict, codexReason(err)
	}
	return http.StatusBadGateway, err.Error()
}

func codexReason(err error) string {
	if strings.Contains(err.Error(), "already has an active writer") {
		return "이 대화는 다른 Codex에서 열려 있습니다. 그쪽을 닫고 다시 시도하세요."
	}
	return clippedText(terminalText(err.Error()), 500)
}

func (a *codexAdapter) idle(t *codexThread) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy(t)
}

func (a *codexAdapter) viewOf(t *codexThread) obj {
	a.mu.Lock()
	defer a.mu.Unlock()
	return t.view()
}

func (t *codexThread) settingsNow(a *codexAdapter) agentSettings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return t.settings()
}

// The user can change the model in their own configuration at any time.
const codexCatalogFor = 5 * time.Second

func (a *codexAdapter) refresh(ctx context.Context) {
	a.mu.Lock()
	old := time.Since(a.catalog.read) > codexCatalogFor
	a.mu.Unlock()
	if old {
		if err := a.discover(ctx); err != nil {
			_, _ = a.logs.Write([]byte("[ez-code] codex model catalog: " + err.Error() + "\n"))
		}
	}
}

// accepts reports whether a session can run with these settings. An existing
// thread stays with the model provider it was made with.
func (a *codexAdapter) accepts(want agentSettings, provider string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !slices.Contains(a.catalog.modes, want.mode) {
		return errAgentSelection
	}
	if want.model == "" && want.thinking == "" {
		return nil
	}
	if from, _ := splitModelID(want.model); provider != "" && from != provider {
		return errAgentSelection
	}
	for _, m := range a.catalog.models {
		if str(m["providerID"])+"/"+str(m["id"]) != want.model {
			continue
		}
		efforts, _ := m["variants"].([]obj)
		if want.thinking == "" || slices.ContainsFunc(efforts, func(v obj) bool { return v["id"] == want.thinking }) {
			return nil
		}
	}
	return errAgentSelection
}

// choose sets what the next turn runs with.
func (a *codexAdapter) choose(ctx context.Context, t *codexThread, want agentSettings) error {
	a.mu.Lock()
	provider, now, running := t.provider, t.settings(), t.turn != ""
	a.mu.Unlock()
	if now == want {
		return nil
	}
	if running {
		return errCodexBusy // it would show what the run does not have
	}
	check := want
	if want.model == now.model && want.thinking == now.thinking {
		// The model may have left the catalog since. That is no reason to
		// keep a session from having fewer rights.
		check.model, check.thinking = "", ""
	}
	if err := a.accepts(check, provider); err != nil {
		return err
	}
	if err := a.store.saveSettings(ctx, want); err != nil {
		return err
	}
	a.mu.Lock()
	t.model, t.mode, t.effort = want.model, want.mode, want.thinking
	a.mu.Unlock()
	return nil
}

func (a *codexAdapter) startSession(w http.ResponseWriter, r *http.Request) {
	var body obj
	if err := decodeBodyJSON(r, &body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	dir := str(object(body["location"])["directory"])
	if dir == "" {
		http.Error(w, "directory required", http.StatusBadRequest)
		return
	}
	metadata := object(body["metadata"])
	if metadata["ezCodeReadOnlyReview"] == true {
		http.Error(w, codexNoReview, http.StatusUnprocessableEntity)
		return
	}
	ref := object(body["model"])
	want := agentSettings{mode: str(body["agent"]), thinking: str(ref["variant"])}
	if want.mode == "" {
		want.mode = codexDefault
	}
	if str(ref["id"]) != "" {
		want.model = str(ref["providerID"]) + "/" + str(ref["id"])
	}
	if err := a.accepts(want, ""); err != nil {
		codexRefuse(w, err)
		return
	}
	t, err := a.create(r.Context(), dir, want, nil)
	if err == nil {
		if title := strings.TrimSpace(str(body["title"])); title != "" && title != codexUntitled {
			err = a.rename(r.Context(), t, title)
		}
	}
	if err != nil {
		codexRefuse(w, err)
		return
	}
	a.mu.Lock()
	t.metadata, t.permissions = metadata, rows(body["permissions"])
	view := t.view()
	a.mu.Unlock()
	a.hub.emit("session.created", t.id, obj{"info": view})
	writeWrappedJSON(w, view)
}

func (a *codexAdapter) archive(ctx context.Context, w http.ResponseWriter, t *codexThread, method string, archived bool) error {
	a.mu.Lock()
	done, err := t.archived == archived, error(nil)
	if archived {
		err = a.busy(t)
	}
	a.mu.Unlock()
	if !done {
		if err == nil {
			_, err = a.call(ctx, method, obj{"threadId": t.id})
		}
		if err != nil {
			// The Daemon shows this answer as it is.
			status, reason := codexRefusal(err)
			http.Error(w, reason, status)
			return nil
		}
		a.mu.Lock()
		t.archived = archived
		if archived {
			t.unload()
		}
		a.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *codexAdapter) prompt(w http.ResponseWriter, r *http.Request, command bool) {
	t := a.session(w, r)
	if t == nil {
		return
	}
	var body obj
	if err := decodeBodyJSON(r, &body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	t.op.Lock()
	defer t.op.Unlock()
	a.mu.Lock()
	settings, child, provider := t.settings(), t.parent != "", t.provider
	media := agentMedia{}
	for _, m := range a.catalog.models {
		if str(m["providerID"])+"/"+str(m["id"]) == settings.model {
			media.Image = m["image"] == true
		}
	}
	a.mu.Unlock()
	if from, _ := splitModelID(settings.model); !settings.matches(body) || settings.model != "" && provider != "" && from != provider {
		rejectAgentSelection(w)
		return
	}
	text, files, err := agentPrompt(body, command, media, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if child {
		http.Error(w, "보조 에이전트의 대화에는 메시지를 보낼 수 없습니다. 상위 대화에서 요청하세요.", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	t.starting, t.stop = true, false
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		t.starting, t.stop = false, false
		a.mu.Unlock()
	}()
	id := str(body["id"])
	err = a.open(r.Context(), t)
	if summary := attachmentSummary(body); err == nil && summary != "" && id != "" {
		// Codex keeps the files as text of the message.
		err = a.store.recordLink(r.Context(), t.id, agentMessageLink{public: id, native: id, attachments: summary,
			digest: handoffDigest(strings.TrimSpace(text)), sent: time.Now().UnixMilli()})
	}
	if err == nil {
		input := []obj{}
		if text != "" {
			input = append(input, obj{"type": "text", "text": text})
		}
		for _, f := range files {
			input = append(input, obj{"type": "image", "url": "data:" + str(f["mimeType"]) + ";base64," + str(f["data"])})
		}
		err = a.send(r.Context(), t, id, input)
	}
	if refused := (*codexError)(nil); errors.As(err, &refused) {
		// Not a conflict: that would leave open whether it was delivered.
		a.mu.Lock()
		a.notice(t, "error", codexReason(err), "")
		a.mu.Unlock()
		http.Error(w, codexReason(err), http.StatusBadRequest)
		return
	}
	if err != nil {
		codexRefuse(w, err)
		return
	}
	writeAgentAccepted(w, t.id, body)
}
