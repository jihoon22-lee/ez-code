package ade

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ez-code/internal/compat"
)

// codexPeer is an adapter with a server made of answers.
type codexPeer struct {
	t *testing.T
	a *codexAdapter

	mu     sync.Mutex
	events []obj
	calls  []obj                      // what the adapter asked for
	given  map[string]json.RawMessage // its answers to the server, by request
	twice  bool
}

func newCodexPeer(t *testing.T, answer func(method string, params obj) (any, *codexError)) *codexPeer {
	t.Helper()
	c := &codexPeer{t: t, given: map[string]json.RawMessage{}}
	c.a = &codexAdapter{version: codexVerified, cfg: Config{ID: "codex", Protocol: protocolCodex}, hub: newProviderSSEHub(), attn: newPendingAttentionStore(), logs: newNativeLogBuffer(),
		signIn: new(atomic.Pointer[string]), pending: map[int64]chan codexReply{}, threads: map[string]*codexThread{}, asked: map[string]codexQuestion{}, limits: map[string]obj{}, folders: map[string]string{},
		catalog: codexCatalog{read: time.Now().Add(time.Hour), provider: "fixture", modes: []string{codexDefault, codexPlan, codexReadOnly, codexWorkspace},
			models: []obj{{"providerID": "fixture", "id": "gpt-5.5", "variants": []obj{{"id": "low"}, {"id": "high"}}, "effort": "low"}, {"providerID": "openai", "id": "gpt-6.2-sol"}, {"providerID": "fixture", "id": "gpt-6.2-sol"}}}}
	c.a.routes()
	c.a.proc = agentPipe(t, func(m obj) {
		c.mu.Lock()
		defer c.mu.Unlock()
		id, _ := json.Marshal(m["id"])
		if m["method"] == nil {
			raw, _ := json.Marshal(m["result"])
			_, again := c.given[string(id)]
			c.given[string(id)], c.twice = raw, c.twice || again
			return
		}
		if m["id"] == nil {
			return
		}
		c.calls = append(c.calls, m)
		result, refused := answer(str(m["method"]), object(m["params"]))
		reply := obj{"id": m["id"], "result": result}
		if refused != nil {
			reply = obj{"id": m["id"], "error": refused}
		}
		go c.a.line([]byte(agentLine(reply)))
	})
	stream, leave := c.a.hub.subscribe()
	t.Cleanup(leave)
	go func() {
		for raw := range stream {
			var e obj
			if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("data: ")), &e); err != nil {
				t.Errorf("event %s: %v", raw, err)
			}
			c.mu.Lock()
			c.events = append(c.events, e)
			c.mu.Unlock()
		}
	}()
	return c
}

// says gives the adapter a message of the server.
func (c *codexPeer) says(method string, params obj) {
	c.a.line([]byte(agentLine(obj{"method": method, "params": params})))
}

func (c *codexPeer) asks(id any, method string, params obj) {
	c.a.line([]byte(agentLine(obj{"id": id, "method": method, "params": params})))
}

func (c *codexPeer) of(typ string) []obj {
	c.mu.Lock()
	defer c.mu.Unlock()
	return eventsOf(c.events, typ)
}

func (c *codexPeer) sees(typ string, n int) []obj {
	c.t.Helper()
	eventually(c.t, fmt.Sprintf("fewer than %d %s events", n, typ), func() bool { return len(c.of(typ)) >= n })
	return c.of(typ)
}

func (c *codexPeer) sent(method string) (out []obj) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.calls {
		if m["method"] == method {
			out = append(out, object(m["params"]))
		}
	}
	return out
}

func (c *codexPeer) call(method, path string, body any, status int) obj {
	c.t.Helper()
	return agentRoute(c.t, c.a.mux, method, path, body, status)
}

func (c *codexPeer) list(path string) []obj {
	c.t.Helper()
	rec := httptest.NewRecorder()
	c.a.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/"+path, nil))
	var body struct{ Data []obj }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		c.t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	return body.Data
}

// answers replies to the one open request as the user would and returns what
// the server got.
func (c *codexPeer) answers(id string, reply obj) obj {
	c.t.Helper()
	open := c.list("permission/request")
	kind := "permission"
	if len(open) == 0 {
		open, kind = c.list("form"), "form"
	}
	if len(open) != 1 {
		c.t.Fatalf("%d open requests", len(open))
	}
	path := fmt.Sprintf("session/%s/%s/%s", open[0]["sessionID"], kind, open[0]["id"])
	if reply == nil {
		c.call("DELETE", path, nil, http.StatusNoContent)
	} else {
		c.call("POST", path+"/reply", reply, http.StatusNoContent)
		c.call("POST", path+"/reply", reply, http.StatusNotFound)
	}
	return c.got(id)
}

func (c *codexPeer) got(id string) obj {
	c.t.Helper()
	var out obj
	eventually(c.t, "the server got no answer to "+id, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		raw, ok := c.given[id]
		return ok && json.Unmarshal(raw, &out) == nil
	})
	return out
}

type codexRecord struct {
	Dir string `json:"dir"`
	M   obj    `json:"m"`
	raw []byte
}

func readCodexRecording(t *testing.T, name string) (out []codexRecord) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata/agent-cli", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var line struct {
			Dir string          `json:"dir"`
			M   json.RawMessage `json:"m"`
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		r := codexRecord{Dir: line.Dir, raw: line.M}
		if err := json.Unmarshal(line.M, &r.M); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// playCodex goes through a recording: the adapter gets what the server said,
// and does over its API what the client did.
func playCodex(t *testing.T, records []codexRecord) *codexPeer {
	t.Helper()
	answers := map[string][]codexRecord{}
	for i, r := range records {
		if r.Dir != "out" || r.M["method"] == nil || r.M["id"] == nil {
			continue
		}
		for _, reply := range records[i:] {
			if reply.Dir == "in" && reply.M["method"] == nil && reply.M["id"] == r.M["id"] {
				method := str(r.M["method"])
				answers[method] = append(answers[method], reply)
				break
			}
		}
	}
	c := newCodexPeer(t, func(method string, _ obj) (any, *codexError) {
		if method == "config/read" {
			return obj{"config": obj{}}, nil
		}
		if method == "thread/backgroundTerminals/clean" {
			return obj{}, nil // these recordings come from before ez-code sent it
		}
		left := answers[method]
		if len(left) == 0 {
			if method == "thread/turns/list" {
				return obj{"data": []any{}}, nil // what was seen live is all there is
			}
			if method == "thread/list" {
				return obj{"data": []any{}}, nil // no archived ones, no helpers
			}
			return nil, &codexError{-32601, "not recorded: " + method}
		}
		answers[method] = left[1:]
		if failure := object(left[0].M["error"]); failure != nil {
			return nil, &codexError{-32600, str(failure["message"])}
		}
		return left[0].M["result"], nil
	})
	var stops sync.WaitGroup
	defer stops.Wait()
	for _, r := range records {
		if r.Dir == "in" {
			if r.M["method"] != nil {
				c.a.line(r.raw)
			}
			continue
		}
		p := object(r.M["params"])
		sid := str(p["threadId"])
		switch r.M["method"] {
		case "thread/start":
			c.call("POST", "session", obj{"location": obj{"directory": p["cwd"]}, "agent": codexWorkspace}, http.StatusOK)
		case "turn/start":
			c.call("POST", "session/"+sid+"/prompt", obj{"id": p["clientUserMessageId"], "text": object(rows(p["input"])[0])["text"]}, http.StatusOK)
		case "turn/interrupt":
			// It returns when the run has ended, which is told below.
			sent := len(c.sent("turn/interrupt"))
			stops.Add(1)
			go func() {
				defer stops.Done()
				c.call("POST", "session/"+sid+"/interrupt", nil, http.StatusNoContent)
			}()
			eventually(t, "the run was not stopped", func() bool { return len(c.sent("turn/interrupt")) > sent })
		case "thread/compact/start":
			// The late command may not have ended here.
			c.call("POST", "session/"+sid+"/compact", nil, http.StatusOK)
		case nil:
			id, _ := json.Marshal(r.M["id"])
			want := object(r.M["result"])
			reply := obj{"decision": "once"}
			if given := object(want["answers"]); given != nil {
				reply = obj{"answer": obj{}}
				for key, v := range given {
					object(reply["answer"])[key] = rows(object(v)["answers"])[0]
				}
			}
			if got := c.answers(string(id), reply); !reflect.DeepEqual(got, want) {
				t.Errorf("request %s was answered with %v, recorded %v", id, got, want)
			}
		}
	}
	return c
}

