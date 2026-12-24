package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// codexPolicy is what a thread runs its turns with. Codex keeps what a turn
// overrides for the turns after it, and for a resumed thread too.
type codexPolicy struct {
	Approval any
	Reviewer string // who decides on approvals: the user, or a model
	Sandbox  obj
	Profile  string // permission profile the user named
	Model    string
	Effort   string
	Plan     bool
}

// codexPolicyOf reads the answer to opening a thread, or its settings; they
// differ in the name of the sandbox.
func codexPolicyOf(p obj, sandbox string) codexPolicy {
	policy := codexPolicy{
		Approval: p["approvalPolicy"], Reviewer: str(p["approvalsReviewer"]), Sandbox: object(p[sandbox]), Model: str(p["model"]),
		Effort: cmp.Or(str(p["effort"]), str(p["reasoningEffort"])),
		Plan:   object(p["collaborationMode"])["mode"] == codexPlan,
	}
	// The profiles with a colon are Codex's own names for a plain sandbox.
	if id := str(object(p["activePermissionProfile"])["id"]); !strings.HasPrefix(id, ":") {
		policy.Profile = id
	}
	return policy
}

func (a *codexAdapter) settled(t *codexThread, settings obj) {
	t.policy = codexPolicyOf(settings, "sandboxPolicy")
}

// codexChange is one setting ez-code changed for its turns: what the thread had
// before and what it was given instead. Only these are ever put back, and only
// while the thread still has what ez-code gave it: what the user changes in a
// terminal is not to be undone.
type codexChange struct {
	Own  any   `json:"own"`
	Sent []any `json:"sent"` // more than one while the last may not have arrived
}

// codexBase has the changes of a thread by the parameter of a turn.
type codexBase map[string]codexChange

// now is a setting as ez-code would send it, or nil when it is not known.
func (p codexPolicy) now(key string) any {
	switch key {
	case "approvalPolicy":
		return p.Approval
	case "approvalsReviewer":
		return codexKnown(p.Reviewer)
	case "effort":
		return codexKnown(p.Effort)
	case "sandboxPolicy":
		if p.Profile != "" {
			return obj{codexProfile: p.Profile}
		}
		if p.Sandbox != nil {
			return p.Sandbox
		}
	}
	return nil
}

