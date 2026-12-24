package ade

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// antigravity plays the recorded CLI: it answers what the recording has an
// answer for, and sends what followed the recorded prompt.
type antigravity struct {
	*ompRecorder
	initialize, session obj
	options             []any // the latest configOptions
	turn                []obj // the lines after the prompt
	listed              []obj // what session/list was asked
	refuseNew           any
}

func newAntigravity(t *testing.T) *antigravity {
	a := &antigravity{ompRecorder: newOMPRecorder(t)}
	a.cli.answer = a.answer
	a.cfg = Config{ID: "agy", Name: "Antigravity", Protocol: protocolAntigravity, Management: "external", Executable: a.cli.exe, Version: "1.6.3", Profile: filepath.Join(a.dir, "agy")}
	makeDirs(t, a.cfg.Profile)
	file, err := os.Open("testdata/agent-cli/antigravity-1.6.3.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	lines.Buffer(nil, 1<<20)
	asked := map[any]string{}
	for lines.Scan() {
		var line struct {
			Dir string `json:"dir"`
			M   obj    `json:"m"`
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		method := str(line.M["method"])
		if line.Dir == "out" && method != "" {
			asked[line.M["id"]] = method
		}
		switch answered := asked[line.M["id"]]; {
		case asked[5.0] != "" && method != "session/prompt":
			line.M["dir"] = line.Dir
			a.turn = append(a.turn, line.M)
		case line.Dir == "in" && answered == "initialize":
			a.initialize = object(line.M["result"])
		case line.Dir == "in" && answered == "session/new":
			a.session = object(line.M["result"])
			a.options = rows(a.session["configOptions"])
		}
	}
	return a
}

func (a *antigravity) answer(method string, params obj) (any, bool) {
	switch method {
	case "initialize":
		return a.initialize, true
	case "session/new", "session/fork":
		if a.refuseNew != nil && method == "session/new" {
			return a.refuseNew, true
		}
		a.created++
		result := maps.Clone(a.session)
		if result["sessionId"] = a.nextID; a.nextID == "" {
			result["sessionId"] = fmt.Sprintf("native-%d", a.created)
		}
		a.nextID = ""
		return result, true
	case "session/load":
		sid := str(params["sessionId"])
		for _, update := range []obj{
			{"sessionUpdate": "user_message_chunk", "content": obj{"type": "text", "text": "Earlier "}},
			{"sessionUpdate": "user_message_chunk", "content": obj{"type": "text", "text": "question"}},
			{"sessionUpdate": "agent_thought_chunk", "messageId": "step-1", "content": obj{"type": "text", "text": "Hm."}},
			{"sessionUpdate": "tool_call", "toolCallId": "old-1", "name": "update_steps", "status": "completed", "rawInput": obj{"steps": []obj{{"title": "Old", "status": "completed"}}}},
			{"sessionUpdate": "tool_call", "toolCallId": "old-2", "name": "run_command", "status": "completed", "rawInput": obj{"command": "ls"}, "content": []obj{{"type": "content", "content": obj{"type": "text", "text": "notes.txt"}}}},
			{"sessionUpdate": "agent_message_chunk", "messageId": "step-3", "content": obj{"type": "text", "text": "Earlier answer"}},
		} {
			a.cli.update(sid, update)
		}
		return obj{"configOptions": a.options}, true
	case "session/set_config_option":
		a.options = slices.Clone(a.options)
		for i, option := range a.options {
			if object(option)["id"] == params["configId"] {
				changed := maps.Clone(object(option))
				changed["currentValue"] = params["value"]
				a.options[i] = changed
			}
		}
		return obj{"configOptions": a.options}, true
	case "session/list":
		a.listed = append(a.listed, params)
		at := "2026-12-01T10:00:00Z"
		if params["cursor"] == nil {
			return obj{"sessions": []obj{
				{"sessionId": "elsewhere", "cwd": filepath.Join(a.dir, "other"), "title": "Another folder", "updatedAt": at},
				{"sessionId": "adrift", "cwd": filepath.Join(a.cfg.Profile, "cwd"), "title": "No folder recorded", "updatedAt": at},
				{"sessionId": "blank", "title": "No folder at all", "updatedAt": at},
			}, "nextCursor": "2"}, true
		}
		return obj{"sessions": []obj{{"sessionId": "old", "cwd": a.work, "title": "Old chat", "updatedAt": at}}}, true
	case "session/close", "session/set_model", "session/set_mode":
		return obj{}, true
	}
	return nil, false // session/prompt
}

// play sends the recorded lines up to the next one the client had to send, and
// returns the rest.
func (a *antigravity) play(sid string, request obj, lines []obj) []obj {
	a.t.Helper()
	for i, line := range lines {
		switch {
		case line["dir"] == "out":
			return lines[i+1:]
		case line["method"] == nil:
			a.cli.reply(request, line["result"])
		default:
			params := maps.Clone(object(line["params"]))
			params["sessionId"] = sid
			msg := obj{"jsonrpc": "2.0", "method": line["method"], "params": params}
			if id := line["id"]; id != nil {
				msg["id"] = id
			}
			a.cli.send(msg)
		}
	}
	return nil
}

func (a *antigravity) data(typ, sid string) (out []obj) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.events {
		if data := object(e["data"]); e["type"] == typ && data["sessionID"] == sid {
			out = append(out, data)
		}
	}
	return out
}

func (a *antigravity) messages(sid string) []obj {
	a.t.Helper()
	resp, err := a.p.client.Get(a.p.address + "/api/session/" + sid + "/message?limit=50")
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	var page struct{ Data []obj }
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil || resp.StatusCode != 200 {
		a.t.Fatal(resp.StatusCode, err)
	}
	return page.Data
}

func TestAntigravityReplay(t *testing.T) {
	a := newAntigravity(t)
	a.launch()
	if !a.p.upstream || a.p.Version != "1.6.3" {
		t.Errorf("version %s, verified %v", a.p.Version, a.p.upstream)
	}
	// The first session is the one that tells what the CLI offers.
	sent := a.cli.takeSent()
	first := slices.IndexFunc(sent, func(line obj) bool { return line["method"] == "session/new" })
	if first < 0 {
		t.Fatalf("no session was opened: %v", sent)
	}
	if cwd := object(sent[first]["params"])["cwd"]; cwd != filepath.Join(a.cfg.Profile, "cwd") {
		t.Errorf("the CLI was asked what it offers in %v", cwd)
	}
	a.nextID = "s1"
	created := a.route("POST", "session", obj{"title": "Steps", "agent": "default", "model": obj{"providerID": "antigravity", "id": "gemini-4-neon", "variant": "low"}, "location": obj{"directory": a.work}})
	if model := object(created["model"]); model["id"] != "gemini-4-neon" || model["variant"] != "low" {
		t.Fatalf("created %v", created)
	}
	a.route("POST", "session/s1/prompt", obj{"id": "msg_1", "text": "Follow the steps"})
	request := a.cli.awaitRequest("session/prompt")

	rest := a.play("s1", request, a.turn)
	asked := a.event("permission.asked", "s1")
	if asked["action"] != "File notes.txt" || asked["save"] != nil {
		t.Errorf("asked %v", asked)
	}
	a.route("POST", "session/s1/permission/"+str(asked["id"])+"/reply", obj{"decision": "once"})
	if outcome := object(object(a.cli.awaitReply()["result"])["outcome"]); outcome["optionId"] != "allow" {
		t.Errorf("approved with %v", outcome)
	}
	rest = a.play("s1", request, rest)
	a.settle()

	plans := a.data("session.plan.updated", "s1")
	if len(plans) != 1 {
		t.Fatalf("%d plans: %v", len(plans), plans)
	}
	var steps []string
	for _, entry := range rows(plans[0]["entries"]) {
		steps = append(steps, str(object(entry)["status"])+": "+str(object(entry)["content"]))
	}
	if want := []string{"in_progress: Create notes.txt with hello", "pending: List files and read notes.txt", "pending: Run sleep 25 in foreground"}; !slices.Equal(steps, want) {
		t.Errorf("plan %q", steps)
	}
	called, done := a.data("session.tool.called", "s1"), a.data("session.tool.success", "s1")
	if len(called) != 1 || called[0]["name"] != "write_file" || len(done) != 1 {
		t.Fatalf("tools called %v, done %v", called, done)
	}
	if diff := str(object(done[0]["metadata"])["diff"]); !strings.Contains(diff, "@@ -0,0 +1,1 @@\n+hello\n") {
		t.Errorf("diff %q", diff)
	}

	a.route("POST", "session/s1/interrupt", nil)
	a.cli.awaitRequest("session/cancel")
	a.play("s1", request, rest)
	a.event("session.execution.interrupted", "s1")

	live := map[string]string{}
	for _, delta := range slices.Concat(a.data("session.reasoning.delta", "s1"), a.data("session.text.delta", "s1")) {
		live[str(delta["assistantMessageID"])] += str(delta["delta"])
	}
	stored := a.messages("s1")
	if len(stored) != 3 || stored[0]["id"] != "msg_1" {
		t.Fatalf("%d messages: %v", len(stored), stored)
	}
	var kinds []string
	total := obj{}
	for _, m := range stored[1:] {
		said := ""
		for _, part := range rows(m["content"]) {
			kind := str(object(part)["type"])
			kinds = append(kinds, kind)
			said += str(object(part)["text"])
			if state := object(object(part)["state"]); kind == "tool" && (state["status"] != "completed" || !strings.Contains(str(object(state["metadata"])["diff"]), "+hello")) {
				t.Errorf("stored call %v", part)
			}
		}
		if id := str(m["id"]); said == "" || live[id] != said {
			t.Errorf("message %s: the stream said %q, the history %q", id, live[id], said)
		}
		if model := object(m["model"]); model["providerID"] != "antigravity" || model["id"] != "gemini-4-neon" || m["agent"] != "default" {
			t.Errorf("answered by %v in %v", model, m["agent"])
		}
		if times := object(m["time"]); times["created"] == nil || times["completed"] == nil {
			t.Errorf("times %v", times)
		}
		tokens := object(m["tokens"])
		cache := object(tokens["cache"])
		for key, value := range map[string]any{"input": tokens["input"], "output": tokens["output"], "reasoning": tokens["reasoning"], "read": cache["read"], "total": tokens["total"]} {
			n, _ := value.(float64)
			sum, _ := total[key].(float64)
			total[key] = sum + n
		}
	}
	if !slices.Equal(kinds, []string{"reasoning", "tool", "text"}) {
		t.Errorf("parts %v", kinds)
	}
	// The recorded turn's own sums; Antigravity counts thoughts as output.
	if want := (obj{"input": 23978.0, "output": 661.0 - 385, "reasoning": 385.0, "read": 18882.0, "total": 43521.0}); !reflect.DeepEqual(total, want) {
		t.Errorf("used %v, expected %v", total, want)
	}
	if context := a.route("GET", "session/s1/context", nil); context["used"] != 21878.0 || context["limit"] != 1048576.0 {
		t.Errorf("context %v", context)
	}
	if caps := a.p.nativeCapabilities(); !caps.Compaction || !caps.SessionFork || caps.SessionDelete || !caps.ModelSelection || !caps.ModeSelection || !caps.ThinkingSelection || caps.BackgroundTools || caps.ReadOnlyGitReview {
		t.Errorf("capabilities %+v", caps)
	}
}

// The calls are those of a real turn of 1.6.3: a step that is over is "done"
// there, and the file of an edit stands in an input of the CLI's own naming.
func TestAntigravityStepsAreFollowedToTheirEnd(t *testing.T) {
	a := newAntigravity(t)
	a.launch()
	a.nextID = "s1"
	a.route("POST", "session", obj{"title": "Steps", "agent": "default", "location": obj{"directory": a.work}})
	call := func(id, name, kind string, input obj, more obj) {
		u := obj{"sessionUpdate": "tool_call", "toolCallId": id, "name": name, "kind": kind, "status": "in_progress", "rawInput": input}
		maps.Copy(u, more)
		a.cli.update("s1", u)
		a.cli.update("s1", obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed", "rawInput": input})
	}
	steps := func(id string, words ...string) {
		var list []obj
		for i, word := range words {
			list = append(list, obj{"title": fmt.Sprintf("Step %d", i+1), "status": word})
		}
		call(id, "update_steps", "other", obj{"steps": list}, nil)
	}
	file := filepath.Join(a.work, "greeting.txt")
	a.ompRecorder.turn("s1", obj{"id": "msg_1", "text": "Do it"}, "end_turn", func() {
		time.Sleep(30 * time.Millisecond) // the model is thinking
		a.cli.update("s1", obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "First."}})
		steps("c1", "in_progress", "pending")
		call("c2", "edit_file", "edit", obj{"Path": file, "Target": "a", "Replacement": "b"}, obj{"title": "File greeting.txt", "locations": []obj{{"path": file}}})
		steps("c3", "done", "in_progress")
		steps("c4", "done", "done")
	})
	var seen []string
	for _, plan := range a.data("session.plan.updated", "s1") {
		var words []string
		for _, entry := range rows(plan["entries"]) {
			words = append(words, str(object(entry)["status"]))
		}
		seen = append(seen, strings.Join(words, " "))
	}
	if want := []string{"in_progress pending", "completed in_progress", "completed completed"}; !slices.Equal(seen, want) {
		t.Errorf("the plan went %q", seen)
	}
	called := a.data("session.tool.called", "s1")
	if len(called) != 1 {
		t.Fatalf("called %v", called)
	}
	if at := rows(object(called[0]["metadata"])["locations"]); len(at) != 1 || object(at[0])["path"] != file {
		t.Errorf("the edit is of %v", at)
	}
	stored := a.messages("s1")
	asked, _ := object(stored[0]["time"])["created"].(float64)
	if began, _ := object(stored[1]["time"])["created"].(float64); asked == 0 || began != asked {
		t.Errorf("the first answer began at %v, the prompt was sent at %v", began, asked)
	}
}