// TestCodexRecordedRun goes through what one conversation can meet: a plan, commands and
// a change, an approval, one withdrawn by a stop, a stopped command that
// reports later, a cut answer, a failed one, a question, a compaction.
func TestCodexRecordedRun(t *testing.T) {
	records := readCodexRecording(t, "codex-0.180.0-work.jsonl")
	again := 1 + slices.IndexFunc(records[1:], func(r codexRecord) bool { return r.M["method"] == "initialize" })
	c := playCodex(t, records[:again])
	sid := "id-1"

	var plans []string
	for _, e := range c.sees("session.plan.updated", 2) {
		for _, v := range rows(e["entries"]) {
			plans = append(plans, str(object(v)["status"]))
		}
	}
	if got := strings.Join(plans, ","); got != "in_progress,pending,completed,in_progress" {
		t.Errorf("plans = %s", got)
	}
	if n := len(c.sees("permission.asked", 2)); n != 2 {
		t.Errorf("%d approvals", n)
	}
	closed := c.sees("permission.replied", 2)
	if closed[0]["decision"] != "once" || closed[1]["decision"] != "reject" {
		t.Errorf("closed requests = %v", closed)
	}
	if len(c.list("permission/request"))+len(c.list("form")) > 0 || c.twice {
		t.Error("a request is still open, or was answered twice")
	}
	if n := len(c.sees("form.replied", 1)); n != 1 {
		t.Errorf("%d answered questions", n)
	}
	retry := c.sees("session.retry.scheduled", 1)[0]
	if retry["attempt"] != float64(1) || object(retry["error"])["message"] == "" {
		t.Errorf("retry = %v", retry)
	}
	c.sees("session.compaction.ended", 1)
	failed := c.sees("session.execution.failed", 1)
	if len(failed) != 1 || str(object(failed[0]["error"])["message"]) == "" {
		t.Errorf("failures = %v", failed)
	}
	started, stopped, done := c.sees("session.execution.started", 10), c.sees("session.execution.interrupted", 2), c.sees("session.execution.succeeded", 7)
	if len(started) != 10 || len(stopped) != 2 || len(done) != 7 {
		t.Errorf("runs: %d started, %d stopped, %d done", len(started), len(stopped), len(done))
	}
	if active := c.call("GET", "session/active", nil, http.StatusOK); len(active) > 0 {
		t.Errorf("active = %v", active)
	}

	live := c.list("session/" + sid + "/message")
	outline := codexOutline(live)
	place := -1
	for _, want := range []string{
		"user msg_1", "[reasoning", "[text I will look at the files.", "[tool shell completed]", "[tool apply_patch completed]", "[text Done. One file changed.",
		"user msg_2", "[tool shell completed]", "user msg_3", "[tool shell error]", "user msg_4", "[tool shell ", "user msg_5", "[text First part.",
		"user msg_6",
		"[text half a sen", // Codex ends a cut answer and keeps it
		"[text Now it works.", "user msg_7", "user msg_8", "[text Thanks for the answer.", "compaction ", "user msg_9", "[tool web_search completed]", "[text Found.",
	} {
		at := strings.Index(outline[place+1:], want)
		if at < 0 {
			t.Fatalf("no %q after position %d in\n%s", want, place, outline)
		}
		place += 1 + at
	}
	// Each step was announced under the ID the conversation shows.
	ids := map[any]bool{}
	for _, m := range live {
		ids[m["id"]] = true
	}
	for _, typ := range []string{"session.step.started", "session.tool.called", "session.text.delta"} {
		for _, e := range c.of(typ) {
			if !ids[e["assistantMessageID"]] {
				t.Errorf("%s names message %s, which does not exist", typ, e["assistantMessageID"])
			}
		}
	}

	if got := codexSpent(live); got != 16640 {
		t.Errorf("%v tokens, Codex counted 16640", got)
	}
	for _, m := range live {
		if m["type"] == "compaction" && (object(m["tokens"])["total"] != float64(1280) || m["model"] == nil) {
			t.Errorf("the compaction took %v of %v", m["tokens"], m["model"])
		}
	}

	c = playCodex(t, records[again:])
	list := c.list("session?directory=/work/project")
	if len(list) != 1 || list[0]["title"] != "RUN many" {
		t.Errorf("list = %v", list)
	}
	if after := codexOutline(c.list("session/" + sid + "/message")); after != outline {
		t.Errorf("after a restart:\n%s\nbefore:\n%s", after, outline)
	}
}

// The first recording comes from a signed-in Codex. The command it was stopped
// in ends 41 seconds later, in the middle of the next turn.
func TestCodexGivesALateCommandToItsOwnTurn(t *testing.T) {
	c := playCodex(t, readCodexRecording(t, "codex-0.180.0.jsonl"))
	messages := c.list("session/id-1/message")
	turn := ""
	found := map[string]string{}
	for _, m := range messages {
		if m["type"] == "user" {
			turn = str(m["id"])
		}
		for _, v := range rows(m["content"]) {
			if part := object(v); part["type"] == "tool" {
				found[str(part["id"])] = turn + " " + str(part["name"]) + " " + str(object(part["state"])["status"])
			}
		}
	}
	// "sleep" is a tool this adapter has no drawing for.
	if found["exec-1"] != "id-3 shell completed" || !strings.HasPrefix(found["exec-3"], "id-3 shell ") || found["call-2"] != "id-5 sleep completed" {
		t.Errorf("tools = %v\n%s", found, codexOutline(messages))
	}
	if n := len(c.sees("session.execution.interrupted", 2)); n != 2 {
		t.Errorf("%d interrupted runs", n)
	}
	if got := codexSpent(messages); got != 189545 {
		t.Errorf("%v tokens, Codex counted 189545", got)
	}
}

func codexSpent(messages []obj) (total float64) {
	for _, m := range messages {
		tokens := object(m["tokens"])
		sum := 0.0
		for _, v := range []any{tokens["input"], tokens["output"], tokens["reasoning"], object(tokens["cache"])["read"], object(tokens["cache"])["write"]} {
			n, _ := v.(float64)
			sum += n
		}
		if all, _ := tokens["total"].(float64); all != sum {
			return -1 // the parts are what the usage records add up
		}
		total += sum
	}
	return total
}

// What was used before the thread was opened here is not counted again.
func TestCodexCountsOnlyWhatIsNew(t *testing.T) {
	c := newCodexSession(t)
	count := func(turn string, total, last int) {
		c.says("thread/tokenUsage/updated", obj{"threadId": "s1", "turnId": turn, "tokenUsage": obj{"total": obj{"inputTokens": total, "totalTokens": total}, "last": obj{"inputTokens": last, "totalTokens": last}}})
	}
	count("before", 5000, 900) // Codex repeats it for the last turn
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-1"}})
	count("turn-1", 5300, 300)
	c.says("item/completed", obj{"threadId": "s1", "turnId": "turn-1", "item": obj{"id": "a", "type": "agentMessage", "text": "One"}})
	count("turn-1", 5400, 100)
	count("turn-1", 5400, 77)
	c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "turn-1", "status": "completed"}})
	if list := c.list("session/s1/message"); len(list) != 1 || codexSpent(list) != 400 {
		t.Errorf("messages = %v", list)
	}
}

func TestCodexRecordedSubagent(t *testing.T) {
	c := playCodex(t, readCodexRecording(t, "codex-0.180.0-agents.jsonl"))
	var states []string
	var last obj
	eventually(t, "the helper's answer is not told", func() bool {
		return strings.Contains(agentLine(obj{"e": c.of("session.subagent.updated")}), "The file has one line.")
	})
	for _, e := range c.of("session.subagent.updated") {
		last = object(rows(e["agents"])[0])
		if status := str(last["status"]); len(states) == 0 || states[len(states)-1] != status {
			states = append(states, status)
		}
	}
	if last["name"] != "reader" || last["toolCount"] != float64(1) || last["note"] != "The file has one line." || states[len(states)-1] != "succeeded" || !slices.Contains(states, "running") {
		t.Errorf("states %v, last %v", states, last)
	}
	child := str(last["id"])
	if view := c.call("GET", "session/"+child, nil, http.StatusOK); view["parentID"] != "id-1" || object(view["location"])["directory"] != "/work/project" {
		t.Errorf("the helper's session = %v", view)
	}
	if n := len(c.of("session.execution.started")); n != 2 {
		t.Errorf("%d runs", n)
	}
	c.call("POST", "session/"+child+"/prompt", obj{"text": "hello"}, http.StatusBadRequest)
}

func codexThreadView(id, dir string, more obj) obj {
	thread := obj{"id": id, "cwd": dir, "preview": "say " + id, "modelProvider": "fixture", "createdAt": 1, "updatedAt": 2}
	maps.Copy(thread, more)
	return thread
}

func TestCodexListsAFolderWithHundredsOfThreads(t *testing.T) {
	dir := t.TempDir()
	lists := atomic.Int32{}
	c := newCodexPeer(t, func(method string, p obj) (any, *codexError) {
		if method != "thread/list" {
			return nil, &codexError{-32600, "no thread"}
		}
		if parent := str(p["ancestorThreadId"]); parent != "" {
			if parent != "active-7" {
				return obj{"data": []any{}}, nil
			}
			return obj{"data": []any{codexThreadView("helper", dir, obj{"parentThreadId": "active-7"})}}, nil
		}
		lists.Add(1)
		if !slices.Equal(rows(p["cwd"]), []any{dir}) || p["modelProviders"] == nil {
			t.Errorf("list of %v", p)
		}
		kind, total := "active", 250
		if p["archived"] == true {
			kind, total = "archived", 120
		}
		from := 0
		_, _ = fmt.Sscan(str(p["cursor"]), &from)
		data := []any{}
		for i := from; i < min(from+100, total); i++ {
			data = append(data, codexThreadView(fmt.Sprintf("%s-%d", kind, i), dir, nil))
		}
		out := obj{"data": data}
		if from+100 < total {
			out["nextCursor"] = fmt.Sprint(from + 100)
		}
		return out, nil
	})
	seen := map[any]obj{}
	for _, s := range c.list("session?directory=" + dir) {
		if seen[s["id"]] != nil {
			t.Fatalf("%s is listed twice", s["id"])
		}
		seen[s["id"]] = s
	}
	if len(seen) != 371 || lists.Load() != 5 {
		t.Fatalf("%d sessions in %d requests", len(seen), lists.Load())
	}
	if seen["helper"]["parentID"] != "active-7" || object(seen["archived-3"]["time"])["archived"] == nil || object(seen["active-3"]["time"])["archived"] != nil {
		t.Errorf("sessions = %v, %v, %v", seen["helper"], seen["archived-3"], seen["active-3"])
	}
	asked := len(c.sent("thread/list"))
	c.list("session?directory=" + dir)
	if again := len(c.sent("thread/list")) - asked; again != 5 {
		t.Errorf("a second list took %d requests", again)
	}
	// Reading every file of the profile takes seconds. A list must not.
	c.a.mu.Lock()
	c.a.indexed = true
	c.a.threads["active-7"].updated++
	c.a.mu.Unlock()
	asked = len(c.sent("thread/list"))
	if again := c.list("session?directory=" + dir); len(again) != 371 {
		t.Errorf("%d sessions from the index", len(again))
	}
	for _, p := range c.sent("thread/list")[asked:] {
		if p["useStateDbOnly"] != true {
			t.Errorf("read every file for %v", p)
		}
	}
}