func codexKnown(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// codexProfile marks a sandbox that is a permission profile of the user.
const codexProfile = "profile"

// codexSame compares settings. Codex writes out what is off or empty; a
// request may leave it out.
func codexSame(a, b any) bool {
	short := func(v any) string {
		if m := object(v); m != nil {
			m = maps.Clone(m)
			maps.DeleteFunc(m, func(_ string, v any) bool {
				list, isList := v.([]any)
				return v == nil || v == false || v == "restricted" || isList && len(list) == 0
			})
			v = m
		}
		return codexExact(v)
	}
	return short(a) == short(b)
}

var codexSandboxes = map[string]obj{
	codexReadOnly:  {"type": "readOnly", "networkAccess": false},
	codexWorkspace: {"type": "workspaceWrite", "networkAccess": false},
}

// kept is what is left of the changes when a thread is opened again: the
// settings it still has from ez-code. If the user has set any of its rights
// since, all of them stay as they are. They work together: the sandbox from
// before with the approvals chosen for a narrower one could allow more than
// either.
func (b codexBase) kept(now codexPolicy) codexBase {
	out, theirs := codexBase{}, false
	for key, change := range b {
		value := now.now(key)
		same := func(sent any) bool { return codexSame(value, sent) }
		switch {
		case value == nil || slices.ContainsFunc(change.Sent, same):
			out[key] = change
		case key != "effort" && !same(change.Own): // Codex itself can go back to it
			theirs = true
		}
	}
	if theirs {
		maps.DeleteFunc(out, func(key string, _ codexChange) bool { return key != "effort" })
	}
	return out
}

// overrides are the settings a new turn is sent with, so that it runs in the
// mode and with the model chosen for the session. before is what has to be
// remembered before they are sent, after what is left of it once they were
// taken. Called with a.mu held.
func (a *codexAdapter) overrides(t *codexThread) (params obj, before, after codexBase) {
	params, before, after = obj{}, codexBase{}, codexBase{}
	maps.Copy(before, t.base)
	maps.Copy(after, t.base)
	set := func(key string, value any) {
		now := t.policy.now(key)
		change, changed := before[key]
		switch {
		case value == nil && !changed:
			return
		case value == nil:
			value = change.Own // the user's again
			delete(after, key)
		case changed:
			if last := len(change.Sent) - 1; last < 0 || !codexSame(value, change.Sent[last]) {
				change.Sent = append(slices.Clone(change.Sent), value)
			}
			before[key], after[key] = change, codexChange{change.Own, []any{value}}
		default:
			// Also when it is the user's value: a later change shows by it.
			change = codexChange{now, []any{value}}
			before[key], after[key] = change, change
		}
		if profile := str(object(value)[codexProfile]); profile != "" {
			params["permissions"] = profile
		} else if value != nil && (key != "effort" || !codexSame(value, now)) {
			params[key] = value
		}
	}

	_, model := splitModelID(t.model)
	if model != "" && model != t.policy.Model {
		params["model"] = model
	}
	set("effort", codexKnown(t.effort))
	if back, ok := before["effort"]; ok && back.Own == nil && t.effort == "" {
		for _, m := range a.catalog.models {
			if effort := str(m["effort"]); m["id"] == model && effort != "" && effort != t.policy.Effort {
				params["effort"] = effort
			}
		}
	}
	sandbox := codexSandboxes[t.mode]
	if sandbox != nil {
		set("sandboxPolicy", sandbox)
		set("approvalPolicy", "on-request")
	} else {
		set("sandboxPolicy", nil)
		set("approvalPolicy", nil)
	}
	// Codex can let a model decide on approvals, for some accounts without being
	// told to. In a mode of ez-code the user decides.
	t.asks = t.mode != codexDefault
	if t.asks {
		set("approvalsReviewer", "user")
	} else {
		set("approvalsReviewer", nil)
	}
	t.wants = str(sandbox["type"])
	if plan := t.mode == codexPlan; plan || t.policy.Plan {
		// Leaving the plan has to be said as well. This setting brings the
		// model and the effort itself.
		settings := obj{"model": cmp.Or(model, t.policy.Model), "reasoning_effort": nil, "developer_instructions": nil}
		if effort := cmp.Or(str(params["effort"]), t.policy.Effort); effort != "" {
			settings["reasoning_effort"] = effort
		}
		mode := "default"
		if plan {
			mode = codexPlan
		}
		params["collaborationMode"] = obj{"mode": mode, "settings": settings}
		delete(params, "model")
		delete(params, "effort")
	}
	return params, before, after
}

// overruled compares what a turn runs with to what was asked for: rules of the
// user's organization come first. Called with a.mu held.
func (a *codexAdapter) overruled(t *codexThread) {
	got := str(t.policy.Sandbox["type"])
	switch {
	case t.asks && t.policy.Reviewer != "" && t.policy.Reviewer != "user":
		a.notice(t, "error", "Codex가 승인 요청을 사용자에게 묻지 않는 설정("+t.policy.Reviewer+")으로 시작해 실행을 중단했습니다.", "")
	case t.wants == "" || got == "" || got == t.wants:
		return
	case got == "readOnly":
		a.notice(t, "warning", "Codex가 선택한 모드 대신 읽기 전용으로 실행합니다.", "")
		return
	default:
		a.notice(t, "error", "Codex가 선택한 모드보다 넓은 권한("+got+")으로 시작해 실행을 중단했습니다.", "")
	}
	go a.cut(t)
}

// send gives the input to the running turn or starts one. Called with t.op held.
func (a *codexAdapter) send(ctx context.Context, t *codexThread, id string, input []obj) error {
	a.mu.Lock()
	running := t.turn
	a.mu.Unlock()
	params := obj{"threadId": t.id, "input": input}
	if id != "" {
		params["clientUserMessageId"] = id
	}
	if running != "" {
		params["expectedTurnId"] = running
		_, err := a.call(ctx, "turn/steer", params)
		refused := (*codexError)(nil)
		if err == nil || !errors.As(err, &refused) ||
			!strings.Contains(refused.Message, "no active turn") && !strings.Contains(refused.Message, "expected active turn") {
			return err
		}
		delete(params, "expectedTurnId") // it ended meanwhile
	}

	a.mu.Lock()
	settings, before, after := a.overrides(t)
	for key, value := range settings {
		params[key] = value
	}
	a.mu.Unlock()
	var res obj
	err := a.saveBase(ctx, t, before)
	if err == nil {
		res, err = a.call(ctx, "turn/start", params)
	}
	if err == nil {
		if err := a.saveBase(ctx, t, after); err != nil {
			_, _ = a.logs.Write([]byte("[ez-code] codex settings: " + err.Error() + "\n"))
		}
	}
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.begin(t, str(object(res["turn"])["id"]))
	return nil
}

// family is a thread with the sub-agents below it, its own first. Called with
// a.mu held.
func (a *codexAdapter) family(roots ...*codexThread) []*codexThread {
	out := slices.Clone(roots)
	for i := 0; i < len(out); i++ {
		for _, t := range a.threads {
			if t.parent == out[i].id && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out
}

var errCodexStop = errors.New("Codex가 중단 요청을 받지 않아 실행이 계속되고 있습니다. 다시 시도하세요.")

// halt stops the work of these sessions: their runs, those of their helpers and
// the commands any of them left running. It returns when all of it has ended,
// or fails when ctx is over and something was not even told to. A run that
// begins meanwhile is not meant.
func (a *codexAdapter) halt(ctx context.Context, roots ...*codexThread) error {
	type work struct{ thread, turn string } // without a turn: its commands
	told := map[work]bool{}
	meant := map[*codexThread]string{}
	a.mu.Lock()
	for _, t := range roots {
		meant[t] = t.turn
	}
	a.mu.Unlock()
	var failure error
	for {
		var next []work
		left, untold := false, false
		a.mu.Lock()
		roots = slices.DeleteFunc(slices.Clone(roots), func(t *codexThread) bool { return t.turn != "" && t.turn != meant[t] })
		family := a.family(roots...)
		for _, t := range family {
			w := work{t.id, t.turn}
			if t.turn == "" && len(t.commands()) == 0 {
				continue
			}
			left = true
			if told[w] {
				continue
			}
			untold = true
			// A parent comes first: it would start new helpers in place of
			// those that were stopped.
			up := a.threads[t.parent]
			if up == nil || up.turn == "" || !slices.Contains(family, up) || told[work{up.id, up.turn}] {
				next = append(next, w)
			}
		}
		if ctx.Err() != nil {
			for _, t := range family {
				if t.turn == "" && told[work{t.id, ""}] {
					// Codex has ended them, whatever became of the report.
					for _, i := range t.commands() {
						i.done, i.part = true, i.tool(&codexTurn{status: "interrupted"})
					}
				}
			}
		}
		a.mu.Unlock()
		if !left || failure != nil {
			return failure
		}
		if ctx.Err() != nil {
			if untold {
				return errCodexStop
			}
			return nil
		}
		var wait sync.WaitGroup
		for _, w := range next {
			wait.Add(1)
			go func() {
				defer wait.Done()
				method, params := "turn/interrupt", obj{"threadId": w.thread, "turnId": w.turn}
				if w.turn == "" {
					method, params = "thread/backgroundTerminals/clean", obj{"threadId": w.thread}
				}
				_, err := a.call(ctx, method, params)
				a.mu.Lock()
				defer a.mu.Unlock()
				refused := (*codexError)(nil)
				switch {
				case err == nil || w.turn == "" && codexNotFound(err):
					told[w] = true
				case ctx.Err() != nil || errors.As(err, &refused) && strings.Contains(refused.Message, "no active turn"):
					// It is over, or so new that Codex does not know it yet:
					// the next round sees which.
				default:
					failure = cmp.Or(failure, err)
				}
			}()
		}
		wait.Wait()
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// How long a stop waits for Codex to carry it out.
const codexStopFor = 8 * time.Second

// cut stops the session's work where no request of the user waits for it.
func (a *codexAdapter) cut(t *codexThread) {
	ctx, cancel := context.WithTimeout(context.Background(), codexStopFor)
	defer cancel()
	if err := a.halt(ctx, t); err != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.notice(t, "error", "실행을 중단하지 못했습니다.", codexReason(err))
	}
}

// The Daemon has five seconds to end every Provider, and Codex may need three
// of them to be killed.
const codexGoodbye = 1500 * time.Millisecond

// goodbye ends the work of all sessions before the process is ended. The
// sandbox of a command that is still running would leave its empty folders in
// the user's project.
func (a *codexAdapter) goodbye() {
	ctx, cancel := context.WithTimeout(context.Background(), codexGoodbye)
	defer cancel()
	a.mu.Lock()
	var working []*codexThread
	for _, t := range a.threads {
		if t.turn != "" || len(t.commands()) > 0 {
			working = append(working, t)
		}
	}
	a.mu.Unlock()
	if err := a.halt(ctx, working...); err != nil {
		_, _ = a.logs.Write([]byte("[ez-code] codex work was not stopped: " + err.Error() + "\n"))
	}
	// Codex reports the end of a command before its sandbox is taken down.
	for a.sandboxed() && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
}

// sandboxed is true while Codex has a sandbox open for a command.
func (a *codexAdapter) sandboxed() bool {
	processes, _ := terminalProcessTable()
	for _, p := range processes {
		// codex-linux-sandbox, as far as the kernel keeps a name.
		if p.parent == a.proc.pid && p.name == "codex-linux-san" && p.state != 'Z' {
			return true
		}
	}
	return false
}

// codexNotFound is true when Codex does not have the thread, or not open.
func codexNotFound(err error) bool {
	refused := (*codexError)(nil)
	if !errors.As(err, &refused) {
		return false
	}
	return slices.ContainsFunc([]string{"thread not loaded", "thread not found", "no rollout found", "invalid thread id"}, func(text string) bool {
		return strings.Contains(refused.Message, text)
	})
}

func (a *codexAdapter) compact(ctx context.Context, t *codexThread) error {
	a.mu.Lock()
	t.compacting, t.stop = "manual", false
	a.mu.Unlock()
	_, err := a.call(ctx, "thread/compact/start", obj{"threadId": t.id})
	if err != nil {
		a.mu.Lock()
		t.compacting = ""
		a.mu.Unlock()
	}
	return err
}

// saveBase remembers what ez-code changed of a thread.
func (a *codexAdapter) saveBase(ctx context.Context, t *codexThread, base codexBase) error {
	raw := ""
	if len(base) > 0 {
		raw = codexExact(base)
	}
	a.mu.Lock()
	t.base = base
	same := raw == t.saved
	a.mu.Unlock()
	if same {
		return nil
	}
	if a.store.db != nil {
		key := a.cfg.storedKey(a.cfg.ID + "~" + t.id)
		err := error(nil)
		if raw == "" {
			_, err = a.store.db.ExecContext(ctx, "DELETE FROM agent_session_baselines WHERE session=?", key)
		} else {
			_, err = a.store.db.ExecContext(ctx, `INSERT INTO agent_session_baselines(session,baseline) VALUES(?,?)
 ON CONFLICT(session) DO UPDATE SET baseline=excluded.baseline`, key, raw)
		}
		if err != nil {
			return err
		}
	}
	a.mu.Lock()
	t.saved = raw
	a.mu.Unlock()
	return nil
}

func (a *codexAdapter) loadBases() error {
	if a.store.db == nil {
		return nil
	}
	prefix := a.cfg.storedKey(a.cfg.ID + "~")
	found, err := a.store.db.Query("SELECT session,baseline FROM agent_session_baselines WHERE instr(session,?)=1", prefix)
	if err != nil {
		return err
	}
	defer found.Close()
	for found.Next() {
		var session, raw string
		if err := found.Scan(&session, &raw); err != nil {
			return err
		}
		base := codexBase{}
		if err := json.Unmarshal([]byte(raw), &base); err != nil {
			_, _ = a.logs.Write([]byte("[ez-code] codex settings of " + session + ": " + err.Error() + "\n"))
			continue
		}
		t := a.thread(strings.TrimPrefix(session, prefix))
		t.base, t.saved = base, raw
	}
	return found.Err()
}

// keepLimits takes a rate limit report. One during a turn has only what
// changed. Called with a.mu held.
func (a *codexAdapter) keepLimits(report obj) {
	id := cmp.Or(str(report["limitId"]), "codex")
	limit := a.limits[id]
	if limit == nil {
		limit = obj{}
		a.limits[id] = limit
	}
	for _, key := range []string{"limitName", "primary", "secondary"} {
		if report[key] != nil {
			limit[key] = report[key]
		}
	}
}

// limitOver is when the limit is over that a run has just failed at: Codex
// reports how the account stands before it tells of the failure. 0: unknown.
func (a *codexAdapter) limitOver() float64 {
	until := 0.0
	for _, window := range []string{"primary", "secondary"} {
		w := object(a.limits[a.limitTold][window])
		used, _ := w["usedPercent"].(float64)
		if at, _ := w["resetsAt"].(float64); used >= 100 && at*1000 > float64(time.Now().UnixMilli()) {
			until = max(until, at*1000)
		}
	}
	return until
}

const codexLimitsFor = time.Minute

// quota lists the windows of the account's limits, without the account.
func (a *codexAdapter) quota(ctx context.Context) []obj {
	a.mu.Lock()
	fresh := time.Since(a.limitsAt) < codexLimitsFor
	a.mu.Unlock()
	if !fresh {
		res, err := a.call(ctx, "account/rateLimits/read", obj{})
		a.mu.Lock()
		a.limitsAt = time.Now()
		a.limits = map[string]obj{}
		if err == nil { // otherwise signed out, or a provider without limits
			a.keepLimits(object(res["rateLimits"]))
			for id, v := range object(res["rateLimitsByLimitId"]) {
				report := object(v)
				report["limitId"] = id
				a.keepLimits(report)
			}
		}
		a.mu.Unlock()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	reports := []obj{}
	for _, id := range slices.Sorted(maps.Keys(a.limits)) {
		for _, window := range []string{"primary", "secondary"} {
			w := object(a.limits[id][window])
			used, ok := w["usedPercent"].(float64)
			if !ok {
				continue
			}
			label := codexWindow(w["windowDurationMins"])
			if name := str(a.limits[id]["limitName"]); name != "" {
				label = name + " · " + label
			}
			report := obj{"provider": "codex", "window": id + "/" + window, "label": label, "usedPercent": used}
			if at, ok := w["resetsAt"].(float64); ok && at > 0 {
				report["resetsAt"] = time.Unix(int64(at), 0).UTC().Format(time.RFC3339)
			}
			reports = append(reports, report)
		}
	}
	return reports
}

func codexWindow(minutes any) string {
	switch n, _ := minutes.(float64); {
	case n <= 0:
		return "사용 한도"
	case int(n)%1440 == 0:
		return strconv.Itoa(int(n)/1440) + "일"
	case int(n)%60 == 0:
		return strconv.Itoa(int(n)/60) + "시간"
	default:
		return strconv.Itoa(int(n)) + "분"
	}
}