func TestAntigravityListsOnlyTheFolderAsked(t *testing.T) {
	a := newAntigravity(t)
	a.launch()
	resp, err := a.p.client.Get(a.p.address + "/api/session?directory=" + a.work)
	if err != nil {
		t.Fatal(err)
	}
	var page struct{ Data []obj }
	err = json.NewDecoder(resp.Body).Decode(&page)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range page.Data {
		ids = append(ids, str(s["id"]))
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{barrierSession, "old"}) {
		t.Errorf("listed %v", ids)
	}
	a.route("GET", "session", nil)
	for _, asked := range a.listed {
		if asked["cwd"] != a.work {
			t.Errorf("session/list was sent %v", asked)
		}
	}

	// Reading a conversation has it repeated and lets go of it again.
	a.cli.takeSent()
	read := a.messages("old")
	var methods []string
	for _, line := range a.cli.takeSent() {
		methods = append(methods, str(line["method"]))
	}
	if !slices.Equal(methods, []string{"session/load", "session/close"}) {
		t.Errorf("to read a conversation, the CLI was sent %v", methods)
	}
	var shown []string
	for _, m := range read {
		for _, part := range rows(m["content"]) {
			p := object(part)
			shown = append(shown, fmt.Sprintf("%s %s %s%s%s", m["id"], m["type"], str(p["text"]), str(p["name"]), str(object(p["state"])["output"])))
		}
	}
	if want := []string{"turn-1 user Earlier question", "turn-1-1 assistant Hm.", "turn-1-1 assistant run_commandnotes.txt", "turn-1-2 assistant Earlier answer"}; !slices.Equal(shown, want) {
		t.Errorf("read %q", shown)
	}
	if events := slices.Concat(a.data("session.plan.updated", "old"), a.data("session.text.delta", "old"), a.data("session.tool.called", "old")); len(events) != 0 {
		t.Errorf("an old conversation was sent as a running one: %v", events)
	}
	a.messages("old")
	if again := a.cli.takeSent(); len(again) != 0 {
		t.Errorf("read twice: %v", again)
	}

	// Its first prompt here goes on with it, in the choices it has.
	a.route("POST", "session/old/prompt", obj{"id": "msg_2", "text": "Go on"})
	request := a.cli.awaitRequest("session/prompt")
	a.cli.update("old", obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "Going on"}})
	a.cli.reply(request, obj{"stopReason": "end_turn"})
	a.event("session.execution.succeeded", "old")
	read = a.messages("old")
	if last := read[len(read)-1]; len(read) != 5 || read[3]["id"] != "msg_2" || last["id"] != "turn-2-1" || a.data("session.text.delta", "old")[0]["assistantMessageID"] != last["id"] {
		t.Errorf("after the prompt: %v", read)
	}
	if session := a.route("GET", "session/old", nil); nativeModel(session) != "antigravity/gemini-4-neon" || session["agent"] != "default" {
		t.Errorf("session %v", session)
	}
}