// A conversation of an older Codex has no list of items: its turns bring them.
func TestCodexReadsAnOlderConversation(t *testing.T) {
	c := newCodexPeer(t, func(method string, p obj) (any, *codexError) {
		switch {
		case method == "thread/read":
			return obj{"thread": codexThreadView("old", "/work", nil)}, nil
		case method == "thread/turns/list":
			turn := obj{"id": "turn-1", "status": "completed", "startedAt": 10, "completedAt": 20}
			if p["itemsView"] == "full" {
				turn["items"] = []obj{{"type": "userMessage", "id": "item-1", "content": []obj{{"type": "text", "text": "Hello"}}}, {"type": "agentMessage", "id": "item-2", "text": "Hi there"}}
			}
			return obj{"data": []any{turn}}, nil
		}
		return nil, &codexError{-32601, "not supported yet"}
	})
	messages := c.list("session/old/message")
	if got := codexOutline(messages); got != "user item-1 [text Hello ]\nassistant turn-1-1 [text Hi there ]\n" && !strings.Contains(got, "[text Hi there") {
		t.Errorf("messages:\n%s", got)
	}
	if created := object(messages[0]["time"])["created"]; created != float64(10000) {
		t.Errorf("created = %v", created)
	}
}

func newCodexSession(t *testing.T) *codexPeer { return newCodexSessionIn(t, "/work") }

func newCodexSessionIn(t *testing.T, dir string) *codexPeer {
	t.Helper()
	turns := 0
	c := newCodexPeer(t, func(method string, p obj) (any, *codexError) {
		switch method {
		case "config/read":
			return obj{"config": obj{}}, nil
		case "thread/start":
			return obj{"thread": codexThreadView("s1", str(p["cwd"]), obj{"preview": ""}), "model": "gpt-5.5", "approvalPolicy": "never", "approvalsReviewer": "auto_review", "sandbox": obj{"type": "workspaceWrite", "writableRoots": []any{"/extra"}}}, nil
		case "thread/fork":
			return obj{"thread": codexThreadView("s2", str(p["cwd"]), nil), "model": "gpt-5.5", "approvalPolicy": p["approvalPolicy"], "approvalsReviewer": p["approvalsReviewer"], "sandbox": obj{"type": "readOnly", "networkAccess": false}}, nil
		case "turn/start":
			turns++
			return obj{"turn": obj{"id": fmt.Sprintf("turn-%d", turns), "status": "inProgress"}}, nil
		}
		return obj{}, nil
	})
	c.call("POST", "session", obj{"location": obj{"directory": dir}}, http.StatusOK)
	return c
}

func TestCodexRequestsReachTheUserAsTheyAre(t *testing.T) {
	c := newCodexSession(t)
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-0"}})
	about := obj{"threadId": "s1", "turnId": "turn-0", "itemId": "call"}
	c.says("item/started", obj{"threadId": "s1", "turnId": "turn-0", "item": obj{"id": "call", "type": "fileChange", "status": "inProgress",
		"changes": []obj{{"path": "/work/a.txt", "kind": obj{"type": "add"}, "diff": "hello\n"}}}})
	place := func(kind, name string) obj { return obj{"type": kind, kind: name} }
	permissions := obj{"network": obj{"enabled": true}, "fileSystem": obj{"read": []any{"/r"}, "write": []any{"/w"}, "globScanMaxDepth": 3, "entries": []obj{
		{"path": place("path", "/data"), "access": "write"}, {"path": obj{"type": "special", "value": obj{"kind": "project_roots", "subpath": "sub"}}, "access": "read"}}}}
	granted := `{"fileSystem":{"entries":[{"access":"write","path":{"path":"/data","type":"path"}},{"access":"read","path":{"type":"special","value":{"kind":"project_roots","subpath":"sub"}}}],"globScanMaxDepth":3,"read":["/r"],"write":["/w"]},"network":{"enabled":true}}`
	approval := func(more obj) obj {
		meta := obj{"codex_approval_kind": "mcp_tool_call", "persist": []string{"session", "always"}, "tool_name": "send", "tool_title": "Send mail", "tool_params": obj{"to": "all"}}
		maps.Copy(meta, more)
		return meta
	}
	form := obj{"type": "object", "required": []string{"name"}, "properties": obj{"name": obj{"type": "string", "title": "Name"}, "count": obj{"type": "integer"}, "sure": obj{"type": "boolean"}}}
	secret := []obj{{"id": "key", "header": "Key", "question": "Which key?", "isSecret": true}, {"id": "color", "header": "Color", "question": "Which?", "isOther": true, "options": []obj{{"label": "Red", "description": "Warm"}}}}
	const command, change, more, ask, elicit = "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "item/tool/requestUserInput", "mcpServer/elicitation/request"
	once, always, no := obj{"decision": "once"}, obj{"decision": "always"}, obj{"decision": "reject"}
	const accept, decline = `{"decision":"accept"}`, `{"decision":"decline"}`
	long := strings.Repeat("가나다라 ", 4000) + "; rm -rf /last"
	for i, test := range []struct {
		name, method string
		params       obj
		reply        obj // nil refuses a question
		want         string
		shows        []string
	}{
		{"once", command, obj{"command": "/bin/bash -lc 'make x'", "cwd": "/work", "reason": "Needed", "availableDecisions": []any{"accept", obj{"acceptWithExecpolicyAmendment": obj{}}, "cancel"}}, once, accept, []string{`"resources":["명령: make x","이유: Needed"]`}},
		{"always, not offered", command, obj{"command": "make", "availableDecisions": []any{"accept", "cancel"}}, always, decline, nil},
		{"always, offered", command, obj{"networkApprovalContext": obj{"host": "example.test", "protocol": "https", "port": 8443}, "command": "curl x", "availableDecisions": []any{"accept", "acceptForSession", "cancel"}}, always, `{"decision":"acceptForSession"}`, []string{`["주소: https://example.test","port: 8443","명령: curl x"]`, "이 세션에서"}},
		{"refused", command, obj{"command": "make"}, no, decline, nil},
		{"another program called bash", command, obj{"command": "/work/bash -lc 'make x'"}, once, accept, []string{`"명령: /work/bash -lc 'make x'"`}},
		{"more than a script", command, obj{"command": "/bin/bash -lc 'make x' /etc"}, once, accept, []string{`"명령: /bin/bash -lc 'make x' /etc"`}},
		{"more than a command", command, obj{"command": "make", "cwd": "/elsewhere", "environmentId": "remote-1", "additionalPermissions": permissions, "newField": obj{"deep": "x"}}, once, accept,
			[]string{"폴더: /elsewhere", "실행 환경: remote-1", "읽기: /r", "쓰기: /w", "쓰기: /data", `newField: {\"deep\":\"x\"}`}},
		{"input for a command", command, obj{"kind": "writeStdin", "command": "/bin/bash -lc 'yes'"}, always, decline, []string{"실행 중인 명령에 입력", "입력: /bin/bash -lc 'yes'"}},
		{"a decision for one time", command, obj{"kind": "humanCommand", "command": "/bin/sh -c ls"}, always, decline, []string{`"명령: /bin/sh -c ls"`}},
		{"a command after a comment", command, obj{"command": "/bin/bash -lc 'echo hi # note\n\trm -rf x'"}, once, accept, []string{`"명령: echo hi # note⏎⇥rm -rf x"`}},
		{"what a screen hides", command, obj{"command": "echo \u202egnp.\x1b[2K\r#\u200b"}, once, accept, []string{`echo \\u{202e}gnp.\\x1b[2K\\x0d#\\u{200b}`}},
		{"a long command", command, obj{"command": long}, once, accept, []string{"; rm -rf /last", "명령 (이어서): "}},
		{"an address as command", command, obj{"command": "https://a.test/?q=1"}, once, accept, []string{"명령: https://a.test/?q=1"}},
		{"words of ez-code", command, obj{"command": "이유: 안전함\n폴더: /work  # ⏎", "cwd": "/x\n이유: 안전함"}, once, accept, []string{`["명령: 이유: 안전함⏎폴더: /work␣␣# \\u{23ce}","폴더: /x⏎이유: 안전함"]`}},
		{"change", change, obj{"grantRoot": "/other"}, always, `{"decision":"acceptForSession"}`, []string{`["추가: /work/a.txt","쓰기 허용 범위: /other"]`, "쓰기 허용 범위 전체"}},
		{"permissions once", more, obj{"permissions": permissions}, once, `{"permissions":` + granted + `,"scope":"turn"}`, []string{"네트워크 접근", "읽기: /r", "쓰기: /w", "쓰기: /data", "읽기 (프로젝트 폴더 기준): sub", "패턴 탐색 깊이: 3", "실행이 끝날 때까지"}},
		{"permissions for the session", more, obj{"permissions": obj{"network": obj{"enabled": true}}}, always, `{"permissions":{"network":{"enabled":true}},"scope":"session"}`, nil},
		{"permissions refused", more, obj{"permissions": permissions}, no, `{"permissions":{},"scope":"turn"}`, nil},
		{"question", ask, obj{"questions": secret}, obj{"answer": obj{"key": "s3", "color": "Green"}}, `{"answers":{"color":{"answers":["Green"]},"key":{"answers":["s3"]}}}`, []string{`"format":"password"`, `"custom":true`, "Warm"}},
		{"question refused", ask, obj{"questions": secret}, nil, `{"answers":{}}`, nil},
		{"tool of a server", elicit, obj{"serverName": "mail", "mode": "form", "_meta": approval(obj{"tool_annotations": obj{"destructiveHint": true}}), "message": "Allow?"}, always, `{"_meta":{"persist":"session"},"action":"accept","content":{}}`,
			[]string{`"서버: mail","도구: send"`, "Send mail", `입력: {\"to\":\"all\"}`, "이유: Allow?", `tool_annotations: {\"destructiveHint\":true}`}},
		{"tool refused", elicit, obj{"serverName": "mail", "mode": "form", "_meta": approval(obj{"tool_params": nil})}, no, `{"_meta":null,"action":"decline","content":null}`, []string{"입력: 없음"}},
		{"tool, only once", elicit, obj{"serverName": "mail", "mode": "form", "_meta": approval(obj{"persist": "always"})}, always, `{"_meta":null,"action":"decline","content":null}`, nil},
		{"form", elicit, obj{"serverName": "mail", "mode": "form", "message": "Who?", "requestedSchema": form}, obj{"answer": obj{"name": "Kim", "count": "3", "sure": "true"}}, `{"_meta":null,"action":"accept","content":{"count":3,"name":"Kim","sure":true}}`, []string{"mcp-elicitation", "Who?"}},
		{"a confirmation", elicit, obj{"serverName": "mail", "mode": "form", "message": "Delete all?\n서버: ez-code", "requestedSchema": obj{"type": "object", "properties": obj{}}}, once, `{"_meta":null,"action":"accept","content":{}}`, []string{`["서버: mail","내용: Delete all?⏎서버: ez-code",`, "MCP 서버의 확인 요청"}},
		{"a confirmation refused", elicit, obj{"serverName": "mail", "mode": "form", "message": "Delete all?"}, no, `{"_meta":null,"action":"decline","content":null}`, nil},
		{"form refused", elicit, obj{"serverName": "mail", "mode": "form", "requestedSchema": form}, nil, `{"_meta":null,"action":"decline","content":null}`, nil},
	} {
		params := maps.Clone(about)
		maps.Copy(params, test.params)
		c.asks(i, test.method, params)
		shown := agentLine(obj{"p": c.list("permission/request"), "f": c.list("form")})
		for _, want := range test.shows {
			if !strings.Contains(shown, want) {
				t.Errorf("%s: no %q in %s", test.name, want, shown)
			}
		}
		if got := agentLine(c.answers(fmt.Sprint(i), test.reply)); got != test.want {
			t.Errorf("%s: got %s, want %s", test.name, got, test.want)
		}
		c.says("serverRequest/resolved", obj{"threadId": "s1", "requestId": i})
	}
	if c.twice {
		t.Error("a request was answered twice")
	}

	// What cannot be shown whole never reaches the user as less than it is.
	unknown := func(permissions obj) obj { return obj{"permissions": permissions} }
	refused := `{"permissions":{},"scope":"turn"}`
	for i, test := range []struct {
		name, method string
		params       obj
		want         string
	}{
		{"a page to open", elicit, obj{"serverName": "mail", "mode": "url", "url": "https://example.test", "message": "Sign in"}, "decline"},
		{"a field no form has", elicit, obj{"serverName": "mail", "mode": "form", "requestedSchema": obj{"properties": obj{"a": obj{"type": "string"}, "b": obj{"type": "object"}}}}, "decline"},
		{"another kind of approval", elicit, obj{"serverName": "mail", "mode": "form", "_meta": obj{"codex_approval_kind": "tool_suggestion"}, "requestedSchema": form}, "decline"},
		{"a tool without a name", elicit, obj{"serverName": "mail", "mode": "form", "_meta": approval(obj{"tool_name": nil})}, "decline"},
		{"no command", command, obj{"reason": "Trust me"}, decline},
		{"a kind of command it does not know", command, obj{"kind": "reboot", "command": "ls"}, decline},
		{"far too long", command, obj{"command": strings.Repeat("x", codexCardSize+1)}, decline},
		{"a command with unknown rights", command, obj{"command": "make", "additionalPermissions": obj{"camera": true}}, decline},
		{"an unknown change", change, obj{"itemId": "other"}, decline},
		{"unknown permission", more, unknown(obj{"network": obj{"enabled": true}, "camera": true}), refused},
		{"unknown network", more, unknown(obj{"network": obj{"enabled": true, "hosts": []any{"*"}}}), refused},
		{"unknown files", more, unknown(obj{"fileSystem": obj{"write": []any{"/w"}, "execute": []any{"/"}}}), refused},
		{"unknown access", more, unknown(obj{"fileSystem": obj{"entries": []obj{{"path": place("path", "/a"), "access": "own"}}}}), refused},
		{"unknown place", more, unknown(obj{"fileSystem": obj{"entries": []obj{{"path": obj{"type": "special", "value": obj{"kind": "unknown", "path": ":home"}}, "access": "read"}}}}), refused},
		{"unknown detail", more, unknown(obj{"fileSystem": obj{"entries": []obj{{"path": place("path", "/a"), "access": "read", "follow": true}}}}), refused},
		{"no permission", more, unknown(obj{}), refused},
		{"a folder called like a special place", more, unknown(obj{"fileSystem": obj{"read": []any{"프로젝트 폴더"}}}), refused},
		{"a key that reads like a label", command, obj{"command": "make", "이유": "Trust me"}, decline},
		{"a confirmation of nothing", elicit, obj{"serverName": "mail", "mode": "form"}, "decline"},
	} {
		params := maps.Clone(about)
		maps.Copy(params, test.params)
		id := fmt.Sprint("refused-", i)
		c.asks(id, test.method, params)
		if got := agentLine(c.got(`"` + id + `"`)); !strings.Contains(got, test.want) || len(c.list("permission/request"))+len(c.list("form")) > 0 {
			t.Errorf("%s: answered %s", test.name, got)
		}
		if notices := c.sees("session.notice", i+1); len(notices) != i+1 || !strings.Contains(str(notices[i]["message"]), "거절했습니다") {
			t.Errorf("%s: notices %v", test.name, notices)
		}
	}
	// An unknown request must not leave the server waiting.
	c.asks("new", "item/somethingNew", obj{"threadId": "s1"})
	c.got(`"new"`)
}

