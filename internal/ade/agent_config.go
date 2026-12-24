package ade

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"ez-code/internal/acp"
)

var errAgentSelection = errors.New("Provider가 선택한 모델과 모드의 적용을 확인하지 못했습니다. 세션 설정을 다시 선택하세요.")

func rejectAgentSelection(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnprocessableEntity)
	writeJSON(w, obj{"message": errAgentSelection.Error()})
}

func (s agentSettings) matches(input obj) bool {
	want := object(input["selection"])
	return (str(want["agent"]) == "" || want["agent"] == s.mode) &&
		(str(want["model"]) == "" || want["model"] == s.model) &&
		(str(want["variant"]) == "" || want["variant"] == s.thinking)
}

// acpChoice is what the user can choose in a session and what is chosen. The
// agent offers it as the option called id or, before there were options, by a
// method of its own. One that has neither is filled in for the Daemon, which
// asks every session for a model and a mode.
type acpChoice struct {
	id, method string
	current    string
	options    []string
	names      map[string]string // what the agent calls the models (see modelID)
}

func (c acpChoice) offered() bool { return c.id != "" || c.method != "" }

// acpChoices are the model, the mode and the thinking level.
type acpChoices map[string]acpChoice

func (a *acpAdapter) choices(from acp.Session) acpChoices {
	c := acpChoices{}
	offer := func(key string, choice acpChoice, values []string) {
		if c[key].offered() {
			return
		}
		if key == "model" {
			choice.current = a.modelID(choice.current)
		}
		for _, value := range values {
			name := value
			if key == "model" {
				value = a.modelID(value)
			}
			if value != "" && !slices.Contains(choice.options, value) {
				choice.options = append(choice.options, value)
				if name != value {
					if choice.names == nil {
						choice.names = map[string]string{}
					}
					choice.names[value] = name
				}
			}
		}
		c[key] = choice
	}
	for _, option := range from.ConfigOptions {
		key := cmp.Or(option.Category, option.ID)
		if key == "thought_level" {
			key = "thinking"
		}
		offer(key, acpChoice{id: option.ID, current: option.Current}, option.Options)
	}
	if len(from.Models.Available) > 0 {
		offer("model", acpChoice{method: "session/set_model", current: from.Models.Current}, from.Models.Available)
	}
	if len(from.Modes.Available) > 0 {
		offer("mode", acpChoice{method: "session/set_mode", current: from.Modes.Current}, from.Modes.Available)
	}
	if a.plain() {
		offer("model", acpChoice{current: "default"}, []string{"default"})
		offer("mode", acpChoice{current: "default"}, []string{"default"})
	}
	return c
}

// modelID puts whose models they are in front of a plain agent's model names.
// OMP does that itself, but for the ones it knows no provider of.
func (a *acpAdapter) modelID(name string) string {
	if name == "" || !a.plain() && strings.Contains(name, "/") {
		return name
	}
	return cmp.Or(a.cli.vendor, a.cfg.ID) + "/" + name
}

// with takes over the options an agent has reported anew. What it offers in
// another way is not among them.
func (c acpChoices) with(options acpChoices) acpChoices {
	for key, choice := range c {
		if choice.method != "" && options[key].id == "" {
			options[key] = choice
		}
	}
	return options
}

func (c acpChoices) chosen(key, value string) acpChoices {
	out := maps.Clone(c)
	choice := out[key]
	choice.current = value
	out[key] = choice
	return out
}

func (c acpChoices) allows(key, value string) bool {
	return value != "" && slices.Contains(c[key].options, value)
}

// ACP reports a fresh set of options with every selection. Changing the
// model can change the legal thinking levels, and changing mode can change
// the active model. Verify the complete result before acknowledging a change.
func (a *acpAdapter) selectConfig(ctx context.Context, sid string, c acpChoices, want agentSettings) (acpChoices, error) {
	if want.review && want.mode != "plan" {
		return nil, errAgentSelection
	}
	type choice struct{ key, value string }
	status := []choice{{"mode", want.mode}, {"model", want.model}}
	if c["mode"].method != "" {
		// Such an agent does not say with the new model which mode it is in, so
		// the mode is set after it, and again if it seems to be right.
		status = []choice{{"model", want.model}, {"mode", want.mode}}
	}
	moved := false
	if want.thinking != "" {
		status = append(status, choice{"thinking", want.thinking})
	}
	for _, v := range status {
		if !c.allows(v.key, v.value) {
			return nil, errAgentSelection
		}
		if c[v.key].current == v.value && !(moved && v.key == "mode") {
			continue
		}
		moved = true
		var err error
		if c, err = a.setChoice(ctx, sid, c, v.key, v.value); err != nil {
			return nil, errAgentSelection
		}
		if c[v.key].current != v.value {
			return nil, errAgentSelection
		}
	}
	for _, v := range status {
		if !c.allows(v.key, v.value) || c[v.key].current != v.value {
			return nil, errAgentSelection
		}
	}
	return c, nil
}

