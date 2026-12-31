package ade

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ez-code/internal/progress"
)

// recordedRun reads the events a pinned binary sent while a session worked.
func recordedRun(t *testing.T, name string) []obj {
	t.Helper()
	f, err := os.Open("../progress/testdata/" + name + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var events []obj
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var e obj
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	return events
}

// progressHarness has a Daemon with one session and a place where its
// notifications arrive.
func progressHarness(t *testing.T, version, native string) (*featureHarness, chan pushMessage) {
	h := newFeatureHarness(t, version, native, "", nil)
	inbox := make(chan pushMessage, 16)
	h.s.push = &pushService{inbox: inbox, now: time.Now}
	h.s.queued = map[string]int{}
	return h, inbox
}

// play sends the events with the pauses they were recorded with. A session
// appears in the lists right after its start, as a refresh finds it.
func (h *featureHarness) play(events []obj, each func(obj)) {
	last := 0.0
	for _, e := range events {
		at, _ := e["created"].(float64)
		if last > 0 && at > last {
			time.Sleep(time.Duration(at-last) * time.Millisecond)
		}
		last = max(last, at)
		if child := object(e["data"]); e["type"] == "session.created" && str(child["parentID"]) != "" {
			h.s.save(h.p, obj{"id": child["sessionID"], "title": child["title"], "agent": child["agent"], "parentID": child["parentID"]}, "idle", nil)
		}
		h.send(str(e["type"]), object(e["data"]))
		if each != nil {
			each(e)
		}
	}
}

func (h *featureHarness) send(typ string, data obj) {
	h.s.nativeEvent(context.Background(), h.p, obj{"type": typ, "created": float64(time.Now().UnixMilli()), "data": data})
}

func (h *featureHarness) summary(key string) progress.Summary {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	r := h.s.progress[key]
	if r == nil {
		return progress.Summary{}
	}
	return h.s.summary(h.s.sessions[key], r, time.Now().UnixMilli())
}

// shown are the summaries the browsers got for a session, in order.
func (h *featureHarness) shown(t *testing.T, key string) []progress.Summary {
	t.Helper()
	var out []progress.Summary
	for _, raw := range h.events("progress", 0) {
		var e progressEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			t.Fatal(err)
		}
		if e.Key == key {
			out = append(out, e.Summary)
		}
	}
	return out
}

func states(list []progress.Summary) string {
	var out []string
	for _, s := range list {
		if len(out) == 0 || out[len(out)-1] != string(s.State) {
			out = append(out, string(s.State))
		}
	}
	return strings.Join(out, " ")
}

// OpenCode 2.4.3 and later end the run of a session as soon as it has started
// agents. The user hears of the end once, when the agents and what the session
// makes of their results are done.
func TestDelegatedWorkEndsOnce(t *testing.T) {
	for _, version := range []string{"2.2.5", "2.4.3", "2.6.7"} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, inbox := progressHarness(t, version, "ses_parent")
				ends := 0
				h.play(recordedRun(t, "opencode-"+version+"-subagents"), func(e obj) {
					if e["type"] == "session.execution.succeeded" && object(e["data"])["sessionID"] == "ses_parent" {
						ends++
						if ends == 1 && version != "2.2.5" {
							if got := h.summary(h.key); got.State != progress.Working || got.Phase != "agents" || got.Agents.Running != 2 {
								t.Errorf("after it delegated: %+v", got)
							}
							if len(inbox) != 0 {
								t.Errorf("announced while the agents work: %+v", <-inbox)
							}
						}
					}
				})
				time.Sleep(time.Minute)
				synctest.Wait()
				if got := h.summary(h.key); got.State != progress.Done || got.Agents.Done != 2 {
					t.Errorf("at the end: %+v", got)
				}
				shown := h.shown(t, h.key)
				if got := states(shown); got != "working done" {
					t.Errorf("shown: %s", got)
				}
				// Every change of the counts is sent at once, the rest once a second.
				if len(shown) > 16 {
					t.Errorf("%d updates for 6 seconds of work", len(shown))
				}
				if len(inbox) != 1 {
					t.Fatalf("%d notifications", len(inbox))
				}
				if m := <-inbox; m.Kind != "completed" || m.Session != h.key {
					t.Errorf("notified %+v", m)
				}
				for _, child := range []string{"v2~ses_02", "v2~ses_03"} {
					got := h.shown(t, child)
					if strings.Contains(states(got), "done") {
						t.Errorf("%s reads as news of its own: %s", child, states(got))
					}
					tool := false
					for _, s := range got {
						tool = tool || s.Tool != nil && s.Tool.Kind == "shell" && s.Tool.Target != ""
					}
					if !tool {
						t.Errorf("%s never showed its command: %+v", child, got)
					}
				}
			})
		})
	}
}

// Text and tool calls come many times a second; the browsers need not.
func TestProgressIsPaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.4.3", "ses_1")
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		h.send("session.step.started", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1"})
		h.send("session.text.delta", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "delta": "a"})
		time.Sleep(2 * time.Second)
		before := len(h.shown(t, h.key))
		for range 600 {
			h.send("session.text.delta", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "delta": "a"})
			time.Sleep(100 * time.Millisecond)
		}
		if n := len(h.shown(t, h.key)) - before; n < 3 || n > 5 {
			t.Errorf("%d updates for a minute of text", n)
		}
		time.Sleep(15 * time.Second)
		before = len(h.shown(t, h.key))
		for i := range 100 {
			id := fmt.Sprint("call_", i)
			h.send("session.tool.called", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "id": id, "name": "read", "input": obj{"path": fmt.Sprint("/fixture/probe-provider-v2/", i, ".go")}})
			time.Sleep(50 * time.Millisecond)
			h.send("session.tool.success", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "id": id})
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(time.Second)
		shown := h.shown(t, h.key)[before:]
		if len(shown) < 9 || len(shown) > 13 {
			t.Errorf("%d updates for 10 seconds of tool calls", len(shown))
		}
		if last := shown[len(shown)-1]; last.Calls != 100 || last.Tool != nil {
			t.Errorf("the last update is behind: %+v", last)
		}
		// The end is not held back.
		at := time.Now()
		h.send("session.execution.succeeded", obj{"sessionID": "ses_1"})
		shown = h.shown(t, h.key)
		if last := shown[len(shown)-1]; last.State != progress.Done || last.Ended != at.UnixMilli() || last.Started == 0 {
			t.Errorf("the end = %+v", last)
		}
	})
}

