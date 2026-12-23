package ade

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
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

type acpChoice struct {
	current string
	options []string
}

type acpChoices map[string]acpChoice

func acpOptions(v obj) acpChoices {
	c := acpChoices{}
	for _, item := range rows(v["configOptions"]) {
		option := object(item)
		key := str(option["id"])
		choice := acpChoice{current: str(option["currentValue"])}
		for _, raw := range rows(option["options"]) {
			if val := str(object(raw)["value"]); val != "" && !slices.Contains(choice.options, val) {
				choice.options = append(choice.options, val)
			}
		}
		c[key] = choice
	}
	return c
}

func (c acpChoices) allows(key, value string) bool {
	return value != "" && slices.Contains(c[key].options, value)
}

// ACP reports a fresh set of options with every selection. Changing the
// model can change the legal thinking levels, and changing mode can change
// the active model. Verify the complete result before acknowledging a change.
func (a *ompACPAdapter) selectConfig(ctx context.Context, sid string, c acpChoices, want agentSettings) (acpChoices, error) {
	if want.review && want.mode != "plan" {
		return nil, errAgentSelection
	}
	status := []struct{ key, value string }{{"mode", want.mode}, {"model", want.model}}
	if want.thinking != "" {
		status = append(status, struct{ key, value string }{"thinking", want.thinking})
	}
	for _, v := range status {
		if !c.allows(v.key, v.value) {
			return nil, errAgentSelection
		}
		if c[v.key].current == v.value {
			continue
		}
		res, err := a.callRPC(ctx, "session/set_config_option", obj{"sessionId": sid, "configId": v.key, "value": v.value})
		if err != nil {
			return nil, errAgentSelection
		}
		c = acpOptions(res)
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

func (a *ompACPAdapter) closeUnconfirmed(sid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = a.callRPC(ctx, "session/close", obj{"sessionId": sid})
}

// A partially applied change must not be mistaken for the old, confirmed
// state. Clear the snapshot before making the RPC. A retry after a failure
// must get new confirmation, including for the restored model.
func (a *ompACPAdapter) applyConfig(ctx context.Context, s *ompSessionState, change bool) error {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.Lock()
	live := a.sessions[s.ID]
	if live == nil || live.Active && change {
		a.mu.Unlock()
		return errAgentSelection
	}
	want := s.settings()
	if !change {
		want = live.settings()
	}
	c, loaded := live.options, live.Loaded
	live.options = nil
	a.mu.Unlock()
	var err error
	if !loaded {
		servers, key := a.sessionServers(want.dir, s.ID)
		res, callErr := a.callRPC(ctx, "session/load", obj{"sessionId": want.native, "cwd": want.dir, "mcpServers": servers})
		if callErr != nil {
			a.tools.forget(key)
			return callErr
		}
		c = acpOptions(res)
		a.mu.Lock()
		live.Loaded = true
		a.tools.forget(live.toolKey)
		live.toolKey = key
		a.mu.Unlock()
	} else if c == nil {
		// Loaded, but the last mutation failed or lacked an acknowledgement.
		res, callErr := a.callRPC(ctx, "session/set_config_option", obj{"sessionId": want.native, "configId": "model", "value": want.model})
		if callErr != nil {
			return errAgentSelection
		}
		c = acpOptions(res)
	}
	if want.model == "" && !change {
		want.model = c["model"].current
	}
	c, err = a.selectConfig(ctx, want.native, c, want)
	if err != nil {
		return err
	}
	if change {
		if err := a.store.saveSettings(ctx, want); err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions[s.ID] != live {
		return errAgentSelection
	}
	live.options = c
	live.Model, live.Agent, live.Thinking = want.model, want.mode, want.thinking
	if change {
		live.UpdatedMs = time.Now().UnixMilli()
	}
	return nil
}

func (a *ompACPAdapter) ensureACPSessionLoaded(ctx context.Context, s *ompSessionState) error {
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
