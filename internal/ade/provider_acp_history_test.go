package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// titles lists the sessions of the folder as the Daemon reads them.
func (r *ompRecorder) titles() (code int, titles map[string]string) {
	r.t.Helper()
	code, text := r.answers("GET", "session?directory="+r.work, nil)
	titles = map[string]string{}
	if code == http.StatusOK {
		var answer struct{ Data []obj }
		if err := json.Unmarshal([]byte(text), &answer); err != nil {
			r.t.Fatal(err)
		}
		for _, item := range answer.Data {
			titles[str(item["id"])] = str(item["title"])
		}
	}
	return code, titles
}

// Approvals and the state of the runs are read after the list, so an agent
// that does not answer it must not hold them up.
func TestACPListThatFailsOrHangsHoldsNothingUp(t *testing.T) {
	defer func(was time.Duration) { acpListPatience = was }(acpListPatience)
	acpListPatience = 300 * time.Millisecond
	a := newPlainAgent(t)
	object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"list": obj{}}
	mode := "hang"
	answer := a.cli.answer
	a.cli.mu.Lock()
	a.cli.answer = func(method string, params obj) (any, bool) {
		if method == "session/list" {
			a.cli.mu.Lock()
			now := mode
			a.cli.mu.Unlock()
			switch now {
			case "hang":
				return nil, false
			case "fail":
				return fakeACPError{-32603, "database is locked"}, true
			}
		}
		return answer(method, params)
	}
	a.cli.mu.Unlock()
	set := func(next string) { a.cli.mu.Lock(); mode = next; a.cli.mu.Unlock() }
	took := func(what string, atMost time.Duration, wantCode, wantSessions int) {
		t.Helper()
		began := time.Now()
		code, titles := a.titles()
		if code != wantCode || len(titles) != wantSessions { // with the one of launch
			t.Errorf("%s: %d, %v", what, code, titles)
		}
		if gone := time.Since(began); gone > atMost {
			t.Errorf("%s: took %s", what, gone)
		}
	}
	a.launch()
	took("no list was ever read", 5*time.Second, http.StatusBadGateway, 0)
	open := a.cli.awaitRequest("session/list")
	set("answer")
	a.cli.reply(open, obj{"sessions": []obj{{"sessionId": "old", "cwd": a.work, "title": "Old chat"}}})
	a.wait("the late list", func() bool { code, _ := a.titles(); return code == http.StatusOK })
	took("it answers", 5*time.Second, http.StatusOK, 2)
	set("fail")
	took("it fails", 5*time.Second, http.StatusOK, 2)
	set("hang")
	took("it hangs", 5*time.Second, http.StatusOK, 2)
	acpListPatience = time.Minute
	took("it still hangs", 5*time.Second, http.StatusOK, 2)
	if a.cli.awaitRequest("session/list"); len(a.cli.requests) != 0 {
		t.Error("a second list was asked for while the first is open")
	}
}

// agentProject registers the agent's folder, and gives its Provider there.
func (a *antigravity) agentProject() *Provider {
	a.t.Helper()
	ws := Workspace{ID: "w1", Directory: a.work}
	var err error
	if a.s.usage, err = initUsageLedger(a.s.registry.db); err != nil {
		a.t.Fatal(err)
	}
	a.s.mu.Lock()
	a.s.projects["a"] = Project{ID: "a", Name: "A", Directory: a.work, Workspaces: []Workspace{ws}}
	a.s.providers[a.p.ID] = a.p
	a.s.health[a.p.ID] = Health{Process: true, API: true, Stream: true}
	a.s.controls = map[string]*providerControl{a.p.ID: {config: a.p.Config, lifecycle: "running"}}
	a.s.mu.Unlock()
	return a.p.inWorkspace("a", ws)
}

// loads are the sessions the agent was asked to load since the last look.
func (a *antigravity) loads() (ids []string) {
	for _, msg := range a.cli.takeSent() {
		if msg["method"] == "session/load" {
			ids = append(ids, str(object(msg["params"])["sessionId"]))
		}
	}
	return ids
}