// A question of an agent is a question of the session that started it.
// An event of a session that never worked says nothing: a browser takes a
// session it has no summary of as one at rest.
func TestASessionAtRestIsNotAnnounced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.6.7", "ses_1")
		h.send("session.tool.durable", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "id": "call_1"})
		time.Sleep(time.Minute)
		if got := h.shown(t, h.key); len(got) != 0 {
			t.Fatalf("shown = %+v", got)
		}
	})
}

func TestAnAgentsQuestionShowsAtTheSessionTheUserKnows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, inbox := progressHarness(t, "2.4.3", "ses_1")
		h.s.save(h.p, obj{"id": "ses_2", "title": "agent", "parentID": "ses_1"}, "idle", nil)
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		h.send("session.tool.called", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "id": "call_1", "name": "subagent", "input": obj{"description": "Look", "agent": "general"}})
		h.send("session.tool.success", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "id": "call_1", "metadata": obj{"sessionID": "ses_2", "status": "running"}})
		h.send("session.execution.started", obj{"sessionID": "ses_2"})
		h.send("session.execution.succeeded", obj{"sessionID": "ses_1"})
		time.Sleep(3 * time.Second)
		asked := time.Now().UnixMilli()
		ask := []AttentionRequest{{ID: "per_1", Native: "ses_2", Kind: "permission", Title: "shell", Resources: []string{"rm -rf build", "b"}}}
		h.s.syncAttention(h.p, ask, true, nil)
		time.Sleep(3 * time.Second)
		h.s.syncAttention(h.p, ask, true, nil)
		got := h.summary(h.key)
		if got.State != progress.Reply || got.Since != asked || got.Ask == nil || got.Ask.Kind != "permission" || got.Ask.Text != "rm -rf build" || got.Ask.Agent != "ses_2" ||
			got.Agents != (progress.Agents{Waiting: 1}) {
			t.Errorf("asked: %+v %+v", got, got.Ask)
		}
		if got := h.summary("v2~ses_2"); got.State != progress.Reply {
			t.Errorf("the agent: %+v", got)
		}
		h.s.syncAttention(h.p, nil, true, nil)
		if got := h.summary(h.key); got.State != progress.Working || got.Ask != nil {
			t.Errorf("answered: %+v", got)
		}
		h.send("session.execution.succeeded", obj{"sessionID": "ses_2"})
		h.send("experimental.job.updated", obj{"info": obj{"kind": "subagent", "sessionID": "ses_1", "childSessionID": "ses_2", "status": "completed"}})
		time.Sleep(3 * time.Second)
		if got := states(h.shown(t, h.key)); got != "working reply working done" {
			t.Errorf("shown: %s", got)
		}
		pushed := []string{}
		for len(inbox) > 0 {
			pushed = append(pushed, (<-inbox).Kind)
		}
		if strings.Join(pushed, " ") != "attention completed" {
			t.Errorf("notified: %v", pushed)
		}
	})
}

// A form an agent puts up with ez-code's own tool waits for the user as well.
func TestAGeneratedFormWaitsForTheUser(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.4.3", "ses_1")
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		form := &pendingSurface{surface: generatedSurface{ID: "srf_1", Title: "어느 쪽?", Created: 5}, owner: surfaceOwner{Session: h.key}}
		h.s.mu.Lock()
		h.s.surfaces.pending["srf_1"] = form
		h.s.emit(h.key, "surface", obj{"session": h.key, "id": "srf_1"})
		h.s.mu.Unlock()
		if got := h.summary(h.key); got.State != progress.Reply || got.Ask.Text != "어느 쪽?" || got.Ask.Kind != "form" {
			t.Errorf("form: %+v %+v", got, got.Ask)
		}
		h.s.mu.Lock()
		delete(h.s.surfaces.pending, "srf_1")
		h.s.emit(h.key, "surface", obj{"session": h.key, "id": "srf_1"})
		h.s.mu.Unlock()
		if got := states(h.shown(t, h.key)); got != "working reply working" {
			t.Errorf("shown: %s", got)
		}
	})
}

func TestSeenAndDetailRoutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.4.3", "ses_1")
		mux := http.NewServeMux()
		h.s.progressRoutes(mux)
		get := func(key string) (int, struct {
			Summary progress.Summary
			progress.Detail
		}) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/sessions/"+key+"/progress", nil))
			var view struct {
				Summary progress.Summary
				progress.Detail
			}
			_ = json.Unmarshal(w.Body.Bytes(), &view)
			return w.Code, view
		}
		if code, _ := get("v2~ses_9"); code != http.StatusNotFound {
			t.Errorf("unknown session: %d", code)
		}
		if code, view := get(h.key); code != 200 || view.Summary.State != progress.Idle || view.Calls == nil {
			t.Errorf("a session that did nothing yet: %d %+v", code, view)
		}
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		h.send("session.tool.called", obj{"sessionID": "ses_1", "assistantMessageID": "msg_1", "id": "call_1", "name": "shell", "input": obj{"command": "cd /fixture/probe-provider-v2 && make test API_KEY=abcdef"}})
		if _, view := get(h.key); len(view.Calls) != 1 || view.Calls[0].Target != "make test API_KEY=<REDACTED>" {
			t.Errorf("running call: %+v", view.Calls)
		}
		time.Sleep(time.Second)
		h.send("session.execution.succeeded", obj{"sessionID": "ses_1"})
		ended := time.Now().UnixMilli()
		seen := func(body string) int {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/sessions/"+h.key+"/seen", strings.NewReader(body)))
			return w.Code
		}
		// A browser that still shows the run before has not seen this one.
		if code := seen(fmt.Sprintf(`{"ended":%d}`, ended-1)); code != 204 || h.summary(h.key).State != progress.Done {
			t.Errorf("an older end: %d %+v", code, h.summary(h.key))
		}
		if code := seen(fmt.Sprintf(`{"ended":%d}`, ended)); code != 204 || h.summary(h.key).State != progress.Idle {
			t.Errorf("seen: %d %+v", code, h.summary(h.key))
		}
		if got := states(h.shown(t, h.key)); got != "working done idle" {
			t.Errorf("shown: %s", got)
		}
		// Nobody can mark what has not happened yet.
		seen(`{"ended":99999999999999}`)
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		time.Sleep(time.Second)
		h.send("session.execution.failed", obj{"sessionID": "ses_1", "error": obj{"message": "Out of credit"}})
		if got := h.summary(h.key); got.State != progress.Failed || got.Note == nil || got.Note.Text != "Out of credit" {
			t.Errorf("the next run: %+v", got)
		}
	})
}