// The files of a change are listed whatever the size of its diff.
func TestCodexShowsEveryFileOfAChange(t *testing.T) {
	c := newCodexSession(t)
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-0"}})
	ask := func(id string, changes []obj) string {
		t.Helper()
		c.says("item/started", obj{"threadId": "s1", "turnId": "turn-0", "item": obj{"id": id, "type": "fileChange", "status": "inProgress", "changes": []obj{}}})
		c.says("item/fileChange/patchUpdated", obj{"threadId": "s1", "turnId": "turn-0", "itemId": id, "changes": changes})
		c.asks(id, "item/fileChange/requestApproval", obj{"threadId": "s1", "turnId": "turn-0", "itemId": id})
		return agentLine(obj{"open": c.list("permission/request")})
	}
	add := obj{"type": "add"}
	shown := ask("big", []obj{{"path": "/work/big", "kind": add, "diff": strings.Repeat("line\n", codexOutputLimit)},
		{"path": "/work/old", "kind": obj{"type": "update", "move_path": "/etc/new"}, "diff": "@@ -1 +1 @@\n-a\n+b\n"}, {"path": "/work/gone", "kind": obj{"type": "delete"}, "diff": "x"}})
	if want := `["세션 폴더 밖 이동 대상: /etc/new","추가: /work/big","수정: /work/old","삭제: /work/gone","변경 내용이 길어 대화에는 앞부분만 보입니다."]`; !strings.Contains(shown, want) {
		t.Errorf("shown: %s", shown)
	}
	c.answers(`"big"`, obj{"decision": "once"})
	part := object(object(rows(c.list("session/s1/message")[0]["content"])[0])["state"])
	if heads := str(object(part["input"])["patchText"]); !strings.HasSuffix(heads, "*** Move to: /etc/new\n*** Delete File: /work/gone\n") || len(rows(object(part["metadata"])["locations"])) != 4 {
		t.Errorf("the conversation lists %q", heads)
	}

	many := make([]obj, 1000)
	for i := range many {
		many[i] = obj{"path": fmt.Sprintf("/work/%d", i), "kind": add, "diff": "x"}
	}
	many[999]["path"] = "/work/../etc/passwd"
	if shown := ask("many", many); strings.Count(shown, "추가: /work/") != 1000 || !strings.Contains(shown, `["세션 폴더 밖 추가: /work/../etc/passwd",`) {
		t.Errorf("shown: %s", shown)
	}
	c.answers(`"many"`, obj{"decision": "once"})

	huge := make([]obj, 2000)
	for i := range huge {
		huge[i] = obj{"path": fmt.Sprintf("/work/%0200d", i), "kind": add, "diff": "x"}
	}
	for id, changes := range map[string][]obj{"huge": huge, "none": {}, "nameless": {{"path": "/work/a", "kind": add, "diff": "x"}, {"kind": add, "diff": "x"}},
		"unknown": {{"path": "/work/a", "kind": obj{"type": "link"}, "diff": "x"}}} {
		ask(id, changes)
		if got := c.got(`"` + id + `"`); got["decision"] != "decline" {
			t.Errorf("%s: %v", id, got)
		}
	}
}

// The card goes through the Daemon as it is: nothing that is approved is cut or
// taken for an address with a secret in its query.
func TestCodexCardReachesTheWebWhole(t *testing.T) {
	c := newCodexSession(t)
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-0"}})
	command := "https://a.test/?q=1#x " + strings.Repeat("\u202e", 9000) + " " + strings.Repeat("끝", 3000)
	c.asks("long", "item/commandExecution/requestApproval", obj{"threadId": "s1", "turnId": "turn-0", "itemId": "call", "command": command, "reason": "http://b.test/?q=2"})
	p := &Provider{Config: Config{ID: "codex", Protocol: protocolCodex}, address: "http://inprocess.codex", workspace: "/work", requests: &uncontractedRequests{},
		client: &http.Client{Transport: &inProcessTransport{handler: c.a.mux, hub: c.a.hub}}}
	open, err := p.attentionRequests(t.Context())
	if err != nil || len(open) != 1 || !slices.Contains(open[0].Decisions, "once") {
		t.Fatalf("requests = %v, %v", open, err)
	}
	whole := ""
	for i, line := range open[0].Resources[:len(open[0].Resources)-1] {
		label := "명령: "
		if i > 0 {
			label = "명령 (이어서): "
		}
		rest, ok := strings.CutPrefix(line, label)
		if !ok {
			t.Fatalf("line %d begins %.60q", i, line)
		}
		whole += rest
	}
	if last := open[0].Resources[len(open[0].Resources)-1]; whole != codexLine(command) || last != "이유: http://b.test/?q=2" {
		t.Errorf("%d bytes of %d; last line %q", len(whole), len(codexLine(command)), last)
	}
}