// A CLI's own old conversations have nothing for the Daemon to make up for.
func TestACPOldConversationsAreNotLoadedForRecovery(t *testing.T) {
	a := newPlainAgent(t)
	object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"list": obj{}, "close": obj{}}
	var listed []obj
	for i := range 12 {
		listed = append(listed, obj{"sessionId": fmt.Sprintf("old-%d", i), "cwd": a.work, "title": "Old", "updatedAt": "2026-12-01T10:00:00Z"})
	}
	answer := a.cli.answer
	a.cli.answer = func(method string, params obj) (any, bool) {
		if method == "session/list" {
			return obj{"sessions": listed}, true
		}
		return answer(method, params)
	}
	a.launch()
	p := a.agentProject()
	if err := a.s.refreshScope(t.Context(), p, false); err != nil {
		t.Fatal(err)
	}
	a.loads()
	sweep := func() {
		t.Helper()
		a.s.mu.Lock()
		a.s.queueExecutionRecovery(a.p)
		var keys []string
		for key, row := range a.s.sessions {
			if row.Native != barrierSession {
				keys = append(keys, key)
			}
		}
		a.s.mu.Unlock()
		if len(keys) != 12 {
			t.Fatalf("sessions %v", keys)
		}
		progress, err := a.s.usage.loadProgress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			a.s.recoverExecution(t.Context(), a.p, key)
			a.s.mu.Lock()
			if a.s.executions[key].pending {
				t.Errorf("%s has still to be recovered", key)
			}
			stored := a.s.sessions[key].storedKey()
			a.s.mu.Unlock()
			if _, err := a.s.ingestUsagePage(t.Context(), stored, progress[stored]); err != nil {
				t.Error(err)
			}
		}
		if progress, err = a.s.usage.loadProgress(t.Context()); err != nil || len(progress) != 12 {
			t.Errorf("%d of 12 sessions are read through (%v)", len(progress), err)
		}
		for key, p := range progress {
			if !p.Complete {
				t.Errorf("%s has still to be read", key)
			}
		}
	}
	for range 2 {
		sweep()
		if loaded := a.loads(); len(loaded) != 0 {
			t.Errorf("%d loads: %v", len(loaded), loaded)
		}
	}

	// A run here can be recovered, whatever stood before it.
	a.route("POST", "session/old-3/prompt", obj{"id": "msg_new", "text": "Go on"})
	prompt := a.cli.awaitRequest("session/prompt")
	a.cli.update("old-3", obj{"sessionUpdate": "tool_call", "toolCallId": "c1", "title": "ls", "kind": "execute", "status": "completed"})
	a.cli.update("old-3", obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "Done."}})
	a.cli.reply(prompt, obj{"stopReason": "end_turn"})
	a.wait("the end", func() bool { return slices.Contains(a.told("old-3"), "execution.succeeded") })
	a.s.mu.Lock()
	row := a.s.sessions[a.p.ID+"~old-3"]
	a.s.mu.Unlock()
	events, err := p.executionHistory(t.Context(), row)
	var steps, tools int
	for _, e := range events {
		switch e["type"] {
		case "session.step.started":
			steps++
		case "session.tool.success":
			tools++
		}
	}
	if err != nil || steps != 2 || tools != 1 {
		t.Errorf("%d steps and %d calls are recovered (%v): %v", steps, tools, err, events)
	}
}

// One conversation that takes long to load holds up no other, and is not loaded
// again for the next reader. An agent would repeat it twice in one.
func TestACPLoadOutlivesItsReader(t *testing.T) {
	a := newPlainAgent(t)
	object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"list": obj{}, "close": obj{}}
	answer := a.cli.answer
	a.cli.answer = func(method string, params obj) (any, bool) {
		switch method {
		case "session/list":
			return obj{"sessions": []obj{{"sessionId": "slow", "cwd": a.work}, {"sessionId": "quick", "cwd": a.work}}}, true
		case "session/load":
			if params["sessionId"] == "slow" {
				return nil, false
			}
			return obj{}, true
		}
		return answer(method, params)
	}
	a.launch()
	a.titles()
	say := func(texts ...string) {
		for _, text := range texts {
			a.cli.update("slow", obj{"sessionUpdate": "user_message_chunk", "content": obj{"type": "text", "text": text}})
			a.cli.update("slow", obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "Answer to " + text}})
		}
	}
	read := func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, "GET", a.p.address+"/api/session/slow/message", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := a.p.client.Do(req)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = errors.New(resp.Status)
			}
		}
		return err
	}
	hurried, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := read(hurried); err == nil {
		t.Fatal("a conversation that is not there was read")
	}
	load := a.cli.awaitRequest("session/load")
	say("1", "2")
	second := make(chan error, 1)
	go func() { second <- read(t.Context()) }()

	if code, text := a.answers("POST", "session/quick/prompt", obj{"id": "msg_q", "text": "Hi"}); code != http.StatusOK {
		t.Fatalf("the prompt of another session: %d %s", code, text)
	}
	a.cli.reply(a.cli.awaitRequest("session/prompt"), obj{"stopReason": "end_turn"})

	say("3", "4")
	a.cli.reply(load, obj{})
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	var asked []string
	for _, m := range a.messages("slow") {
		if m["type"] == "user" {
			asked = append(asked, projectMessageText(m))
		}
	}
	if !slices.Equal(asked, []string{"1", "2", "3", "4"}) {
		t.Errorf("the questions read back as %v", asked)
	}
	if loaded := a.loads(); !slices.Equal(loaded, []string{"slow", "quick"}) {
		t.Errorf("loaded %v", loaded)
	}
}