// A run ends with the process it ran in. That is no result to announce, and
// the next run is one of its own.
func TestProgressIsCutWithTheProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, inbox := progressHarness(t, "2.4.3", "ses_1")
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		time.Sleep(time.Second)
		h.s.publish(h.s.controls["v2"], inactiveProvider(h.p.Config), "failed", "ended", Health{})
		if got := h.summary(h.key); got.State != progress.Failed || got.Outcome != "cut" {
			t.Errorf("cut: %+v", got)
		}
		next := *h.p
		next.epoch = "ep2"
		h.p = &next
		h.s.publish(h.s.controls["v2"], h.p, "running", "", Health{Process: true, API: true, Stream: true})
		h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "interrupted", nil)
		if got := h.summary(h.key); got.State != progress.Failed || got.Outcome != "cut" {
			t.Errorf("after the restart: %+v", got)
		}
		time.Sleep(time.Second)
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		if got := h.summary(h.key); got.State != progress.Working || got.Started != time.Now().UnixMilli() {
			t.Errorf("the next run: %+v", got)
		}
		if len(inbox) != 0 {
			t.Errorf("announced %+v", <-inbox)
		}
	})
}

// The stream can be down when a run starts or ends. The lists still tell.
func TestProgressFromTheListsAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.4.3", "ses_1")
		h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "running", nil)
		if got := h.summary(h.key); got.State != progress.Working || got.Started != 0 {
			t.Errorf("found at work: %+v", got)
		}
		started := time.Now().UnixMilli() - 60_000
		at := func(typ string, ago int64, data obj) obj {
			data["sessionID"] = "ses_1"
			return obj{"type": typ, "source": "rest", "created": float64(time.Now().UnixMilli() - ago), "data": data}
		}
		call := obj{"assistantMessageID": "msg_1", "id": "call_1", "name": "shell", "input": obj{"command": "make"}}
		h.s.mu.Lock()
		h.s.recoverProgress(h.s.sessions[h.key], []obj{
			at("session.execution.snapshot", 60_000, obj{"status": "running", "started": float64(started), "ended": 0.0}),
			at("session.step.started", 50_000, obj{"assistantMessageID": "msg_1"}),
			at("session.tool.input.started", 40_000, call), at("session.tool.called", 40_000, call),
		})
		h.s.mu.Unlock()
		if got := h.summary(h.key); got.Started != started || got.Tool == nil || got.Tool.Target != "make" || got.Tool.Started != started+20_000 {
			t.Errorf("after the history was read: %+v %+v", got, got.Tool)
		}
		time.Sleep(time.Second)
		h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "idle", nil)
		if got := h.summary(h.key); got.State != progress.Done || got.Outcome != "unknown" {
			t.Errorf("found at rest: %+v", got)
		}
		if got := states(h.shown(t, h.key)); got != "working done" {
			t.Errorf("shown: %s", got)
		}
	})
}

// A list refresh can see idle before the stream delivers the outcome.
// The two reports must describe one run, with the last word from Native.
func TestProgressOutcomeAfterIdleList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, inbox := progressHarness(t, "2.6.7", "ses_1")
		h.send("session.execution.started", obj{"sessionID": "ses_1"})
		started := h.summary(h.key).Started
		time.Sleep(time.Second)
		h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "idle", nil)
		shown := h.shown(t, h.key)
		if len(shown) == 0 || shown[len(shown)-1].Outcome != "unknown" || states(shown) != "working done" {
			t.Fatalf("from the list: %+v", shown)
		}
		if len(inbox) != 0 {
			t.Errorf("unknown outcome announced as %+v", <-inbox)
		}
		time.Sleep(time.Millisecond)
		h.send("session.execution.succeeded", obj{"sessionID": "ses_1"})
		shown = h.shown(t, h.key)
		if states(shown) != "working done" || len(inbox) != 1 {
			t.Fatalf("shown %s, %d notifications", states(shown), len(inbox))
		}
		if got := shown[len(shown)-1]; got.Started != started || got.Outcome != "succeeded" {
			t.Errorf("after the stream: %+v", got)
		}
	})
}

// Nothing of an agent's work is told to a session of another Project.
func TestProgressStaysInItsProject(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.4.3", "ses_1")
		h.s.projects["other"] = Project{ID: "other", Workspaces: []Workspace{{ID: "away", Directory: "/fixture/other"}}}
		away := *h.p
		away.projectID, away.workspaceID, away.workspace = "other", "away", "/fixture/other"
		h.s.save(&away, obj{"id": "ses_2", "title": "agent", "parentID": "ses_1"}, "idle", nil)
		h.s.syncAttention(&away, []AttentionRequest{{ID: "per_1", Native: "ses_2", Kind: "permission", Title: "shell"}}, true, nil)
		if got := h.summary("v2~ses_2"); got.State != progress.Reply {
			t.Errorf("the agent: %+v", got)
		}
		if got := h.shown(t, h.key); len(got) != 0 {
			t.Errorf("the other Project's session: %+v", got)
		}
	})
}