// How long the agent has to confirm a choice.
var acpChoiceLimit = 20 * time.Second

// setChoice asks the agent for one choice and returns all as they are then.
func (a *acpAdapter) setChoice(ctx context.Context, sid string, c acpChoices, key, value string) (acpChoices, error) {
	ctx, cancel := context.WithTimeout(ctx, acpChoiceLimit)
	defer cancel()
	name := cmp.Or(c[key].names[value], value)
	switch c[key].method {
	case "session/set_model":
		err := a.call(ctx, "session/set_model", acp.SetModelParams{SessionID: sid, ModelID: name}, nil)
		return c.chosen(key, value), err
	case "session/set_mode":
		err := a.call(ctx, "session/set_mode", acp.SetModeParams{SessionID: sid, ModeID: name}, nil)
		return c.chosen(key, value), err
	}
	var set acp.Session
	err := a.call(ctx, "session/set_config_option", acp.SetConfigParams{SessionID: sid, ConfigID: cmp.Or(c[key].id, key), Value: name}, &set)
	return c.with(a.choices(set)), err
}

func (a *acpAdapter) closeUnconfirmed(sid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = a.close(ctx, sid)
}

// adopt takes the choices of a prompt for a session whose own are not known
// yet: the agent listed it, and nobody has opened it here.
func (a *acpAdapter) adopt(s *acpSession, selection obj) *acpSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	live := a.sessions[s.ID]
	if live == nil {
		return s
	}
	live.Agent = cmp.Or(live.Agent, str(selection["agent"]))
	live.Model = cmp.Or(live.Model, str(selection["model"]))
	live.Thinking = cmp.Or(live.Thinking, str(selection["variant"]))
	out := *live
	return &out
}

// load has the agent open a stored session.
func (a *acpAdapter) load(ctx context.Context, want agentSettings, servers []acp.MCPServer) (acpChoices, error) {
	var opened acp.Session
	loaded := a.history.replay(want.native)
	err := a.call(ctx, "session/load", acp.SessionParams{SessionID: want.native, Cwd: want.dir, MCPServers: servers}, &opened)
	loaded(err)
	return a.choices(opened), err
}

// An acpLoad is a session/load the agent has not answered yet.
type acpLoad struct {
	use  bool // the session stays open
	done chan struct{}
	err  error
}

// openSession has a session loaded that is not: to use it, or only to have its
// conversation repeated. In the second case it gets no tools of ours and is
// closed again, if the agent can do that. The agent repeats the conversation
// whether or not somebody still waits for it, and would repeat it twice in one
// if it were asked again meanwhile. So the load goes on without who wanted it,
// and the next one waits for the same.
func (a *acpAdapter) openSession(ctx context.Context, s *acpSession, use bool) error {
	for {
		a.mu.Lock()
		live := a.sessions[s.ID]
		if live == nil || live.Loaded {
			a.mu.Unlock()
			return nil
		}
		l := live.loading
		if l == nil {
			l = &acpLoad{use: use || a.plain() && a.can.Session.Close == nil, done: make(chan struct{})}
			live.loading = l
			go a.finishLoad(live, l, live.settings())
		}
		a.mu.Unlock()
		select {
		case <-l.done:
		case <-ctx.Done():
			return ctx.Err()
		}
		if l.err != nil || !use || l.use {
			return l.err
		}
	}
}