// The numbering of a conversation read again after a restart must match the
// one its messages were first shown with.
func TestPlainAgentKeepsMessageIDsOverARestart(t *testing.T) {
	a := newAntigravity(t)
	a.launch()
	a.nextID = "old"
	a.route("POST", "session", obj{"title": "Steps", "location": obj{"directory": a.work}})
	a.route("POST", "session/old/prompt", obj{"id": "msg_1", "text": "Earlier question"})
	request := a.cli.awaitRequest("session/prompt")
	a.cli.update("old", obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "Earlier answer"}})
	a.cli.reply(request, obj{"stopReason": "end_turn"})
	a.event("session.execution.succeeded", "old")
	before := a.messages("old")
	a.stop()
	<-a.p.exited
	a.launch()
	a.route("GET", "session?directory="+a.work, nil)
	after := a.messages("old")
	if before[0]["id"] != "msg_1" || after[0]["id"] != "msg_1" || after[1]["id"] != before[1]["id"] ||
		object(after[0]["time"])["created"] == nil || object(after[1]["time"])["created"] == nil {
		t.Errorf("before %v\nafter %v", before, after)
	}
}

func TestPlainAgentWithoutSignInSaysSo(t *testing.T) {
	a := newAntigravity(t)
	for name, refusal := range map[string]fakeACPError{
		"the protocol's code": {-32000, "Please continue in the browser"},
		"only words":          {-32603, "Authentication required"},
	} {
		a.refuseNew = refusal
		_, err := startProviderWithLogs(t.Context(), a.cfg, "", "", nil, nil)
		var signIn *signInError
		if !errors.As(err, &signIn) || !strings.Contains(err.Error(), filepath.Base(a.cli.exe)) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// The Provider stays failed: starting it again would not sign anyone in.
	s := a.s
	s.controls = map[string]*providerControl{}
	c := &providerControl{config: a.cfg, lifecycle: "starting", logs: newNativeLogBuffer()}
	s.mu.Lock()
	s.controls["agy"], s.providers["agy"] = c, inactiveProvider(a.cfg)
	s.mu.Unlock()
	if err := writeProvidersJSON([]Config{a.cfg}); err != nil {
		t.Fatal(err)
	}
	s.bootLaunch(t.Context(), c, "", "")
	s.mu.Lock()
	view := shownProvider(s, "agy")
	planned := !c.nextRestart.IsZero() || c.autoRestart
	s.mu.Unlock()
	if view["lifecycle"] != "failed" || view["signInRequired"] != true || planned || !strings.Contains(str(view["error"]), "로그인") {
		t.Errorf("lifecycle %v, signInRequired %v, restart planned %v, error %v", view["lifecycle"], view["signInRequired"], planned, view["error"])
	}

	// Signed in meanwhile, the user starts it.
	a.refuseNew = nil
	ctx := t.Context()
	if err := s.launch(ctx, c, "", ""); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	view = shownProvider(s, "agy")
	p := s.providers["agy"]
	s.mu.Unlock()
	if view["lifecycle"] != "running" || view["signInRequired"] != nil {
		t.Errorf("lifecycle %v, signInRequired %v", view["lifecycle"], view["signInRequired"])
	}
	s.halt(c, p)
}

// shownProvider is the row of a Provider as a browser gets it.
func shownProvider(s *State, id string) (row obj) {
	for _, view := range s.providerViews() {
		if view.ID == id {
			raw, _ := json.Marshal(view)
			_ = json.Unmarshal(raw, &row)
		}
	}
	return row
}

func TestPlainAgentStartsWithItsLastKnownModels(t *testing.T) {
	a := newAntigravity(t)
	a.refuseNew = fakeACPError{-32603, "The service is busy"}
	if _, err := startProviderWithLogs(t.Context(), a.cfg, "", "", nil, nil); err == nil || errors.As(err, new(*signInError)) {
		t.Fatalf("started without any models: %v", err)
	}
	a.refuseNew = nil
	a.launch()
	known := a.p.acp.models
	a.stop()
	<-a.p.exited
	a.refuseNew = fakeACPError{-32603, "The service is busy"}
	p, err := startProviderWithLogs(t.Context(), a.cfg, "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(known) != 8 || !reflect.DeepEqual(p.acp.models, known) {
		t.Errorf("models %v, before %v", p.acp.models, known)
	}
}

// A CLI that offers less has less to show: no control may stand for a choice
// it does not know.
func TestACPAgentOffersOnlyWhatItSays(t *testing.T) {
	a := newAntigravity(t)
	a.initialize = obj{"protocolVersion": 1, "agentInfo": obj{"name": "small", "version": "0.3.0"}}
	a.cfg.ID, a.cfg.Protocol, a.cfg.Args = "small", protocolACP, []string{"--acp", "two words; $HOME"}
	named := func(ids ...string) (out []obj) {
		for _, id := range ids {
			out = append(out, obj{"modelId": id, "id": id, "name": id})
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		session       obj
		models, modes []string
		can           []string
	}{
		{"nothing", obj{}, []string{"small/default"}, []string{"default"}, nil},
		{"models and modes", obj{"models": obj{"currentModelId": "vendor/m1", "availableModels": named("vendor/m1", "m2")}, "modes": obj{"currentModeId": "ask", "availableModes": named("ask", "code")}},
			[]string{"small/vendor/m1", "small/m2"}, []string{"ask", "code"}, []string{"modelSelection", "modeSelection"}},
	} {
		a.session = tc.session
		a.launch()
		if a.p.upstream || a.p.Version != "0.3.0" {
			t.Errorf("%s: version %s, verified %v", tc.name, a.p.Version, a.p.upstream)
		}
		choices, err := a.p.discoverChoices(t.Context())
		if err != nil || !slices.Equal(choices.models, tc.models) || !slices.Equal(choices.agents, tc.modes) {
			t.Errorf("%s: models %v, modes %v, %v", tc.name, choices.models, choices.agents, err)
		}
		caps := a.p.nativeCapabilities()
		var can []string
		for _, c := range []struct {
			name string
			has  bool
		}{{"modelSelection", caps.ModelSelection}, {"modeSelection", caps.ModeSelection}, {"thinkingSelection", caps.ThinkingSelection}, {"sessionFork", caps.SessionFork}, {"sessionDelete", caps.SessionDelete}, {"compaction", caps.Compaction}} {
			if c.has {
				can = append(can, c.name)
			}
		}
		if !slices.Equal(can, tc.can) {
			t.Errorf("%s: can %v", tc.name, can)
		}
		a.cli.takeSent()
		last := tc.models[len(tc.models)-1]
		provider, model := splitModelID(last)
		a.nextID = "s1"
		created := a.route("POST", "session", obj{"agent": tc.modes[len(tc.modes)-1], "model": obj{"providerID": provider, "id": model}, "location": obj{"directory": a.work}})
		if nativeModel(created) != last {
			t.Errorf("%s: created %v", tc.name, created)
		}
		var sent []string
		for _, line := range a.cli.takeSent() {
			if params := object(line["params"]); line["method"] != "session/new" {
				sent = append(sent, fmt.Sprint(line["method"], " ", params["modeId"], params["modelId"]))
			} else if servers := rows(params["mcpServers"]); len(servers) != 0 {
				t.Errorf("%s: a CLI without HTTP MCP was given %v", tc.name, servers)
			}
		}
		if len(tc.can) == 0 && len(sent) != 0 || len(tc.can) != 0 && !slices.Equal(sent, []string{"session/set_model <nil>m2", "session/set_mode code<nil>"}) {
			t.Errorf("%s: sent %v", tc.name, sent)
		}
		a.stop()
		<-a.p.exited
		if err := os.Remove(filepath.Join(a.cfg.Profile, "catalog.json")); err != nil {
			t.Error(err)
		}
	}
}

func TestPlainAgentRegistration(t *testing.T) {
	f := newNativeConfigFixture(t, Config{})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SOME_SECRET_TOKEN", "x")
	program := func(name, version string) string {
		file := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(file, []byte("#!/bin/sh\nprintf '%s\\n' \""+version+"\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return file
	}
	agy, gemini := program("agy", "Antigravity CLI v1.6.3 (linux)"), program("gemini", "")
	call := func(method, path string, body obj, want int, says string) {
		t.Helper()
		if w := f.call(method, "/api/providers"+path, body); w.Code != want || !strings.Contains(w.Body.String(), says) {
			t.Errorf("%s %s %v: %d %s", method, path, body, w.Code, w.Body.String())
		}
	}
	register := func(id, protocol, executable string, more obj, want int, says string) {
		t.Helper()
		body := obj{"id": id, "protocol": protocol, "executable": executable}
		maps.Copy(body, more)
		call("POST", "", body, want, says)
	}
	register("agy", protocolAntigravity, agy, obj{"args": []string{"--yolo"}}, 400, "acp")
	register("agy", protocolAntigravity, agy, obj{"management": "managed"}, 400, "external")
	register("agy", protocolAntigravity, agy, obj{"env": obj{"HOME": home}}, 400, "HOME")
	register("agy", protocolAntigravity, agy, nil, 200, "")
	register("agy2", protocolAntigravity, program("agy", "1.7.0"), nil, 409, "agy")
	register("same", protocolACP, agy, obj{"args": []string{"acp"}}, 409, "agy")
	register("gemini", protocolACP, gemini, obj{"args": []string{"--acp\n"}}, 400, "인자")
	register("gemini", protocolACP, gemini, obj{"args": []string{"a\x00b"}}, 400, "인자")
	register("gemini", protocolACP, gemini, obj{"args": []string{strings.Repeat("a", maxACPArg+1)}}, 400, "인자")
	register("gemini", protocolACP, gemini, obj{"args": slices.Repeat([]string{"a"}, maxACPArgs+1)}, 400, "인자")
	args := []string{"--acp", "two words; $HOME"}
	register("gemini", protocolACP, gemini, obj{"args": args}, 200, "")
	register("again", protocolACP, gemini, obj{"args": args}, 409, "gemini")
	call("PATCH", "/gemini", obj{"args": []string{"\r"}}, 400, "인자")
	call("PATCH", "/agy", obj{"args": args}, 400, "acp")
	args = append(args, "--more")
	call("PATCH", "/gemini", obj{"args": args}, 200, "")
	call("GET", "/gemini/config", nil, 400, "CLI")

	saved, err := readProvidersJSON()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Config{}
	for _, c := range saved {
		byID[c.ID] = c
	}
	if c := byID["agy"]; c.Name != "Antigravity 1.6.3" || c.Version != "1.6.3" || c.Args != nil || c.Management != "external" {
		t.Errorf("saved %+v", c)
	}
	c := byID["gemini"]
	if c.Name != "gemini" || c.Version != "" || !slices.Equal(c.Args, args) {
		t.Errorf("saved %+v", c)
	}
	f.s.mu.Lock()
	view, other := shownProvider(f.s, "gemini"), shownProvider(f.s, "agy")
	f.s.mu.Unlock()
	if !reflect.DeepEqual(view["args"], []any{"--acp", "two words; $HOME", "--more"}) || other["args"] != nil {
		t.Errorf("args %v and %v", view["args"], other["args"])
	}
	if pins := object(other["distribution"])["pins"]; !reflect.DeepEqual(pins, []any{"1.6.3"}) {
		t.Errorf("pins %v", pins)
	}

	env, err := buildAgentEnv(c)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		names = append(names, name)
		if name == "HOME" && value != home {
			t.Errorf("HOME=%s", value)
		}
	}
	slices.Sort(names)
	if want := []string{"EZ_CODE_PROVIDER_PROFILE", "GIT_CONFIG_NOSYSTEM", "HOME", "LANG", "NO_COLOR", "PATH", "TMPDIR"}; !slices.Equal(names, want) {
		t.Errorf("environment %v", names)
	}
}

func TestPlainAgentRefusesWhatItCannotDo(t *testing.T) {
	f := newScopeFixture(t)
	f.p.Protocol = protocolAntigravity
	f.p.acp = newACPAdapter(acpCLIs[protocolAntigravity], f.p.Config)
	t.Cleanup(f.p.acp.hub.close)
	for action, says := range map[string]string{"fork": "분기를 지원하지", "delete": "삭제를 지원하지"} {
		w := f.post("/api/sessions/"+f.row.Key+"/manage", obj{"project": "a", "workspace": "w1", "epoch": "first", "generation": f.s.generation, "action": action, "title": f.row.Title})
		if w.Code != 409 || !strings.Contains(w.Body.String(), says) {
			t.Errorf("%s: %d %s", action, w.Code, w.Body.String())
		}
	}
	if status, reason := f.s.projectScopeStatus(f.p); status != "unverified" || !strings.Contains(reason, "CLI") {
		t.Errorf("Project boundary: %s, %s", status, reason)
	}
}

// Only a CLI that says so has to be signed in to. Its own words are in the log,
// for whoever wants to know what was behind the message.
func TestPlainAgentErrorsKeepTheirWords(t *testing.T) {
	a := newAntigravity(t)
	for message, wants := range map[string]bool{
		"You are not logged in. Run `agy login`.":                                  true,
		"Please sign in first":                                                     true,
		"Login required":                                                           true,
		"Request had invalid credentials: UNAUTHENTICATED":                         true,
		"Cannot read src/login.ts":                                                 false,
		"The Authorization header of the tool is malformed":                        false,
		"MCP server 'tracker': authentication required":                            false,
		"The sign in page test failed, token=" + "sk-" + strings.Repeat("Zz09", 6): false,
	} {
		a.refuseNew = fakeACPError{-32603, message}
		logs := newNativeLogBuffer()
		_, err := startProviderWithLogs(t.Context(), a.cfg, "", "", nil, logs)
		if err == nil || errors.As(err, new(*signInError)) != wants {
			t.Errorf("%s: %v", message, err)
		}
		words, _, _ := strings.Cut(message, ", token=")
		words, _, _ = strings.Cut(words, ": UNAUTH") // the log takes this for a secret
		if text := logs.Text(); !strings.Contains(text, words) || strings.Contains(text, "sk-abc") {
			t.Errorf("%s: logged %q", message, text)
		}
		if err != nil && strings.Contains(err.Error(), "sk-abc") {
			t.Errorf("told %v", err)
		}
	}
}