// What a session's work came to outlives the Daemon. What ended meanwhile is
// news, what the user had seen is not, and a run that goes on is the same run.
func TestProgressOutlivesTheDaemon(t *testing.T) {
	registry, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	h, _ := progressHarness(t, "2.4.3", "ses_seen")
	h.s.registry = registry
	h.p.Profile = t.TempDir()
	h.s.controls["v2"].config = h.p.Config
	mux := http.NewServeMux()
	h.s.progressRoutes(mux)
	for _, id := range []string{"ses_seen", "ses_news", "ses_away", "ses_long"} {
		h.s.save(h.p, obj{"id": id, "title": "작업"}, "idle", nil)
		h.send("session.execution.started", obj{"sessionID": id})
		h.send("session.plan.updated", obj{"sessionID": id, "entries": []any{obj{"content": "첫째", "status": "completed"}, obj{"content": "둘째", "status": "in_progress"}}})
	}
	started := h.summary("v2~ses_long").Started
	h.send("session.execution.succeeded", obj{"sessionID": "ses_seen"})
	h.send("session.execution.failed", obj{"sessionID": "ses_news"})
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/sessions/v2~ses_seen/seen", strings.NewReader(`{"ended":99999999999999}`)))
	news := h.summary("v2~ses_news")
	if err := h.s.persistProvider("v2", true); err != nil {
		t.Fatal(err)
	}

	next, inbox := progressHarness(t, "2.4.3", "ses_new")
	next.s.registry = registry
	next.p.Profile = h.p.Profile
	if _, err := next.s.restoreProvider(next.p, next.s.controls["v2"]); err != nil {
		t.Fatal(err)
	}
	for id, status := range map[string]string{"ses_seen": "idle", "ses_news": "idle", "ses_away": "idle", "ses_long": "running"} {
		next.s.save(next.p, obj{"id": id, "title": "작업"}, status, nil)
	}
	if got := next.summary("v2~ses_seen"); got.State != progress.Idle || got.Outcome != "succeeded" {
		t.Errorf("seen before: %+v", got)
	}
	if got := next.summary("v2~ses_news"); got.State != progress.Failed || got.Ended != news.Ended || got.Started != news.Started {
		t.Errorf("not seen yet: %+v, was %+v", got, news)
	}
	if got := next.summary("v2~ses_away"); got.State != progress.Done || got.Outcome != "unknown" || got.Ended < news.Ended {
		t.Errorf("ended while no Daemon ran: %+v", got)
	}
	if got := next.summary("v2~ses_long"); got.State != progress.Working || got.Started != started || got.Plan == nil || *got.Plan != (progress.Plan{Done: 1, Total: 2, Current: "둘째"}) {
		t.Errorf("still at work since %d: %+v %+v", started, got, got.Plan)
	}
	if got := next.summary("v2~ses_new"); got.State != "" {
		t.Errorf("a session that did nothing: %+v", got)
	}
	if len(inbox) != 0 {
		t.Errorf("announced %+v", <-inbox)
	}

	// Another session store of the same Provider has its own.
	other := *next.p
	other.storageScope = "different"
	if cached, err := next.s.readProviderSnapshot(&other); err != nil || len(cached.progress) != 0 {
		t.Errorf("another store reads %v %v", cached.progress, err)
	}
}

// delegate has a session's run end while an agent it started works on.
func delegate(s *State, p *Provider, native string) {
	sendOut(s, p, native)
	s.nativeEvent(context.Background(), p, obj{"type": "session.execution.succeeded", "created": float64(time.Now().UnixMilli()), "data": obj{"sessionID": native}})
}

// sendOut has a session start an agent in the background.
func sendOut(s *State, p *Provider, native string) {
	send := func(typ string, data obj) {
		data["sessionID"] = native
		s.nativeEvent(context.Background(), p, obj{"type": typ, "created": float64(time.Now().UnixMilli()), "data": data})
	}
	send("session.execution.started", obj{})
	send("session.tool.called", obj{"assistantMessageID": "msg_1", "id": "call_1", "name": "subagent", "input": obj{"description": "Look", "agent": "general"}})
	send("session.tool.success", obj{"assistantMessageID": "msg_1", "id": "call_1", "metadata": obj{"sessionID": "ses_child", "status": "running"}})
}

// The next prompt of the queue is for after the work, which an agent that goes
// on after the run is part of. The browsers hear of the queue as it changes.
func TestQueueWaitsForTheAgentsOfASession(t *testing.T) {
	f := newQueueFixture(t)
	bound := f.p.inWorkspace("proj", Workspace{ID: "ws", Directory: f.dir})
	delegate(f.s, bound, "s1")
	f.insert(t, queueID(1), "waiting")
	f.s.showQueue(t.Context())
	look := func() progress.Summary {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return f.s.summary(f.s.sessions[f.row.Key], f.s.progress[f.row.Key], time.Now().UnixMilli())
	}
	if got := look(); got.State != progress.Working || got.Queued != 1 {
		t.Errorf("while the agent works: %+v", got)
	}
	f.drain(t, queueID(1))
	if f.native.sent() != 0 || f.state(t, queueID(1)) != "waiting" {
		t.Fatalf("sent %d, %s while the agent works", f.native.sent(), f.state(t, queueID(1)))
	}
	// Its results start the next run of the session, which ends the work.
	for _, e := range []obj{
		{"type": "experimental.job.updated", "data": obj{"sessionID": "s1", "info": obj{"id": "job_1", "kind": "subagent", "childSessionID": "ses_child", "status": "completed"}}},
		{"type": "session.execution.started", "data": obj{"sessionID": "s1"}}, {"type": "session.execution.succeeded", "data": obj{"sessionID": "s1"}},
	} {
		f.s.nativeEvent(t.Context(), bound, e)
	}
	for range 2 { // it is sent, then Native has it
		f.drain(t, queueID(1))
		f.s.showQueue(t.Context())
	}
	if f.native.sent() != 1 || f.state(t, queueID(1)) != "gone" {
		t.Errorf("sent %d, %s after the work", f.native.sent(), f.state(t, queueID(1)))
	}
	if got := look(); got.Queued != 0 {
		t.Errorf("after it was sent: %+v", got)
	}
	f.s.showQueue(t.Context()) // nothing changed
	var told []string
	f.s.mu.Lock()
	for _, e := range f.s.history {
		if e.Kind == "queue" {
			told = append(told, string(e.Data))
		}
	}
	f.s.mu.Unlock()
	if want := `{"count":1,"session":"native~s1"} {"count":1,"session":"native~s1"} {"count":0,"session":"native~s1"}`; strings.Join(told, " ") != want {
		t.Errorf("the browsers heard %v", told)
	}
}