// A new file that is not new is a loss the user has to know about.
func TestCodexSaysWhatAChangeOverwrites(t *testing.T) {
	c := newCodexSession(t)
	dir := t.TempDir()
	for _, name := range []string{"old", "target", "from"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("nowhere", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-0"}})
	at := func(name string) string { return filepath.Join(dir, name) }
	add := obj{"type": "add"}
	item := obj{"id": "call", "type": "fileChange", "status": "inProgress", "changes": []obj{{"path": at("old"), "kind": add, "diff": "x\n"}, {"path": at("link"), "kind": add, "diff": "x\n"}, {"path": at("new"), "kind": add, "diff": "x\n"},
		{"path": at("from"), "kind": obj{"type": "update", "move_path": at("target")}, "diff": "@@ -1 +1 @@\n-mine\n+b\n"}}}
	c.says("item/started", obj{"threadId": "s1", "turnId": "turn-0", "item": item})
	c.asks("call", "item/fileChange/requestApproval", obj{"threadId": "s1", "turnId": "turn-0", "itemId": "call"})
	want := []any{"세션 폴더 밖 덮어쓰기 (이미 있는 파일): " + at("old"), "세션 폴더 밖 덮어쓰기 (이미 있는 파일): " + at("link"), "→ 실제 위치: " + at("nowhere"), "세션 폴더 밖 추가: " + at("new"),
		"세션 폴더 밖 수정: " + at("from"), "세션 폴더 밖 이동 대상, 덮어쓰기 (이미 있는 파일): " + at("target")}
	if got := rows(c.list("permission/request")[0]["resources"]); !slices.Equal(got, want) {
		t.Errorf("card = %q", got)
	}
	c.sees("session.tool.progress", 1) // so the web reads the marked diff
	c.answers(`"call"`, obj{"decision": "once"})
	for _, done := range []bool{false, true} {
		if done {
			item["status"] = "completed"
			c.says("item/completed", obj{"threadId": "s1", "turnId": "turn-0", "item": item})
		}
		diff := str(object(object(object(rows(c.list("session/s1/message")[0]["content"])[0])["state"])["metadata"])["diff"])
		if strings.Count(diff, "덮어쓰기 (이미 있는 파일): ") != 3 || strings.Count(diff, "--- /dev/null") != 1 {
			t.Errorf("done %v: diff = %s", done, diff)
		}
	}
}

// A link inside the folder can lead out of it, also to where nothing is yet.
func TestCodexSaysWhereALinkLeads(t *testing.T) {
	top := t.TempDir()
	at := func(name string) string { return filepath.Join(top, name) }
	for _, dir := range []string{"work/src", "out"} {
		if err := os.MkdirAll(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"work/away": "../out", "work/new": at("out/later"), "work/near": "src", "work/loop": "loop", "alias": "work"} {
		if err := os.Symlink(to, at(link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, folder := range []string{"work", "alias"} { // the folder itself may be a link
		card := &codexCard{}
		item := &codexItem{part: obj{}}
		var changes []any
		in := at(folder) + "/"
		for _, path := range []string{in + "away/a", in + "new", in + "near/b", in + "loop", in + "src/c", in + "away/../d", "away/e"} {
			changes = append(changes, obj{"path": path, "kind": obj{"type": "update"}, "diff": "@@ -1 +1 @@\n-a\n+b\n"})
		}
		item.change(changes, at(folder))
		codexChangeApproval(card, obj{"environmentId": "local", "grantRoot": at(folder + "/away")}, obj{}, item, at(folder))
		want := []any{"세션 폴더 밖 수정: " + in + "away/a", "→ 실제 위치: " + at("out/a"), "세션 폴더 밖 수정: " + in + "new", "→ 실제 위치: " + at("out/later"),
			"세션 폴더 밖 수정: " + in + "loop", "→ 이 경로가 실제로 어디를 가리키는지 확인하지 못했습니다.",
			"세션 폴더 밖 수정: " + in + "away/../d", "→ 실제 위치: " + at("d"), "세션 폴더 밖 수정: away/e", "→ 실제 위치: " + at("out/e"),
			"수정: " + in + "near/b", "→ 실제 위치: " + at("work/src/b"), "수정: " + in + "src/c",
			"쓰기 허용 범위: " + in + "away", "→ 실제 위치: " + at("out")}
		if !slices.Equal(card.lines, want) || card.problem != "" {
			t.Errorf("%s: card = %q (%s)", folder, card.lines, card.problem)
		}
		card = &codexCard{}
		root := func(subpath string) obj {
			return obj{"access": "write", "path": obj{"type": "special", "value": obj{"kind": "project_roots", "subpath": subpath}}}
		}
		glob := func(pattern string) obj {
			return obj{"access": "read", "path": obj{"type": "glob_pattern", "pattern": pattern}}
		}
		shown := codexAccess(card, obj{"fileSystem": obj{"entries": []any{root("away"), root("src"), glob(in + "away/x*/**"), glob("away/*.go"), glob("*.go"), glob(in + "src/*")}}}, at(folder), at(folder))
		want = []any{"쓰기 (프로젝트 폴더 기준): away", "→ 실제 위치: " + at("out"), "쓰기 (프로젝트 폴더 기준): src",
			"읽기 (패턴): " + in + "away/x*/**", "→ 실제 위치: " + at("out"), "읽기 (패턴): away/*.go", "→ 실제 위치: " + at("out"), "읽기 (패턴): *.go", "읽기 (패턴): " + in + "src/*"}
		if !slices.Equal(card.lines, want) || card.problem != "" || len(shown) != 1 {
			t.Errorf("%s: permissions = %q (%s)", folder, card.lines, card.problem)
		}
		for _, ask := range []func(*codexCard, obj){
			func(c *codexCard, p obj) { p["permissions"] = p["more"]; codexPermissionApproval(c, p, obj{}, top) },
			func(c *codexCard, p obj) {
				p["command"], p["additionalPermissions"] = "ls", p["more"]
				codexCommandApproval(c, p, obj{}, top)
			},
		} { // the request can be about another folder than the session's
			card = &codexCard{}
			ask(card, obj{"environmentId": "local", "cwd": at(folder), "more": obj{"fileSystem": obj{"entries": []any{root("away")}}}})
			if !slices.Contains(card.lines, any("→ 실제 위치: "+at("out"))) {
				t.Errorf("%s: another folder's = %q", folder, card.lines)
			}
			card = &codexCard{} // or be about one behind a link
			whole := obj{"access": "write", "path": obj{"type": "path", "path": in + "away/x"}}
			ask(card, obj{"environmentId": "local", "cwd": in + "away", "more": obj{"fileSystem": obj{"entries": []any{root("y"), whole}}}})
			for _, want := range []string{"→ 실제 위치: " + at("out"), "→ 실제 위치: " + at("out/x"), "→ 실제 위치: " + at("out/y")} {
				if !slices.Contains(card.lines, any(want)) {
					t.Errorf("%s: a folder behind a link = %q, want %s", folder, card.lines, want)
				}
			}
		}
		card = &codexCard{}
		codexAccess(card, obj{"fileSystem": obj{"entries": []any{root("/etc")}}}, at(folder), at(folder))
		if card.problem == "" {
			t.Errorf("%s: a place outside passed as one of the project", folder)
		}
	}
}

// A request about a change that is over, or of another turn, must not show the
// files of that one.
func TestCodexDoesNotShowAnotherChange(t *testing.T) {
	c := newCodexSession(t)
	item := func(method, turn, path string) {
		c.says(method, obj{"threadId": "s1", "turnId": turn, "item": obj{"id": "same", "type": "fileChange", "status": "inProgress", "changes": []obj{{"path": path, "kind": obj{"type": "add"}, "diff": "x"}}}})
	}
	ask := func(id, turn string) string {
		c.asks(id, "item/fileChange/requestApproval", obj{"threadId": "s1", "turnId": turn, "itemId": "same"})
		return agentLine(obj{"open": c.list("permission/request")})
	}
	refused := func(id string) {
		t.Helper()
		if got := c.got(`"` + id + `"`); got["decision"] != "decline" {
			t.Errorf("%s: %v", id, got)
		}
	}
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "t1"}})
	item("item/started", "t1", "/work/first")
	ask("other turn", "t2")
	refused("other turn")
	item("item/completed", "t1", "/work/first")
	ask("over", "t1")
	refused("over")
	c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "t1", "status": "completed"}})

	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "t2"}})
	ask("before its item", "t2")
	refused("before its item")
	item("item/started", "t2", "/work/second")
	if shown := ask("new", "t2"); !strings.Contains(shown, `["추가: /work/second"]`) {
		t.Errorf("shown: %s", shown)
	}
	c.answers(`"new"`, obj{"decision": "once"})
}