// What an agent cannot close it is not made to open twice.
func TestACPReadsWithoutCloseKeepTheSessionOpen(t *testing.T) {
	a := newPlainAgent(t)
	object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"list": obj{}}
	answer := a.cli.answer
	a.cli.answer = func(method string, params obj) (any, bool) {
		if method == "session/list" {
			return obj{"sessions": []obj{{"sessionId": "old", "cwd": a.work}}}, true
		}
		return answer(method, params)
	}
	a.launch()
	a.titles()
	for range 2 {
		if got := a.messages("old"); len(got) == 0 {
			t.Fatal("nothing was read")
		}
	}
	a.route("POST", "session/old/prompt", obj{"id": "msg_1", "text": "Go on"})
	a.cli.reply(a.cli.awaitRequest("session/prompt"), obj{"stopReason": "end_turn"})
	if loaded := a.loads(); len(loaded) != 1 {
		t.Errorf("loaded %v", loaded)
	}
}

// A conversation that could not be loaded leaves nothing behind that the next
// one trips over.
func TestACPLoadAfterAFailedOne(t *testing.T) {
	a := newPlainAgent(t)
	object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"list": obj{}, "close": obj{}}
	answer := a.cli.answer
	var fixed atomic.Bool
	a.cli.answer = func(method string, params obj) (any, bool) {
		switch method {
		case "session/list":
			return obj{"sessions": []obj{{"sessionId": "bad", "cwd": a.work}, {"sessionId": "good", "cwd": a.work}}}, true
		case "session/load":
			if params["sessionId"] == "bad" && !fixed.Load() {
				return fakeACPError{-32603, "cannot read it"}, true
			}
		}
		return answer(method, params)
	}
	a.launch()
	a.titles()
	if code, text := a.answers("GET", "session/bad/message", nil); code == http.StatusOK {
		t.Errorf("a conversation that failed to load was read: %s", text)
	}
	if got := a.messages("good"); len(got) == 0 {
		t.Error("the next conversation was not read")
	}
	h := a.p.acp.history.(*acpTranscripts)
	h.mu.Lock()
	for _, id := range h.order {
		if h.open[id] == nil {
			t.Errorf("%s is listed as kept and is not there", id)
		}
	}
	h.mu.Unlock()
	fixed.Store(true)
	if got := a.messages("bad"); len(got) == 0 {
		t.Error("the conversation cannot be read again")
	}
}

// relaunch ends the Provider and starts it anew on the same store.
func (a *antigravity) relaunch() {
	a.t.Helper()
	a.stop()
	<-a.p.exited
	a.mu.Lock()
	a.events = nil
	a.mu.Unlock()
	a.launch()
}