// An A2A task is not done while an agent of the session works on it.
func TestA2ATaskWorksWhileItsAgentsDo(t *testing.T) {
	f := newA2AFixture(t)
	token := f.enable("alpha")
	row := f.session(f.alpha, 0, "ses_1", 100, nil)
	p := f.s.providers["v2"]
	if p == nil {
		p = &Provider{Config: Config{ID: "v2", Protocol: "v2", Version: "2.4.3"}, epoch: "ep1"}
		f.s.providers["v2"] = p
	}
	delegate(f.s, p.inWorkspace("alpha", f.alpha.Workspaces[0]), "ses_1")
	if state, _ := f.a2aStatus(token, row.Key); state != "TASK_STATE_WORKING" {
		t.Errorf("while the agent works: %s", state)
	}
	f.s.mu.Lock()
	ended := time.Now().UnixMilli() - 10_000
	f.s.progress[row.Key].tracker.Child("ses_child", "succeeded", ended)
	f.s.showProgress(row.Key)
	f.s.mu.Unlock()
	if state, _ := f.a2aStatus(token, row.Key); state != "TASK_STATE_WORKING" {
		t.Errorf("while its result is to come: %s", state)
	}
	f.s.mu.Lock()
	f.s.progress[row.Key].tracker.Apply("experimental.job.updated", obj{"info": obj{"kind": "subagent", "childSessionID": "ses_child", "status": "completed"}}, ended)
	f.s.showProgress(row.Key)
	f.s.mu.Unlock()
	if state, _ := f.a2aStatus(token, row.Key); state != "TASK_STATE_COMPLETED" {
		t.Errorf("after it ended: %s", state)
	}
}

// A stop reaches the agents that work for the session. Native tells the session
// that they were stopped, which begins it again: that run is stopped too, while
// one that a prompt begins is left alone.
func TestStoppingASessionStopsWhatItDelegated(t *testing.T) {
	h := newStopHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "ses_gone") {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, obj{"interrupted": true})
	})
	bound := h.s.providers["p"].inWorkspace(h.project.ID, h.ws)
	send := func(typ, native string, data obj) {
		data["sessionID"] = native
		h.s.nativeEvent(t.Context(), bound, obj{"type": typ, "created": float64(time.Now().UnixMilli()), "data": data})
	}
	stopped := func(want ...string) {
		t.Helper()
		var got []string
		for range want {
			select {
			case call := <-h.calls:
				got = append(got, strings.TrimSuffix(strings.TrimPrefix(call, "POST /api/session/"), "/interrupt"))
			case <-time.After(2 * time.Second):
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("stopped %v, want %v", got, want)
		}
		select {
		case call := <-h.calls:
			t.Errorf("also %s", call)
		case <-time.After(50 * time.Millisecond):
		}
	}
	h.s.mu.Lock()
	for native, row := range map[string]Session{
		"ses_child": {ParentNative: "ses_a", Status: "running"}, "ses_deep": {ParentNative: "ses_child", Status: "running"},
		"ses_gone": {ParentNative: "ses_a", Status: "running"}, "ses_quiet": {ParentNative: "ses_a", Status: "idle"},
		"ses_other": {ParentNative: "ses_a", Status: "running", Project: "another"}, "ses_b": {Status: "running"},
	} {
		row.Key, row.Provider, row.Native, row.Workspace = "p~"+native, "p", native, h.ws.ID
		row.Project = cmp.Or(row.Project, h.project.ID)
		h.s.sessions[row.Key] = row
	}
	h.s.mu.Unlock()
	delegate(h.s, bound, "ses_a")
	if rec := h.post("/api/sessions/p~ses_a/interrupt", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("interrupt: %d %s", rec.Code, rec.Body)
	}
	stopped("ses_a", "ses_child", "ses_deep", "ses_gone")

	cancelled := obj{"info": obj{"id": "job_1", "kind": "subagent", "childSessionID": "ses_child", "status": "cancelled"}}
	send("experimental.job.updated", "ses_a", cancelled)
	at := func(later int64) (progress.State, int) {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		r := h.s.progress["p~ses_a"]
		return h.s.summary(h.s.sessions["p~ses_a"], r, time.Now().UnixMilli()+later).State, len(r.tracker.Detail().Agents)
	}
	send("session.execution.started", "ses_a", obj{})
	stopped("ses_a")
	if state, agents := at(0); state != progress.Idle || agents != 1 {
		t.Errorf("while the run its agent began is stopped, the session is %s with %d agents", state, agents)
	}
	if state, _ := at(progressStopTime); state != progress.Working {
		t.Errorf("a run that does not stop is shown as %s", state)
	}
	send("session.execution.interrupted", "ses_a", obj{})
	// The result of a second agent begins it once more. This time a
	// status read beats the start event and then reports idle first.
	h.s.save(bound, obj{"id": "ses_a"}, "running", nil)
	if state, agents := at(0); state != progress.Idle || agents != 1 {
		t.Errorf("list before wakeup: %s with %d agents", state, agents)
	}
	send("session.execution.started", "ses_a", obj{})
	stopped("ses_a")
	h.s.save(bound, obj{"id": "ses_a"}, "idle", nil)
	if state, agents := at(0); state != progress.Idle || agents != 1 {
		t.Errorf("list before interruption: %s with %d agents", state, agents)
	}
	send("session.execution.interrupted", "ses_a", obj{})

	h.s.mu.Lock()
	h.s.markSubmittingLocked("p~ses_a")
	h.s.mu.Unlock()
	// A new prompt, even with the same read order, is always new work.
	h.s.save(bound, obj{"id": "ses_a"}, "running", nil)
	if state, _ := at(0); state != progress.Working {
		t.Errorf("new prompt listed first: %s", state)
	}
	send("session.execution.started", "ses_a", obj{})
	stopped()
	if state, _ := at(0); state != progress.Working {
		t.Errorf("the prompt after the stop is shown as %s", state)
	}
	send("session.execution.succeeded", "ses_a", obj{})
	// The stop was about the work before that prompt.
	send("session.execution.started", "ses_a", obj{})
	stopped()
}