func (a *acpAdapter) finishLoad(live *acpSession, l *acpLoad, want agentSettings) {
	ctx, servers, key := context.Background(), []acp.MCPServer{}, ""
	if l.use {
		servers, key = a.sessionServers(want.dir, live.ID)
	}
	c, err := a.load(ctx, want, servers)
	if err == nil && !l.use {
		a.closeUnconfirmed(want.native)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil && l.use {
		live.Loaded, live.options = true, c
		live.toolKey, key = key, live.toolKey
	}
	a.tools.forget(key) // of a load that failed, or of the one before
	if err == nil && a.plain() {
		live.Model, live.Agent, live.Thinking = cmp.Or(live.Model, c["model"].current), cmp.Or(live.Agent, c["mode"].current), cmp.Or(live.Thinking, c["thinking"].current)
	}
	live.loading, l.err = nil, err
	close(l.done)
}

// configure keeps every other change of the session's choices out until the
// returned function is called.
func (a *acpAdapter) configure(ctx context.Context, s *acpSession) (done func(), err error) {
	a.mu.Lock()
	live := a.sessions[s.ID]
	if live == nil {
		a.mu.Unlock()
		return nil, errAgentSelection
	}
	if live.configuring == nil {
		live.configuring = make(chan struct{}, 1)
	}
	turn := live.configuring
	a.mu.Unlock()
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A partially applied change must not be mistaken for the old, confirmed
// state. Clear the snapshot before making the RPC. A retry after a failure
// must get new confirmation, including for the restored model.
func (a *acpAdapter) applyConfig(ctx context.Context, s *acpSession, change bool) error {
	done, err := a.configure(ctx, s)
	if err != nil {
		return err
	}
	defer done()
	if err := a.openSession(ctx, s, true); err != nil {
		return err
	}
	a.mu.Lock()
	live := a.sessions[s.ID]
	if live == nil || live.run != nil && change {
		a.mu.Unlock()
		return errAgentSelection
	}
	want := s.settings()
	if !change {
		want = live.settings()
	}
	c := live.options
	live.options = nil
	a.mu.Unlock()
	if c == nil && a.plain() {
		// Loaded, but the last mutation failed or lacked an acknowledgement:
		// every choice has to be made again.
		a.mu.Lock()
		c = a.choices(a.catalog.Session)
		a.mu.Unlock()
		for key, choice := range c {
			if choice.offered() {
				c = c.chosen(key, "")
			}
		}
	} else if c == nil {
		if c, err = a.setChoice(ctx, want.native, nil, "model", want.model); err != nil {
			return errAgentSelection
		}
	}
	if a.plain() {
		want.model, want.mode = cmp.Or(want.model, c["model"].current), cmp.Or(want.mode, c["mode"].current)
	} else if want.model == "" && !change {
		want.model = c["model"].current
	}
	c, err = a.selectConfig(ctx, want.native, c, want)
	if err != nil {
		return err
	}
	if a.plain() {
		want.thinking = c["thinking"].current
	}
	if change {
		if err := a.store.saveSettings(ctx, want); err != nil {
			return err
		}
	}
	a.mu.Lock()
	if a.sessions[s.ID] != live {
		a.mu.Unlock()
		return errAgentSelection
	}
	live.options = c
	live.Model, live.Agent, live.Thinking = want.model, want.mode, want.thinking
	if change {
		live.UpdatedMs = time.Now().UnixMilli()
	}
	a.mu.Unlock()
	if change {
		a.remember(live)
	}
	return nil
}

func (a *acpAdapter) ensureLoaded(ctx context.Context, s *acpSession) error {
	return a.applyConfig(ctx, s, false)
}

func (a *piRPCAdapter) permits(s *piSessionState) bool {
	if s.Agent != "build" && s.Agent != "review" || (s.ReadOnly && s.Agent != "review") {
		return false
	}
	for _, model := range a.models {
		if str(model["providerID"])+"/"+str(model["id"]) != s.Model {
			continue
		}
		if s.Thinking == "" {
			return true
		}
		for _, v := range rows(model["variants"]) {
			if str(object(v)["id"]) == s.Thinking {
				return true
			}
		}
	}
	return false
}

func (w *piRPCWorker) confirm(ctx context.Context, s *piSessionState) (obj, error) {
	st, err := w.call(ctx, obj{"type": "get_state"})
	if err != nil {
		return nil, err
	}
	m := object(st["model"])
	actual := str(m["provider"]) + "/" + str(m["id"])
	if sid := str(st["sessionId"]); sid != "" && sid != s.ID {
		return nil, errAgentSelection
	}
	if s.Model == "" || actual != s.Model || (s.Thinking != "" && str(st["thinkingLevel"]) != s.Thinking) {
		return nil, errAgentSelection
	}
	return st, nil
}

func (a *piRPCAdapter) changeConfig(ctx context.Context, s *piSessionState, model bool) error {
	if !a.permits(s) {
		return errAgentSelection
	}
	a.mu.Lock()
	worker := a.workers[s.ID]
	live := a.sessions[s.ID]
	if live == nil || live.Active {
		a.mu.Unlock()
		return errAgentSelection
	}
	a.mu.Unlock()
	// A worker with the wrong tool set or with a partially applied model
	// cannot be reused. Next start uses the last successfully saved choice.
	discard := func() {
		if worker == nil {
			return
		}
		a.mu.Lock()
		if a.workers[s.ID] == worker {
			delete(a.workers, s.ID)
		}
		a.mu.Unlock()
		worker.proc.stop()
	}
	if model {
		if worker == nil {
			var err error
			worker, err = a.getOrSpawnWorker(ctx, s)
			if err != nil {
				return err
			}
		} else {
			prov, mid := splitModelID(s.Model)
			if _, err := worker.call(ctx, obj{"type": "set_model", "provider": prov, "modelId": mid}); err != nil {
				discard()
				return err
			}
			if s.Thinking != "" {
				if _, err := worker.call(ctx, obj{"type": "set_thinking_level", "level": s.Thinking}); err != nil {
					discard()
					return err
				}
			}
			if _, err := worker.confirm(ctx, s); err != nil {
				discard()
				return err
			}
		}
	} else if worker != nil && worker.readOnly != (s.Agent == "review") {
		discard()
	}
	if err := a.store.saveSettings(ctx, s.settings()); err != nil {
		discard()
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions[s.ID] != live {
		return errAgentSelection
	}
	live.Model, live.Agent, live.Thinking = s.Model, s.Agent, s.Thinking
	live.UpdatedMs = time.Now().UnixMilli()
	return nil
}