// An agent without session/list tells neither again.
func TestACPSessionKeepsItsTitleAndTimes(t *testing.T) {
	a := newPlainAgent(t)
	object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"fork": obj{}}
	a.launch()
	view := func(sid string) (out obj) {
		t.Helper()
		_, text := a.answers("GET", "session?directory="+a.work, nil)
		var list struct{ Data []obj }
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			t.Fatal(text, err)
		}
		_, text = a.answers("GET", "session/"+sid, nil)
		var one struct{ Data obj }
		if err := json.Unmarshal([]byte(text), &one); err != nil {
			t.Fatal(text, err)
		}
		i := slices.IndexFunc(list.Data, func(s obj) bool { return s["id"] == sid })
		if i < 0 || !reflect.DeepEqual(list.Data[i]["time"], one.Data["time"]) || list.Data[i]["title"] != one.Data["title"] {
			t.Fatalf("listed as %v, read as %v", list.Data, one.Data)
		}
		return obj{"title": one.Data["title"], "time": one.Data["time"], "fork": one.Data["fork"]}
	}
	run := func(sid, id string) {
		t.Helper()
		a.route("POST", "session/"+sid+"/prompt", obj{"id": id, "text": "Do it"})
		time.Sleep(5 * time.Millisecond) // the run changes the time
		a.cli.reply(a.cli.awaitRequest("session/prompt"), obj{"stopReason": "end_turn"})
		a.wait("the end", func() bool { return slices.Contains(a.told(sid), "execution.succeeded") })
	}
	a.nextID = "s1"
	a.route("POST", "session", obj{"title": "First words", "location": obj{"directory": a.work}})
	a.cli.update("s1", obj{"sessionUpdate": "session_info_update", "title": "Fix the build"})
	a.event("session.updated", "s1")
	run("s1", "msg_1")
	a.nextID = "s2"
	a.route("POST", "session/s1/fork", obj{})
	run("s2", "msg_2")
	a.nextID = "s3"
	a.route("POST", "session", obj{"title": "Third", "location": obj{"directory": a.work}})
	a.route("PATCH", "session/s3", obj{"title": "Named by the user"})

	before := map[string]obj{}
	for _, sid := range []string{"s1", "s2", "s3"} {
		before[sid] = view(sid)
	}
	if before["s1"]["title"] != "Fix the build" || before["s2"]["title"] != "Fix the build (분기)" || before["s3"]["title"] != "Named by the user" {
		t.Errorf("titles %v", before)
	}
	a.relaunch()
	for sid, was := range before {
		if now := view(sid); !reflect.DeepEqual(now, was) {
			t.Errorf("%s was %v, is %v", sid, was, now)
		}
	}
}

// What a restart or a fork repeats is no new use of tokens.
func TestACPUsageIsCountedOnce(t *testing.T) {
	a := newAntigravity(t)
	object(object(a.initialize["agentCapabilities"])["sessionCapabilities"])["fork"] = obj{}
	repeat := func(sid string) {
		a.cli.update(sid, obj{"sessionUpdate": "user_message_chunk", "content": obj{"type": "text", "text": "Do it"}})
		a.cli.update(sid, obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "Done."}})
	}
	answer := a.cli.answer
	a.cli.answer = func(method string, params obj) (any, bool) {
		switch method {
		case "session/list":
			var listed []obj
			for _, sid := range []string{"s1", "s2"} {
				listed = append(listed, obj{"sessionId": sid, "cwd": a.work, "title": sid, "updatedAt": "2026-12-01T10:00:00Z"})
			}
			return obj{"sessions": listed}, true
		case "session/load":
			sid := str(params["sessionId"])
			repeat(sid)
			if sid == "s2" { // its source's turn and its own
				repeat(sid)
			}
			return obj{"configOptions": a.options}, true
		}
		return answer(method, params)
	}
	type count struct{ messages, tokens, longest int64 }
	stored := func(sid string) (c count) {
		t.Helper()
		p := a.agentProject()
		if err := a.s.refreshScope(t.Context(), p, false); err != nil {
			t.Fatal(err)
		}
		a.s.mu.Lock()
		key := a.s.sessions[a.p.ID+"~"+sid].storedKey()
		a.s.mu.Unlock()
		if _, err := a.s.ingestUsageHead(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		progress, err := a.s.usage.loadProgress(t.Context())
		if err == nil {
			_, err = a.s.ingestUsagePage(t.Context(), key, progress[key])
		}
		if err == nil {
			err = a.s.registry.db.QueryRow("SELECT count(*),coalesce(sum(input+output+reasoning+cache_read+cache_write),0),coalesce(max(completed-created),0) FROM usage_ledger WHERE session=? AND "+usageTurnSQL, key).Scan(&c.messages, &c.tokens, &c.longest)
		}
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a.launch()
	a.nextID = "s1"
	a.route("POST", "session", obj{"title": "s1", "location": obj{"directory": a.work}})
	a.playTurn("s1", "msg_1")
	first := stored("s1")
	if first.tokens != 1110 || first.messages != 1 {
		t.Fatalf("counted %+v", first)
	}
	time.Sleep(5 * time.Millisecond)
	a.nextID = "s2"
	a.route("POST", "session/s1/fork", obj{})
	a.playTurn("s2", "msg_2")
	if fork := stored("s2"); fork.tokens != first.tokens {
		t.Errorf("the fork counts %+v for one turn of %+v", fork, first)
	}

	a.relaunch()
	time.Sleep(50 * time.Millisecond)
	for i, sid := range []string{"s1", "s2"} {
		a.playTurn(sid, fmt.Sprintf("msg_again_%d", i))
	}
	if now := stored("s1"); now.tokens != 2*first.tokens || now.messages != 2*first.messages || now.longest >= 50 {
		t.Errorf("one more turn made %+v of %+v", now, first)
	}
	if fork := stored("s2"); fork.tokens != 2*first.tokens {
		t.Errorf("the fork counts %+v for two turns of %+v", fork, first)
	}
}

// playTurn is a turn for 1,110 tokens.
func (a *antigravity) playTurn(sid, id string) {
	a.t.Helper()
	a.ompRecorder.turn(sid, obj{"id": id, "text": "Do it"}, "end_turn", func() {
		a.cli.update(sid, obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "Done."}})
		a.cli.update(sid, obj{"sessionUpdate": "usage_update", "used": 1110, "size": 1 << 20, "_meta": obj{"antigravity": obj{"turnUsage": obj{"inputTokens": 1000, "outputTokens": 110}}}})
	})
}