// The first list of the new child can arrive after the job announced it,
// before that child's execution starts. Neither the initial idle row nor
// the parent's first idle list is a result of the child.
func TestDelegatedWorkWaitsForChildAndParentStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, inbox := progressHarness(t, "2.6.7", "ses_parent")
		parent := obj{"sessionID": "ses_parent"}
		h.send("session.execution.started", parent)
		job := func(status string) {
			h.send("experimental.job.updated", obj{"info": obj{
				"kind": "subagent", "sessionID": "ses_parent", "childSessionID": "ses_child", "status": status,
			}})
		}
		job("running")
		h.s.save(h.p, obj{"id": "ses_child", "parentID": "ses_parent"}, "idle", nil)
		time.Sleep(time.Millisecond)
		h.s.save(h.p, obj{"id": "ses_parent"}, "idle", nil)
		if got := h.summary(h.key); got.State != progress.Working || got.Agents.Running != 1 {
			t.Errorf("child waiting to start: %+v", got)
		}
		child := obj{"sessionID": "ses_child"}
		h.send("session.execution.started", child)
		time.Sleep(time.Second)
		h.send("session.execution.succeeded", child)
		if got := h.summary(h.key); got.State != progress.Working || got.Agents.Done != 1 || !h.s.agentsAtWork(h.key) {
			t.Errorf("parent's stream has not caught up: %+v", got)
		}
		job("completed")
		h.send("session.execution.started", parent)
		time.Sleep(time.Millisecond)
		h.send("session.execution.succeeded", parent)
		if got := states(h.shown(t, h.key)); got != "working done" || len(inbox) != 1 {
			t.Fatalf("shown %s with %d notifications", got, len(inbox))
		}
	})
}

// broughtBack is what OpenCode puts in the inbox of a session when an agent it
// sent out has ended.
func broughtBack(session, child, state string) obj {
	return obj{"sessionID": session, "inboxID": "msg_back", "item": obj{"type": "synthetic", "delivery": "steer", "payload": obj{
		"text": `<background-result kind="subagent" sessionID="` + child + `" state="` + state + `" description="Look">` + "\nIt is done.\n</background-result>",
	}}}
}

// A busy OpenCode takes many seconds to begin the run with what an agent
// brought back. Nobody is told in the meantime that the work is done.
func TestAWaitingResultIsNoEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, inbox := progressHarness(t, "2.6.7", "ses_parent")
		parent := obj{"sessionID": "ses_parent"}
		agent := func(status string) {
			h.send("experimental.job.updated", obj{"info": obj{"kind": "subagent", "sessionID": "ses_parent", "childSessionID": "ses_child", "status": status}})
		}
		h.send("session.execution.started", parent)
		agent("running")
		h.send("session.execution.succeeded", parent)
		time.Sleep(time.Second)
		h.send("session.inbox.enqueued", broughtBack("ses_parent", "ses_child", "completed"))
		agent("completed")
		time.Sleep(10 * time.Second)
		if got := h.summary(h.key); got.State != progress.Working || !h.s.agentsAtWork(h.key) || len(inbox) != 0 {
			t.Errorf("its result waits: %+v with %d notifications", got, len(inbox))
		}
		h.send("session.execution.started", parent)
		h.send("session.inbox.delivered", obj{"sessionID": "ses_parent", "inboxID": "msg_back"})
		time.Sleep(time.Second)
		h.send("session.execution.succeeded", parent)
		if got := states(h.shown(t, h.key)); got != "working done" || len(inbox) != 1 {
			t.Errorf("shown %s with %d notifications", got, len(inbox))
		}
	})
}