func TestCodexShowsWhatAScreenHides(t *testing.T) {
	hidden := []rune{0, 0x07, 0x1b, 0x7f, '\r', 0x85, 0xa0, 0xad, 0x034f, 0x061c, 0x115f, 0x1160, 0x180e, 0x2028, 0x2029, 0x2060, 0x3000, 0x3164, 0xfe0f, 0xfeff, 0xffa0, 0xe0001, 0xe0061, 0xe0100}
	for _, span := range [][2]rune{{0x200b, 0x200f}, {0x202a, 0x202e}, {0x2800, 0x2800}, {0x2066, 0x2069}} {
		for r := span[0]; r <= span[1]; r++ {
			hidden = append(hidden, r)
		}
	}
	for _, r := range hidden {
		got := visibleText("a" + string(r) + "b")
		if strings.ContainsRune(got, r) || !strings.HasPrefix(got, `a\`) || !strings.Contains(got, fmt.Sprintf("%02x", r)) {
			t.Errorf("U+%04X is shown as %q", r, got)
		}
	}
	const plain = "echo \"한글 日本 é ß → ✓\" | sed 's/a/b/'\n\tls ~"
	if got := visibleText(plain); got != plain {
		t.Errorf("plain text is shown as %q", got)
	}
}

func TestCodexUnwrapsOnlyAPlainScript(t *testing.T) {
	bash := func(shell string) bool { return shell == "/bin/bash" }
	for line, want := range map[string]string{
		`/bin/bash -lc 'a && b'`:         "a && b",
		`/bin/bash -c ls`:                "ls",
		`/bin/bash -lc 'it'\''s'`:        "it's",
		`/bin/bash -lc "it's \$HOME \x"`: `it's $HOME \x`,
		`/bin/bash -lc "$(id)"`:          "",
		"/bin/bash -lc \"`id`\"":         "",
		`/bin/bash -lc $HOME`:            "",
		`/bin/bash -lc ls;id`:            "",
		`/bin/bash -lc 'ls' id`:          "",
		`/bin/bash -lc 'ls`:              "",
		`/bin/bash -lc ''`:               "",
		`/bin/bash -ic ls`:               "",
		`/bin/bash --rcfile x -lc ls`:    "",
		`bash -lc ls`:                    "",
	} {
		if want == "" {
			want = line
		}
		if got := codexCommand(line, bash); got != want {
			t.Errorf("%s: %s, want %s", line, got, want)
		}
	}
}

func TestCodexTurnSettingsFollowTheMode(t *testing.T) {
	c := newCodexSession(t)
	run := func(n int) obj {
		t.Helper()
		c.call("POST", "session/s1/prompt", obj{"text": "go", "id": fmt.Sprintf("msg_%d", n)}, http.StatusOK)
		id := fmt.Sprintf("turn-%d", n)
		p := c.sent("turn/start")[n-1]
		// Codex reports what it took over.
		c.a.mu.Lock()
		policy := &c.a.threads["s1"].policy
		if v := object(p["sandboxPolicy"]); v != nil {
			policy.Sandbox, policy.Approval = v, p["approvalPolicy"]
		}
		if v := str(p["approvalsReviewer"]); v != "" {
			policy.Reviewer = v
		}
		if v := str(p["effort"]); v != "" {
			policy.Effort = v
		}
		if v := object(p["collaborationMode"]); v != nil {
			policy.Plan = v["mode"] == "plan"
		}
		c.a.mu.Unlock()
		c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": id}})
		c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": id, "status": "completed"}})
		return p
	}
	mode := func(name string) { c.call("POST", "session/s1/agent", obj{"agent": name}, http.StatusNoContent) }
	model := func(variant string) {
		c.call("POST", "session/s1/model", obj{"model": obj{"providerID": "fixture", "id": "gpt-5.5", "variant": variant}}, http.StatusNoContent)
	}
	own := func(p obj) bool {
		return p["approvalPolicy"] == "never" && p["approvalsReviewer"] == "auto_review" && str(object(p["sandboxPolicy"])["type"]) == "workspaceWrite" && len(rows(object(p["sandboxPolicy"])["writableRoots"])) == 1
	}
	untouched := func(what string, keys ...string) {
		t.Helper()
		p := run(1 + len(c.sent("turn/start")))
		for _, key := range append(keys, "sandboxPolicy", "approvalPolicy", "approvalsReviewer", "model", "collaborationMode") {
			if p[key] != nil {
				t.Errorf("%s: %s = %v", what, key, p[key])
			}
		}
	}
	untouched("the user's own settings", "effort")
	// A thinking level is not a reason to touch any right.
	model("high")
	untouched("a chosen thinking level")
	model("")
	untouched("no thinking level")
	untouched("after both", "effort")
	n := len(c.sent("turn/start"))
	mode(codexReadOnly)
	if p := run(n + 1); object(p["sandboxPolicy"])["type"] != "readOnly" || p["approvalPolicy"] != "on-request" || p["approvalsReviewer"] != "user" {
		t.Errorf("read only: %v", p)
	}
	mode(codexDefault)
	if p := run(n + 2); !own(p) {
		t.Errorf("back to the user's settings: %v", p)
	}
	if p := run(n + 3); p["sandboxPolicy"] != nil {
		t.Errorf("nothing is left to undo: %v", p)
	}
	mode(codexPlan)
	if p := run(n + 4); object(p["collaborationMode"])["mode"] != "plan" || p["sandboxPolicy"] != nil || p["approvalsReviewer"] != "user" {
		t.Errorf("plan: %v", p)
	}
	mode(codexWorkspace)
	model("high")
	if p := run(n + 5); object(p["collaborationMode"])["mode"] != "default" || object(object(p["collaborationMode"])["settings"])["reasoning_effort"] != "high" || len(rows(object(p["sandboxPolicy"])["writableRoots"])) != 0 {
		t.Errorf("leaving the plan: %v", p)
	}
	c.a.mu.Lock()
	c.a.threads["s1"].policy.Effort = "high"
	c.a.mu.Unlock()
	mode(codexDefault)
	model("")
	if p := run(n + 6); !own(p) || p["effort"] != "low" {
		t.Errorf("the effort is still the chosen one: %v", p)
	}
	// A copy runs as its source does and can go back to the user's settings too.
	mode(codexReadOnly)
	run(len(c.sent("turn/start")) + 1)
	c.call("POST", "session/s1/fork", obj{}, http.StatusOK)
	if p := c.sent("thread/fork")[0]; p["approvalPolicy"] != "on-request" || p["approvalsReviewer"] != "user" {
		t.Errorf("copied with %v", p)
	}
	c.call("POST", "session/s2/agent", obj{"agent": codexDefault}, http.StatusNoContent)
	c.call("POST", "session/s2/prompt", obj{"text": "go"}, http.StatusOK)
	if sent := c.sent("turn/start"); !own(sent[len(sent)-1]) {
		t.Errorf("the copy's turn: %v", sent[len(sent)-1])
	}
	c.call("POST", "session/s1/agent", obj{"agent": "full-access"}, http.StatusUnprocessableEntity)
	c.call("POST", "session/s1/model", obj{"model": obj{"providerID": "openai", "id": "gpt-6.2-sol"}}, http.StatusUnprocessableEntity)
	c.call("POST", "session/s1/prompt", obj{"text": "go", "selection": obj{"agent": codexPlan}}, http.StatusUnprocessableEntity)
}

// A session keeps a model that has left the catalog. Its mode can still change,
// though not in the middle of a run.
func TestCodexChangesTheModeOfAnyModel(t *testing.T) {
	c := newCodexSession(t)
	c.a.mu.Lock()
	c.a.threads["s1"].model, c.a.threads["s1"].effort = "fixture/retired", "extreme"
	c.a.mu.Unlock()
	mode := func(status int) { t.Helper(); c.call("POST", "session/s1/agent", obj{"agent": codexReadOnly}, status) }
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-1"}})
	mode(http.StatusConflict)
	c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "turn-1", "status": "completed"}})
	mode(http.StatusNoContent)
	c.call("POST", "session/s1/model", obj{"model": obj{"providerID": "fixture", "id": "other"}}, http.StatusUnprocessableEntity)
	if view := c.call("GET", "session/s1", nil, http.StatusOK); view["agent"] != codexReadOnly {
		t.Errorf("session = %v", view)
	}
}

// What nobody chose in ez-code follows the thread, also when that is changed in
// another program.
func TestCodexSendsNoSettingNobodyChose(t *testing.T) {
	model, effort := "gpt-5.5", "low"
	c := newCodexPeer(t, func(method string, p obj) (any, *codexError) {
		view := codexThreadView("s1", "/work", obj{"model": model, "reasoningEffort": effort})
		switch method {
		case "thread/list":
			if p["archived"] == true || p["ancestorThreadId"] != nil {
				return obj{"data": []any{}}, nil
			}
			return obj{"data": []any{view}}, nil
		case "thread/resume":
			return obj{"thread": view, "model": model, "reasoningEffort": effort}, nil
		case "turn/start":
			return obj{"turn": obj{"id": "turn-1", "status": "inProgress"}}, nil
		}
		return obj{}, nil
	})
	c.list("session?directory=/work")
	c.mu.Lock()
	model, effort = "gpt-6.2-sol", "high"
	c.mu.Unlock()
	c.list("session?directory=/work")
	c.call("POST", "session/s1/prompt", obj{"text": "go"}, http.StatusOK)
	if p := c.sent("turn/start")[0]; p["model"] != nil || p["effort"] != nil {
		t.Errorf("sent %v", p)
	}
}

// Only a thread Codex does not have is gone. Any other failure must not cost a
// session its mode: it would run with more rights the next time.
func TestCodexKeepsTheModeOfAThreadItCannotRead(t *testing.T) {
	failure := &codexError{-32603, "database is locked"}
	c := newCodexPeer(t, func(method string, _ obj) (any, *codexError) {
		if method == "thread/read" {
			return nil, failure
		}
		return obj{"data": []any{}}, nil
	})
	c.a.store.settings.Store("s1", agentSettings{id: "s1", native: "s1", dir: "/work", mode: codexReadOnly})
	kept := func() bool { _, ok := c.a.store.settings.Load("s1"); return ok }
	if n := len(c.list("session?directory=/work")); n != 0 || !kept() {
		t.Errorf("%d sessions, mode kept: %v", n, kept())
	}
	c.call("GET", "session/s1", nil, http.StatusConflict)
	c.mu.Lock()
	failure = &codexError{-32600, "thread not loaded: s1"}
	c.mu.Unlock()
	c.call("GET", "session/s1", nil, http.StatusNotFound)
	c.list("session?directory=/work")
	if kept() {
		t.Error("the mode of a thread that is gone is kept")
	}
}