// Prompts stay apart and keep their names, also where the agent repeats one
// that was stopped before any answer, or leaves it out.
func TestACPReplayKeepsPromptsApart(t *testing.T) {
	chunk := func(kind, id, text string) obj {
		u := obj{"sessionUpdate": kind + "_chunk", "content": obj{"type": "text", "text": text}}
		if id != "" {
			u["messageId"] = id
		}
		return u
	}
	picture := obj{"sessionUpdate": "user_message_chunk", "content": obj{"type": "image", "mimeType": "image/png", "data": "AA=="}}
	noise := obj{"sessionUpdate": "available_commands_update", "availableCommands": []obj{}}
	for name, c := range map[string]struct {
		replay []obj
		first  bool // the stopped prompt is repeated
	}{
		"without names":           {[]obj{chunk("user_message", "", "Do it"), chunk("user_message", "", "Rather "), noise, chunk("user_message", "", "do that"), picture, chunk("agent_message", "", "Done.")}, true},
		"with names":              {[]obj{chunk("user_message", "u1", "Do it"), chunk("user_message", "u2", "Rather "), chunk("user_message", "u2", "do that"), chunk("agent_message", "a1", "Done.")}, true},
		"without the stopped one": {[]obj{chunk("user_message", "", "Rather do that"), chunk("agent_message", "", "Done.")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			a := newPlainAgent(t)
			object(a.initialize["agentCapabilities"])["sessionCapabilities"] = obj{"fork": obj{}}
			answer, replay := a.cli.answer, c.replay
			a.cli.answer = func(method string, params obj) (any, bool) {
				if method == "session/load" {
					for _, u := range replay {
						a.cli.update(str(params["sessionId"]), u)
					}
					return obj{}, true
				}
				return answer(method, params)
			}
			a.launch()
			a.nextID = "s1"
			a.route("POST", "session", obj{"title": "S", "location": obj{"directory": a.work}})
			a.ompRecorder.turn("s1", obj{"id": "msg_1", "text": "Do it"}, "cancelled", nil)
			a.ompRecorder.turn("s1", obj{"id": "msg_2", "text": "Rather do that"}, "end_turn", func() { a.cli.update("s1", chunk("agent_message", "", "Done.")) })
			check := func(when string, want ...string) {
				t.Helper()
				if !c.first {
					want = want[1:]
				}
				var got []string
				for _, m := range a.messages("s1") {
					if m["type"] == "user" {
						got = append(got, str(m["id"])+" "+projectMessageText(m))
					}
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s: %q, want %q", when, got, want)
				}
			}
			a.relaunch()
			check("after a restart", "msg_1 Do it", "msg_2 Rather do that")
			a.ompRecorder.turn("s1", obj{"id": "msg_3", "text": "More"}, "end_turn", func() { a.cli.update("s1", chunk("agent_message", "", "Yes.")) })
			check("after another prompt", "msg_1 Do it", "msg_2 Rather do that", "msg_3 More")
			replay = append(slices.Clone(replay), chunk("user_message", "u3", "More"), chunk("agent_message", "a3", "Yes."))
			a.relaunch()
			check("after the second restart", "msg_1 Do it", "msg_2 Rather do that", "msg_3 More")

			// A fork repeats the prompts of its source.
			a.nextID = "s2"
			a.route("POST", "session/s1/fork", obj{})
			a.relaunch()
			questions := 0
			for _, m := range a.messages("s2") {
				if m["type"] == "user" {
					questions++
				}
			}
			if want := map[bool]int{true: 3, false: 2}[c.first]; questions != want {
				t.Errorf("the fork has %d questions", questions)
			}
		})
	}
}