// A busy OpenCode also takes its time to begin that run in a session the user
// has stopped, and then to stop it.
func TestStoppedWorkStaysStoppedOnABusyProvider(t *testing.T) {
	var busy atomic.Bool
	answer := make(chan struct{})
	h := newStopHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if busy.Load() {
			<-answer
		}
		writeJSON(w, obj{"interrupted": true})
	})
	bound := h.s.providers["p"].inWorkspace(h.project.ID, h.ws)
	send := func(typ string, data obj) {
		data["sessionID"] = "ses_a"
		h.s.nativeEvent(t.Context(), bound, obj{"type": typ, "created": float64(time.Now().UnixMilli()), "data": data})
	}
	at := func(later int64) (progress.State, int) {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		r := h.s.progress["p~ses_a"]
		return h.s.summary(h.s.sessions["p~ses_a"], r, time.Now().UnixMilli()+later).State, r.stopping
	}
	delegate(h.s, bound, "ses_a")
	if rec := h.post("/api/sessions/p~ses_a/interrupt", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("interrupt: %d %s", rec.Code, rec.Body)
	}
	h.sent(t, "POST /api/session/ses_a/interrupt")
	send("session.inbox.enqueued", broughtBack("ses_a", "ses_child", "cancelled"))
	ended := float64(time.Now().Add(-10 * time.Second).UnixMilli())
	send("experimental.job.updated", obj{"info": obj{"id": "job_1", "kind": "subagent", "childSessionID": "ses_child", "status": "cancelled", "time": obj{"completed": ended}}})

	busy.Store(true)
	began := time.Now().UnixMilli()
	h.s.nativeEvent(t.Context(), bound, obj{"type": "session.execution.started", "created": float64(began), "data": obj{"sessionID": "ses_a"}})
	select {
	case <-h.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("the run its agent began was not stopped")
	}
	if state, stopping := at(5 * progressStopTime); state != progress.Idle || stopping != 1 {
		t.Errorf("until the Provider has answered, the session is %s with %d requests", state, stopping)
	}
	close(answer)
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, stopping := at(0); stopping == 0 {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("the answer had no effect")
		}
	}
	if state, _ := at(0); state != progress.Idle {
		t.Errorf("its end is on the way, and the session is %s", state)
	}
	if state, _ := at(progressStopTime); state != progress.Working {
		t.Errorf("a run that goes on after all is shown as %s", state)
	}

	// The history names that run as the latest. The work the user stopped, with
	// its agents, stays what the session shows.
	send("session.execution.interrupted", obj{})
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	r, row := h.s.progress["p~ses_a"], h.s.sessions["p~ses_a"]
	before := h.s.summary(row, r, time.Now().UnixMilli())
	run := func(status string, started, ended int64) {
		h.s.recoverProgress(row, []obj{
			{"type": "session.execution.snapshot", "created": float64(ended), "data": obj{"status": status, "started": float64(started), "ended": float64(ended)}},
			{"type": "experimental.job.snapshot", "created": float64(ended), "data": obj{"ids": []any{}}},
		})
	}
	run("interrupted", began, before.Ended)
	if got := h.s.summary(row, r, time.Now().UnixMilli()); got.State != progress.Idle || got.Started != before.Started || got.Agents.Failed != 1 {
		t.Errorf("after a history read: %+v, before %+v", got, before)
	}
}

// What a stopped run leaves in the inbox can begin one more, and so can nothing
// at all. A prompt from another client is no such run.
func TestEveryRunOfStoppedWorkIsStopped(t *testing.T) {
	t.Run("after the run", func(t *testing.T) { stopsEveryRun(t, true) })
	t.Run("before its end is known", func(t *testing.T) { stopsEveryRun(t, false) })
}

func stopsEveryRun(t *testing.T, over bool) {
	h := newStopHarness(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, obj{"interrupted": true}) })
	bound := h.s.providers["p"].inWorkspace(h.project.ID, h.ws)
	send := func(typ string, data obj) {
		data["sessionID"] = "ses_a"
		h.s.nativeEvent(t.Context(), bound, obj{"type": typ, "created": float64(time.Now().UnixMilli()), "data": data})
	}
	state := func() progress.State {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		return h.s.summary(h.s.sessions["p~ses_a"], h.s.progress["p~ses_a"], time.Now().UnixMilli()).State
	}
	sendOut(h.s, bound, "ses_a")
	if over {
		send("session.execution.succeeded", obj{})
	}
	if rec := h.post("/api/sessions/p~ses_a/interrupt", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("interrupt: %d %s", rec.Code, rec.Body)
	}
	h.sent(t, "POST /api/session/ses_a/interrupt")
	if !over {
		send("session.execution.succeeded", obj{})
	}
	if got := state(); got != progress.Working {
		t.Errorf("its agent goes on, and it is shown as %s", got)
	}
	ended := float64(time.Now().Add(-10 * time.Second).UnixMilli())
	send("experimental.job.updated", obj{"info": obj{"id": "job_1", "kind": "subagent", "childSessionID": "ses_child", "status": "cancelled", "time": obj{"completed": ended}}})
	send("session.inbox.enqueued", broughtBack("ses_a", "ses_child", "cancelled"))

	for _, run := range []struct{ what, end string }{
		{"the result begins", "session.execution.interrupted"},
		{"what was left of it begins", "session.execution.succeeded"},
	} {
		send("session.execution.started", obj{})
		select {
		case <-h.calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("the run that %s was not stopped", run.what)
		}
		if got := state(); got != progress.Idle {
			t.Errorf("the run that %s is shown as %s", run.what, got)
		}
		if send(run.end, obj{}); state() != progress.Idle {
			t.Errorf("the run that %s ends as %s", run.what, state())
		}
	}

	send("session.inbox.enqueued", obj{"inboxID": "msg_other", "item": obj{"type": "user", "delivery": "steer", "payload": obj{"text": "Go on."}}})
	send("session.execution.started", obj{})
	if got := state(); got != progress.Working {
		t.Errorf("a prompt from another client is shown as %s", got)
	}
	select {
	case call := <-h.calls:
		t.Errorf("a prompt from another client was answered with %s", call)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestLiveToolOrJobOvertakesList(t *testing.T) {
	for _, typ := range []string{"session.tool.called", "session.tool.success", "experimental.job.updated"} {
		t.Run(typ, func(t *testing.T) {
			h, _ := progressHarness(t, "2.6.7", "ses_live")
			h.send("session.execution.started", obj{"sessionID": "ses_live"})
			lock := &scopeRefresh{changed: map[string]bool{}}
			h.s.scopeLocks[h.p.ID+"~"+h.p.workspaceID] = lock
			data := obj{"sessionID": "ses_live", "name": "write", "id": "call_1"}
			if typ == "experimental.job.updated" {
				data = obj{"info": obj{"kind": "subagent", "sessionID": "ses_live", "childSessionID": "ses_child", "status": "running"}}
			}
			h.send(typ, data)
			if !lock.changed["ses_live"] || lock.changed["ses_child"] {
				t.Errorf("an older list could close this run before its tool or agents settle, or miss a new agent: %v", lock.changed)
			}
			if typ == "experimental.job.updated" {
				object(data["info"])["status"] = "completed"
				if h.send(typ, data); !lock.changed["ses_child"] {
					t.Error("an older list could start an agent again that has just ended")
				}
			}
		})
	}
}

// With older OpenCode the parent's run stays open while its agents work.
// The list can show it idle after they stopped but ahead of the outcome.
// That gap must not tell the user or a phone that it completed.
func TestStopWhileWaitingForTheOutcome(t *testing.T) {
	for _, test := range []struct {
		result string
		state  progress.State
	}{
		{"interrupted", progress.Idle},
		{"succeeded", progress.Done},
		{"failed", progress.Failed},
		{"stop refused", progress.Done},
	} {
		t.Run(test.result, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, inbox := progressHarness(t, "2.2.5", "ses_parent")
				parent := obj{"sessionID": "ses_parent"}
				h.send("session.execution.started", parent)
				agents := func(status string) {
					for _, id := range []string{"one", "two"} {
						h.send("experimental.job.updated", obj{"info": obj{
							"kind": "subagent", "id": "job_" + id, "sessionID": "ses_parent", "childSessionID": "ses_" + id, "status": status,
						}})
					}
				}
				agents("running")
				if got := h.summary(h.key); got.Agents.Running != 2 {
					t.Fatalf("before stop: %+v", got)
				}
				h.s.mu.Lock()
				row := h.s.sessions[h.key]
				h.s.mu.Unlock()
				work := h.s.stopWork(row)
				agents("cancelled")
				time.Sleep(time.Millisecond)
				h.s.save(h.p, obj{"id": "ses_parent"}, "idle", nil)
				if shown := states(h.shown(t, h.key)); shown != "working idle" || len(inbox) != 0 {
					t.Errorf("before outcome: %s with %d notifications", shown, len(inbox))
				}
				time.Sleep(time.Millisecond)
				if test.result == "stop refused" {
					h.s.goesOn(work)
				} else {
					h.send("session.execution."+test.result, parent)
				}
				if got := h.summary(h.key); got.State != test.state {
					t.Errorf("result: %+v", got)
				}
				if test.result == "interrupted" {
					if shown := states(h.shown(t, h.key)); shown != "working idle" || len(inbox) != 0 {
						t.Errorf("after stop: %s with %d notifications", shown, len(inbox))
					}
				} else if shown := h.shown(t, h.key); shown[len(shown)-1].State != test.state {
					t.Errorf("final notification: %s", states(shown))
				}
			})
		})
	}
}