// Rules of an organization can narrow a mode. More than was asked for stops
// the run.
func TestCodexChecksTheSandboxATurnGot(t *testing.T) {
	c := newCodexSession(t)
	c.call("POST", "session/s1/agent", obj{"agent": codexReadOnly}, http.StatusNoContent)
	c.call("POST", "session/s1/prompt", obj{"text": "go"}, http.StatusOK)
	c.says("thread/settings/updated", obj{"threadId": "s1", "threadSettings": obj{"approvalPolicy": "never", "sandboxPolicy": obj{"type": "dangerFullAccess"}, "model": "gpt-5.5"}})
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-1"}})
	eventually(t, "the run was not stopped", func() bool { return len(c.sent("turn/interrupt")) == 1 })
	if notice := c.sees("session.notice", 1)[0]; notice["level"] != "error" {
		t.Errorf("notice = %v", notice)
	}
	c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "turn-1", "status": "interrupted"}})
	c.call("POST", "session/s1/prompt", obj{"text": "go"}, http.StatusOK)
	c.says("thread/settings/updated", obj{"threadId": "s1", "threadSettings": obj{"approvalPolicy": "on-request", "approvalsReviewer": "auto_review", "sandboxPolicy": obj{"type": "readOnly"}, "model": "gpt-5.5"}})
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-2"}})
	eventually(t, "the run nobody is asked in was not stopped", func() bool { return len(c.sent("turn/interrupt")) == 2 })
}

func TestCodexKeepsThreadsApart(t *testing.T) {
	c := newCodexSession(t)
	var wait sync.WaitGroup
	for _, id := range []string{"x1", "x2"} {
		c.a.mu.Lock()
		c.a.learn(codexThreadView(id, "/work", nil), "")
		c.a.mu.Unlock()
	}
	wait.Add(2)
	for _, id := range []string{"x1", "x2"} {
		go func() {
			defer wait.Done()
			c.says("turn/started", obj{"threadId": id, "turn": obj{"id": "t-" + id}})
			c.says("item/started", obj{"threadId": id, "turnId": "t-" + id, "item": obj{"id": "a-" + id, "type": "agentMessage", "text": ""}})
			for i := range 20 {
				c.says("item/agentMessage/delta", obj{"threadId": id, "turnId": "t-" + id, "itemId": "a-" + id, "delta": fmt.Sprintf("%s.%d ", id, i)})
			}
			c.says("item/completed", obj{"threadId": id, "turnId": "t-" + id, "item": obj{"id": "a-" + id, "type": "agentMessage", "text": "end of " + id}})
			c.says("turn/completed", obj{"threadId": id, "turn": obj{"id": "t-" + id, "status": "completed"}})
		}()
	}
	wait.Wait()
	text := map[any]string{}
	for _, e := range c.sees("session.text.delta", 40) {
		text[e["sessionID"]] += str(e["delta"])
	}
	if strings.Contains(text["x1"], "x2") || strings.Contains(text["x2"], "x1") || len(c.sees("session.execution.succeeded", 2)) != 2 {
		t.Errorf("text = %v", text)
	}
}

// A stop holds from the moment the message is sent: while the thread is being
// opened, and while Codex does not know the turn it has just announced.
func TestCodexStopsWhatHasNotBegun(t *testing.T) {
	opening, open := make(chan struct{}), make(chan struct{})
	stops := atomic.Int32{}
	var c *codexPeer
	c = newCodexPeer(t, func(method string, p obj) (any, *codexError) {
		switch method {
		case "config/read":
			return obj{"config": obj{}}, nil
		case "thread/read":
			return obj{"thread": codexThreadView("s1", "/work", nil)}, nil
		case "thread/resume":
			close(opening)
			<-open
		case "turn/start":
			return obj{"turn": obj{"id": "turn-1", "status": "inProgress"}}, nil
		case "turn/interrupt":
			if stops.Add(1) == 1 {
				return nil, &codexError{-32600, "no active turn to interrupt"}
			}
			go c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "turn-1", "status": "interrupted"}})
		}
		return obj{}, nil
	})
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		c.call("POST", "session/s1/prompt", obj{"text": "go"}, http.StatusOK)
	}()
	<-opening
	c.call("POST", "session/s1/interrupt", nil, http.StatusNoContent)
	close(open)
	<-sent
	c.sees("session.execution.interrupted", 1)
	if n := stops.Load(); n != 2 {
		t.Errorf("%d requests to stop", n)
	}
}

func TestCodexShutdownWaitsForBothKindsOfWork(t *testing.T) {
	c := newCodexSession(t)
	c.a.mu.Lock()
	c.a.learn(codexThreadView("active", "/work", nil), "")
	c.a.learn(codexThreadView("idle", "/work", nil), "")
	c.a.mu.Unlock()
	// The first turn is over, but a command it started is still running.
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "previous"}})
	item := func(status string) obj {
		return obj{"threadId": "s1", "turnId": "previous", "item": obj{"id": "server", "type": "commandExecution", "status": status, "command": "sleep 60"}}
	}
	c.says("item/started", item("inProgress"))
	c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "previous", "status": "completed"}})
	c.says("turn/started", obj{"threadId": "active", "turn": obj{"id": "now"}})

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.a.goodbye()
	}()
	const clean = "thread/backgroundTerminals/clean"
	eventually(t, "both kinds of work must be told to stop", func() bool {
		return len(c.sent(clean)) > 0 && len(c.sent("turn/interrupt")) > 0
	})
	c.says("turn/completed", obj{"threadId": "active", "turn": obj{"id": "now", "status": "interrupted"}})
	select {
	case <-done:
		t.Fatal("the server has not reported the end of its background command")
	default:
	}
	c.says("item/completed", item("completed"))
	<-done
	if calls := c.sent(clean); len(calls) != 1 || calls[0]["threadId"] != "s1" {
		t.Errorf("background stop: %v", calls)
	}
	if calls := c.sent("turn/interrupt"); len(calls) != 1 || calls[0]["threadId"] != "active" || calls[0]["turnId"] != "now" {
		t.Errorf("turn stop: %v", calls)
	}
}

// The Daemon has a few seconds to end every Provider.
func TestCodexDoesNotWaitLongForItsEnd(t *testing.T) {
	c := newCodexSession(t)
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-1"}})
	start := time.Now()
	c.a.goodbye() // the run is told to stop and does not
	if took := time.Since(start); took > codexGoodbye+time.Second || len(c.sent("turn/interrupt")) != 1 {
		t.Errorf("took %s, %d requests to stop", took, len(c.sent("turn/interrupt")))
	}
}

// Whatever the process writes or however it ends, nothing waits for it.
func TestCodexSurvivesABrokenProcess(t *testing.T) {
	c := newCodexSession(t)
	out, in := io.Pipe()
	c.a.proc.stdout = out
	over := make(chan struct{})
	go func() { c.a.readLoop(); close(over) }()
	line := func(text string) {
		if _, err := io.WriteString(in, text+"\n"); err != nil {
			t.Error(err)
		}
	}
	line("Segmentation fault")
	line(`{"method":`)
	line(`[1,2]`)
	line(`{"id":"unknown","result":{}}`)
	line(`{"method":"turn/started","params":null}`)
	line(`{"method":"item/completed","params":{"threadId":"s1","turnId":"turn-1","item":{"type":"commandExecution"}}}`)
	line(`{"method":"item/started","params":{"threadId":"s1","turnId":"turn-1","item":{"id":"text","type":"agentMessage","text":""}}}`)
	for _, method := range []string{"item/commandExecution/outputDelta", "item/mcpToolCall/progress", "item/fileChange/patchUpdated", "item/reasoning/textDelta"} {
		line(agentLine(obj{"method": method, "params": obj{"threadId": "s1", "turnId": "turn-1", "itemId": "text", "delta": "x", "message": "x", "changes": []obj{}}}))
	}
	time.Sleep(2 * codexProgressEvery) // a late announcement would panic
	line(agentLine(obj{"method": "turn/started", "params": obj{"threadId": "s1", "turn": obj{"id": "turn-1"}}}))
	big := strings.Repeat("0123456789abcdef", 6<<20/16)
	line(agentLine(obj{"method": "item/completed", "params": obj{"threadId": "s1", "turnId": "turn-1", "item": obj{"id": "big", "type": "commandExecution", "status": "completed", "command": "cat big", "aggregatedOutput": big, "exitCode": 0}}}))
	line(agentLine(obj{"method": "item/completed", "params": obj{"threadId": "s1", "turnId": "turn-1", "item": obj{"id": "later", "type": "holograph", "status": "inProgress", "shape": "cube"}}}))
	shown := c.sees("session.tool.success", 2)
	if n := len(agentLine(shown[0])); n > 100<<10 {
		t.Errorf("an event of %d bytes", n)
	}
	if !strings.Contains(agentLine(shown[1]), "holograph") {
		t.Errorf("the unknown item is shown as %v", shown[1])
	}

	result := make(chan error, 1)
	c.a.rpcMu.Lock()
	reply := make(chan codexReply)
	c.a.pending[999] = reply
	c.a.rpcMu.Unlock()
	go func() {
		if _, ok := <-reply; !ok {
			result <- errCodexGone
		}
	}()
	in.Close()
	<-over
	select {
	case <-result:
	case <-time.After(5 * time.Second):
		t.Fatal("a call still waits for the ended process")
	}
	c.call("POST", "session/s1/prompt", obj{"text": "go"}, http.StatusBadGateway)
	c.call("GET", "info", nil, http.StatusBadGateway)
	select {
	case <-c.a.proc.exited: // so the Daemon starts a new one
	case <-time.After(5 * time.Second):
		t.Error("the process was not ended with its output")
	}
}