// A terminal failure can arrive just after an idle list at the same
// timestamp. Keep the one notification for the confirmed outcome.
func TestFailureAfterIdleListIsNotAnnouncedAsSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, inbox := progressHarness(t, "2.6.7", "ses_refused")
		h.send("session.execution.started", obj{"sessionID": "ses_refused"})
		time.Sleep(time.Second)
		h.s.save(h.p, obj{"id": "ses_refused"}, "idle", nil)
		if got := h.summary(h.key); got.Outcome != "unknown" || len(inbox) != 0 {
			t.Errorf("before failure: %+v, %d notifications", got, len(inbox))
		}
		h.send("session.execution.failed", obj{"sessionID": "ses_refused", "error": obj{"message": "fixture refusal"}})
		if got := h.summary(h.key); got.State != progress.Failed || got.Outcome != "failed" || got.Note == nil || got.Note.Text != "fixture refusal" {
			t.Fatalf("after failure: %+v", got)
		}
		if len(inbox) != 1 || (<-inbox).Kind != "failed" {
			t.Fatal("expected only a failure notification")
		}
	})
}

// On a busy computer the list that finds a session at work can be taken in when
// the run is over, and before the stream has told of either. The user has not
// seen that end.
func TestAnEndToldLateIsNews(t *testing.T) {
	for outcome, want := range map[string]progress.State{"failed": progress.Failed, "succeeded": progress.Done} {
		h, inbox := progressHarness(t, "2.4.3", "ses_late")
		now := time.Now().UnixMilli()
		tell := func(typ string, at int64) {
			h.s.nativeEvent(context.Background(), h.p, obj{"type": typ, "created": float64(at), "data": obj{"sessionID": "ses_late", "error": obj{"message": "fixture refusal"}}})
		}
		h.s.save(h.p, obj{"id": "ses_late", "title": "작업"}, "running", nil)
		tell("session.execution.started", now-285)
		tell("session.execution."+outcome, now-146)
		if got := h.summary(h.key); got.State != want || got.Outcome != outcome || got.Started != now-285 || got.Ended != now-146 {
			t.Errorf("%s: %+v", outcome, got)
		}
		if len(inbox) != 1 {
			t.Errorf("%s: %d notifications", outcome, len(inbox))
		}
	}
}

// Even when an agent's start, input and result are delivered together,
// its first concrete action must reach the session list.
func TestFirstToolIsVisibleInABatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.4.3", "ses_child")
		row := obj{"sessionID": "ses_child"}
		h.send("session.execution.started", row)
		call := obj{"sessionID": "ses_child", "id": "call_1", "name": "shell", "assistantMessageID": "msg_1"}
		h.send("session.tool.input.started", call)
		h.send("session.tool.called", obj{"sessionID": "ses_child", "id": "call_1", "name": "shell", "assistantMessageID": "msg_1", "input": obj{"command": "pwd"}})
		h.send("session.tool.success", call)
		h.send("session.execution.succeeded", row)
		shown := h.shown(t, h.key)
		if !slices.ContainsFunc(shown, func(v progress.Summary) bool { return v.Tool != nil && v.Tool.Target == "pwd" }) {
			t.Fatalf("first call was never shown: %+v", shown)
		}
		last := shown[len(shown)-1]
		if last.Tool != nil || last.Calls != 1 || last.Outcome != "succeeded" {
			t.Fatalf("last: %+v", last)
		}
	})
}