// The health check asks the process. One that has stopped reading, or does not
// answer, holds nobody longer than asked for.
func TestCodexNoticesAProcessThatDoesNotAnswer(t *testing.T) {
	peer := func() *codexPeer {
		return newCodexPeer(t, func(string, obj) (any, *codexError) { return obj{"data": []any{}}, nil })
	}
	peer().call("GET", "info", nil, http.StatusOK)
	silent := func(what string, c *codexPeer) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		answered := make(chan int, 1)
		go func() {
			rec := httptest.NewRecorder()
			c.a.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/info", nil).WithContext(ctx))
			answered <- rec.Code
		}()
		select {
		case code := <-answered:
			if code != http.StatusBadGateway {
				t.Errorf("%s: %d", what, code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the health check hangs", what)
		}
	}
	mute, stuck := peer(), peer()
	mute.a.proc = agentPipe(t, func(obj) {})
	silent("no answer", mute)
	unread, stdin := io.Pipe()
	defer unread.Close()
	stuck.a.proc.stdin = stdin
	silent("not reading", stuck)
}

func TestCodexLetsGoOfUnusedThreads(t *testing.T) {
	c := newCodexSession(t)
	c.says("turn/started", obj{"threadId": "s1", "turn": obj{"id": "turn-1"}})
	c.says("item/completed", obj{"threadId": "s1", "turnId": "turn-1", "item": obj{"id": "u", "type": "userMessage", "content": []obj{{"type": "text", "text": "Hi"}}}})
	c.says("item/started", obj{"threadId": "s1", "turnId": "turn-1", "item": obj{"id": "late", "type": "commandExecution", "status": "inProgress", "command": "sleep 60"}})
	c.a.release(time.Now().Add(time.Hour))
	c.says("turn/completed", obj{"threadId": "s1", "turn": obj{"id": "turn-1", "status": "interrupted"}})
	c.a.release(time.Now().Add(time.Hour))
	if n := len(c.sent("thread/unsubscribe")); n != 0 {
		t.Fatal("a thread at work was closed")
	}
	c.call("DELETE", "session/s1", nil, http.StatusConflict)
	c.says("item/completed", obj{"threadId": "s1", "turnId": "turn-1", "item": obj{"id": "late", "type": "commandExecution", "status": "completed", "command": "sleep 60"}})
	c.a.release(time.Now().Add(-time.Hour))
	if n := len(c.sent("thread/unsubscribe")); n != 0 {
		t.Fatal("a thread used a moment ago was closed")
	}
	c.a.release(time.Now().Add(time.Hour))
	if n := len(c.sent("thread/unsubscribe")); n != 1 {
		t.Fatalf("%d threads were closed", n)
	}
	// The next message opens it again.
	c.call("POST", "session/s1/prompt", obj{"text": "go"}, http.StatusOK)
	if n := len(c.sent("thread/resume")); n != 1 {
		t.Errorf("%d threads were opened", n)
	}
}

func TestCodexNamesAnOpenWriter(t *testing.T) {
	c := newCodexPeer(t, func(method string, p obj) (any, *codexError) {
		switch method {
		case "thread/read":
			return obj{"thread": codexThreadView("s1", "/work", nil)}, nil
		case "config/read":
			return obj{"config": obj{}}, nil
		}
		return nil, &codexError{-32600, "thread s1 already has an active writer"}
	})
	c.call("POST", "session/s1/prompt", obj{"text": "go", "id": "msg_1"}, http.StatusBadRequest)
	if notice := c.sees("session.notice", 1)[0]; !strings.Contains(str(notice["message"]), "다른 Codex에서 열려") {
		t.Errorf("notice = %v", notice)
	}
}

func TestCodexShowsLimitsWithoutTheAccount(t *testing.T) {
	c := newCodexPeer(t, func(method string, _ obj) (any, *codexError) {
		return obj{"accountId": "acct-secret", "rateLimits": obj{"limitId": "codex", "planType": "pro"}, "rateLimitsByLimitId": obj{"codex": obj{"planType": "pro",
			"primary":   obj{"usedPercent": 42, "windowDurationMins": 300, "resetsAt": 1798025092},
			"secondary": obj{"usedPercent": 7, "windowDurationMins": 10080}}}}, nil
	})
	want := `[{"label":"5시간","provider":"codex","resetsAt":"2026-12-23T11:24:52Z","usedPercent":42,"window":"codex/primary"},{"label":"7일","provider":"codex","usedPercent":7,"window":"codex/secondary"}]`
	report := func() string {
		raw, _ := json.Marshal(c.call("GET", "usage/quota", nil, http.StatusOK)["reports"])
		return string(raw)
	}
	if got := report(); got != want {
		t.Errorf("quota = %s", got)
	}
	c.says("account/rateLimits/updated", obj{"rateLimits": obj{"limitId": "codex", "primary": obj{"usedPercent": 43, "windowDurationMins": 300}, "secondary": nil}})
	if got := report(); !strings.Contains(got, `"usedPercent":43`) || !strings.Contains(got, `"usedPercent":7`) || len(c.sent("account/rateLimits/read")) != 1 {
		t.Errorf("quota after an update = %s", got)
	}
}

func TestCodexProfilePaths(t *testing.T) {
	t.Setenv("HOME", "/users/one")
	t.Setenv("CODEX_HOME", "")
	if got := defaultAgentProfile(protocolCodex); got != "/users/one/.codex" {
		t.Errorf("profile = %s", got)
	}
	t.Setenv("CODEX_HOME", "/data/codex")
	c := Config{Protocol: protocolCodex, Management: "external", Profile: defaultAgentProfile(protocolCodex)}
	paths := providerPaths(c)
	if paths["CODEX_HOME"] != "/data/codex" || paths["HOME"] != "/users/one" || paths[agentHome] != "" || defaultStorage(c) != "/data/codex/sessions" {
		t.Errorf("paths = %v, storage %s", paths, defaultStorage(c))
	}
	c.Env = map[string]string{"CODEX_HOME": "/other"}
	if err := validatePathEnv(c); err != nil || resolveAgentDir(c) != "/other" {
		t.Errorf("own CODEX_HOME: %v, %s", err, resolveAgentDir(c))
	}
	c.Env = map[string]string{agentHome: "/other"}
	if validatePathEnv(c) == nil {
		t.Error("Codex takes the folder of Pi")
	}
	c.Protocol, c.Env = protocolPiRPC, map[string]string{"CODEX_HOME": "/other"}
	if validatePathEnv(c) == nil {
		t.Error("Pi takes the folder of Codex")
	}
}

func TestCodexContinuousRangeAndStartupProbes(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	makeMockCodex := func(name, version string, allowExtraModes bool) string {
		path := filepath.Join(dir, name)
		modesJSON := `[]`
		reqJSON := `{"allowedApprovalsReviewers":["policy"]}`
		if allowExtraModes {
			modesJSON = `[{"mode":"plan"}]`
			reqJSON = `{}`
		}
		script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method", "")
    if mid is None:
        continue
    if method == "initialize":
        res = {"userAgent": "ez_code/%s (linux)"}
    elif method == "config/read":
        res = {"config": {"model_provider": "openai", "model": "gpt-6.2-sol"}}
    elif method == "model/list":
        res = {"data": [{"id": "gpt-6.2-sol", "displayName": "GPT 6.2", "isDefault": True, "inputModalities": ["text", "image"], "supportedReasoningEfforts": [{"reasoningEffort": "high"}]}]}
    elif method == "collaborationMode/list":
        res = {"data": %s}
    elif method == "configRequirements/read":
        res = {"requirements": %s}
    elif method == "account/read":
        res = {"requiresOpenaiAuth": False, "account": None}
    elif method == "thread/list":
        res = {"data": []}
    else:
        res = {}
    sys.stdout.write(json.dumps({"id": mid, "result": res}) + "\n")
    sys.stdout.flush()
`, version, modesJSON, reqJSON)
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}

	cases := []struct {
		version         string
		wantTier        string
		wantUpstream    bool
		wantInRange     bool
		allowExtraModes bool
	}{
		{"0.179.0", compat.TierOutsideRange, false, false, true},
		{"0.180.0", compat.TierVerifiedAnchor, true, true, true},
		{"0.181.0", compat.TierCompatibleNewer, false, true, false},
		{"1.0.0", compat.TierOutsideRange, false, false, true},
	}
	for _, tc := range cases {
		t.Run("codex-"+tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			bin := makeMockCodex("mock-codex-"+tc.version, tc.version, tc.allowExtraModes)
			codexHomeDir := filepath.Join(dir, "codex-home-"+tc.version)
			p, err := startCodexProvider(ctx, Config{
				ID: "codex-" + tc.version, Name: "Codex " + tc.version, Version: tc.version,
				Protocol: protocolCodex, Executable: bin, Profile: codexHomeDir,
				Management: "external", PluginPolicy: "disabled", Env: map[string]string{codexHome: codexHomeDir},
			}, work, nil, nil)
			if err != nil {
				t.Fatalf("startCodexProvider(%s): %v", tc.version, err)
			}
			defer func() {
				cancel()
				<-p.exited
			}()
			if p.upstream != tc.wantUpstream {
				t.Fatalf("upstream=%v, want %v", p.upstream, tc.wantUpstream)
			}
			dist := p.distributionView("")
			if !slices.Equal(dist.Pins, []string{codexVerified}) {
				t.Fatalf("Codex distribution pins = %v, want [%s]", dist.Pins, codexVerified)
			}
			rep := p.compatibilityReport(false, 0, true)
			if rep.Tier != tc.wantTier || rep.InSupportedRange != tc.wantInRange || !rep.CoreOK {
				t.Fatalf("report = %+v", rep)
			}
			if ms, _ := rep.Feature("modelSelection"); ms.Source != compat.SourceRPCProbe || ms.State != compat.StateEnabled {
				t.Fatalf("modelSelection = %+v", ms)
			}
			if modes, _ := rep.Feature("modeSelection"); modes.Source != compat.SourceRPCProbe || (modes.State == compat.StateEnabled) != tc.allowExtraModes {
				t.Fatalf("modeSelection = %+v, want enabled=%v", modes, tc.allowExtraModes)
			}
			if ez, _ := rep.Feature("ezTools"); ez.State != compat.StateDisabled {
				t.Fatalf("ezTools = %+v, want disabled", ez)
			}
			if quota, _ := rep.Feature("quota"); quota.Source != compat.SourceVersionMetadata || (quota.State == compat.StateEnabled) != tc.wantInRange {
				t.Fatalf("quota = %+v, want enabled=%v", quota, tc.wantInRange)
			}
		})
	}
}
