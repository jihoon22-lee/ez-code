package progress

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type event struct {
	Type    string         `json:"type"`
	Created float64        `json:"created"`
	Data    map[string]any `json:"data"`
}

func (e event) at() int64 { return int64(e.Created) }

func recording(t *testing.T, name string) []event {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []event
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var e event
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// features are the events the pinned binaries sent for one feature each.
func features(t *testing.T, version, section string) []event {
	t.Helper()
	raw, err := os.ReadFile("../ade/testdata/native-features-v" + version + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Sections map[string][]event `json:"sections"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Sections[section]) == 0 {
		t.Fatalf("no %s events of %s", section, version)
	}
	return file.Sections[section]
}

func of(e event, session string) bool {
	info, _ := e.Data["info"].(map[string]any)
	return e.Data["sessionID"] == session || info["sessionID"] == session
}

// status is what the session row says after an event, as the Daemon keeps it.
func status(before, typ string) string {
	switch typ {
	case "session.execution.started":
		return "running"
	case "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		return strings.TrimPrefix(typ, "session.execution.")
	}
	return before
}

func apply(tr *Tracker, at int64, typ string, data map[string]any) { tr.Apply(typ, data, at) }

func TestSubagentsKeepTheirSessionWorking(t *testing.T) {
	for _, version := range []string{"2.4.3", "2.6.7"} {
		t.Run(version, func(t *testing.T) {
			tr, row, ends, last := New("/fixture/work"), "idle", 0, int64(0)
			var started int64
			for _, e := range recording(t, "opencode-"+version+"-subagents.jsonl") {
				last = e.at()
				if !of(e, "ses_parent") {
					continue
				}
				tr.Apply(e.Type, e.Data, e.at())
				row = status(row, e.Type)
				if e.Type == "session.execution.started" && started == 0 {
					started = e.at()
				}
				got := tr.Summary(Context{Status: row, Now: e.at()})
				if e.Type == "session.execution.succeeded" {
					ends++
				}
				switch {
				case e.Type == "session.execution.succeeded" && ends == 1:
					// OpenCode ends the parent's run as soon as it has delegated.
					if got.State != Working || got.Phase != "agents" || got.Agents != (Agents{Running: 2}) {
						t.Errorf("delegated: %+v", got)
					}
				case ends == 1 && got.State != Working:
					t.Errorf("%s: %s before the parent went on", e.Type, got.State)
				}
				if started > 0 && got.Started != started {
					t.Errorf("%s: started = %d, want the time of the user's prompt %d", e.Type, got.Started, started)
				}
			}
			got := tr.Summary(Context{Status: row, Now: last + settle + 1})
			if ends != 2 || got.State != Done || got.Agents != (Agents{Done: 2}) || got.Ended == 0 {
				t.Errorf("after %d ends: %+v", ends, got)
			}
			agents := tr.Detail().Agents
			if len(agents) != 2 || agents[0].Session == "" || agents[0].Kind != "General" && agents[0].Kind != "general" ||
				agents[0].Name != "Read the parser" && agents[0].Name != "Read the lexer" || agents[0].Status != "succeeded" {
				t.Errorf("agents = %+v", agents)
			}
		})
	}
}

func TestBlockingSubagents(t *testing.T) {
	tr, row := New("/fixture/work"), "idle"
	most := 0
	for _, e := range recording(t, "opencode-2.2.5-subagents.jsonl") {
		if !of(e, "ses_parent") {
			continue
		}
		tr.Apply(e.Type, e.Data, e.at())
		row = status(row, e.Type)
		got := tr.Summary(Context{Status: row, Now: e.at()})
		if got.Agents.Running > most {
			most = got.Agents.Running
			if got.State != Working {
				t.Errorf("%s: %+v", e.Type, got)
			}
		}
		if got.Agents.Running == 2 && (got.Phase != "agents" || got.Tool != nil) {
			t.Errorf("%s: the call that only waits for its agents is shown: %+v", e.Type, got)
		}
	}
	got := tr.Summary(Context{Status: row, Now: 1 << 60})
	if most != 2 || got.State != Done || got.Agents != (Agents{Done: 2}) {
		t.Errorf("most %d, end %+v", most, got)
	}
}

func TestTodoToolCallsAreThePlan(t *testing.T) {
	for _, version := range []string{"2.2.5", "2.4.3", "2.6.7"} {
		t.Run(version, func(t *testing.T) {
			tr, row := New("/fixture/work"), "idle"
			var seen []Plan
			for _, e := range recording(t, "opencode-"+version+"-todo.jsonl") {
				tr.Apply(e.Type, e.Data, e.at())
				row = status(row, e.Type)
				if p := tr.Summary(Context{Status: row, Now: e.at()}).Plan; p != nil && (len(seen) == 0 || *p != seen[len(seen)-1]) {
					seen = append(seen, *p)
				}
			}
			want := []Plan{{0, 2, "Read the code", ""}, {1, 2, "Write the fix", ""}, {2, 2, "", ""}}
			if !reflect.DeepEqual(seen, want) {
				t.Errorf("plan went %+v, want %+v", seen, want)
			}
			if items := tr.Detail().Plan; len(items) != 2 || items[0] != (Item{Text: "Read the code", Status: "completed"}) {
				t.Errorf("items = %+v", items)
			}
		})
	}
}

func TestShellCall(t *testing.T) {
	for _, version := range []string{"2.2.5", "2.4.3", "2.5.1", "2.6.3"} {
		t.Run(version, func(t *testing.T) {
			tr, row := New("/fixture/probe-provider-v2"), "idle"
			var phases []string
			for _, e := range features(t, version, "progress") {
				tr.Apply(e.Type, e.Data, e.at())
				row = status(row, e.Type)
				got := tr.Summary(Context{Status: row, Now: e.at()})
				if got.State == Working && (len(phases) == 0 || phases[len(phases)-1] != got.Phase) {
					phases = append(phases, got.Phase)
				}
				if e.Type == "session.tool.called" {
					want := &Tool{Name: "shell", Kind: "shell", Target: "for i in 1 2 3 4 5 6; do echo probe-$i; sleep 1; done", Started: e.at()}
					if !reflect.DeepEqual(got.Tool, want) {
						t.Errorf("tool = %+v, want %+v", got.Tool, want)
					}
				}
			}
			if want := []string{"model", "tool", "model", "writing"}; !reflect.DeepEqual(phases, want) {
				t.Errorf("phases = %v, want %v", phases, want)
			}
			if got := tr.Summary(Context{Status: row, Now: 1 << 60}); got.State != Done || got.Calls != 1 || got.Tool != nil || got.Jobs != 0 {
				t.Errorf("end = %+v", got)
			}
		})
	}
}

func TestBackgroundShell(t *testing.T) {
	tr, row := New(""), "idle"
	events := features(t, "2.6.3", "background")
	ends := 0
	for _, e := range events {
		tr.Apply(e.Type, e.Data, e.at())
		row = status(row, e.Type)
		if e.Type == "session.execution.succeeded" {
			if ends++; ends == 1 {
				// A server the agent leaves running never ends: the run's end is what the user wants to know.
				if got := tr.Summary(Context{Status: row, Now: e.at()}); got.State != Done || got.Jobs != 1 {
					t.Errorf("run ended with a job left: %+v", got)
				}
				got := tr.Summary(Context{Status: row, Now: e.at(), Seen: e.at()})
				if got.State != Waiting || got.Wait == nil || got.Wait.Kind != "job" || got.Wait.Text != "sleep 30; echo bg-done" {
					t.Errorf("seen: %+v", got)
				}
			}
		}
	}
	last := events[len(events)-1].at()
	if got := tr.Summary(Context{Status: row, Now: last}); ends != 2 || got.State != Done || got.Jobs != 0 {
		t.Errorf("after %d ends: %+v", ends, got)
	}
	if got := tr.Summary(Context{Status: row, Now: last, Seen: last}); got.State != Idle {
		t.Errorf("seen at the end: %+v", got)
	}
}

func TestRetryWaits(t *testing.T) {
	tr, row := New(""), "idle"
	waited := false
	for _, e := range features(t, "2.6.3", "retry") {
		tr.Apply(e.Type, e.Data, e.at())
		row = status(row, e.Type)
		got := tr.Summary(Context{Status: row, Now: e.at()})
		if e.Type == "session.retry.scheduled" {
			waited = true
			want := &Wait{Kind: "retry", Until: 1800000006051, Attempt: 2, Text: "Probe rate limited"}
			if got.State != Waiting || !reflect.DeepEqual(got.Wait, want) {
				t.Errorf("retry: %+v %+v", got, got.Wait)
			}
		} else if got.State == Waiting {
			t.Errorf("%s: still waiting", e.Type)
		}
	}
	if !waited {
		t.Fatal("no retry in the recording")
	}
}

func TestCompaction(t *testing.T) {
	tr, row := New(""), "idle"
	for _, e := range features(t, "2.6.3", "compactEnded") {
		tr.Apply(e.Type, e.Data, e.at())
		row = status(row, e.Type)
		if got := tr.Summary(Context{Status: row, Now: e.at()}); e.Type == "session.compaction.started" && got.Phase != "compacting" {
			t.Errorf("compacting: %+v", got)
		} else if e.Type == "session.compaction.ended" && got.Phase != "model" {
			t.Errorf("compacted: %+v", got)
		}
	}
	// The user asked only for this: nothing to look at.
	if got := tr.Summary(Context{Status: row, Now: 1 << 60}); got.State != Idle {
		t.Errorf("end = %+v", got)
	}
}

func begin(tr *Tracker, at int64) { apply(tr, at, "session.execution.started", nil) }
func end(tr *Tracker, at int64, how string) {
	apply(tr, at, "session.execution."+how, nil)
}
func use(tr *Tracker, at int64, message, id, name string, input map[string]any) {
	apply(tr, at, "session.tool.called", map[string]any{"assistantMessageID": message, "id": id, "name": name, "input": input})
}
func finish(tr *Tracker, at int64, message, id string) {
	apply(tr, at, "session.tool.success", map[string]any{"assistantMessageID": message, "id": id})
}

func TestStates(t *testing.T) {
	ask := []Ask{{Kind: "question", Text: "재시도를 몇 번까지 할까요?", Since: 150}}
	under, broken := &Hold{Text: "pnpm install", Since: 250}, &Hold{Text: "pnpm install", Since: 260, Failed: true}
	ended := func(tr *Tracker) { begin(tr, 100); end(tr, 200, "succeeded") }
	for _, c := range []struct {
		name  string
		after func(*Tracker)
		ctx   Context
		want  State
		since int64
	}{
		{"never ran", func(*Tracker) {}, Context{Status: "idle"}, Idle, 0},
		{"running", func(tr *Tracker) { begin(tr, 100) }, Context{Status: "running"}, Working, 100},
		{"asks", func(tr *Tracker) { begin(tr, 100) }, Context{Status: "running", Asks: ask}, Reply, 150},
		{"asks after its run", func(tr *Tracker) { begin(tr, 100); end(tr, 200, "succeeded") }, Context{Status: "idle", Asks: ask}, Reply, 150},
		{"succeeded", func(tr *Tracker) { begin(tr, 100); end(tr, 200, "succeeded") }, Context{Status: "idle"}, Done, 200},
		{"succeeded and seen", func(tr *Tracker) { begin(tr, 100); end(tr, 200, "succeeded") }, Context{Status: "idle", Seen: 200}, Idle, 200},
		{"failed", func(tr *Tracker) { begin(tr, 100); end(tr, 200, "failed") }, Context{Status: "failed"}, Failed, 200},
		{"failed and seen", func(tr *Tracker) { begin(tr, 100); end(tr, 200, "failed") }, Context{Status: "failed", Seen: 201}, Idle, 200},
		{"stopped by the user", func(tr *Tracker) { begin(tr, 100); end(tr, 200, "interrupted") }, Context{Status: "interrupted"}, Idle, 200},
		{"cut with its process", func(tr *Tracker) { begin(tr, 100); tr.Cut(200) }, Context{Status: "interrupted"}, Failed, 200},
		{"seen before the next end", func(tr *Tracker) {
			begin(tr, 100)
			end(tr, 200, "succeeded")
			begin(tr, 300)
			end(tr, 400, "succeeded")
		}, Context{Status: "idle", Seen: 250}, Done, 400},
		{"held", func(*Tracker) {}, Context{Status: "idle", Queued: 1, Hold: under}, Waiting, 250},
		{"held with nothing to send", func(*Tracker) {}, Context{Status: "idle", Hold: under}, Idle, 0},
		{"held while its run goes on", func(tr *Tracker) { begin(tr, 100) }, Context{Status: "running", Queued: 1, Hold: broken}, Working, 100},
		{"held after a run nobody saw", ended, Context{Status: "idle", Queued: 1, Hold: under}, Done, 200},
		{"held for good", func(*Tracker) {}, Context{Status: "idle", Queued: 1, Hold: broken}, Failed, 260},
		{"held for good, and seen", ended, Context{Status: "idle", Seen: 400, Queued: 1, Hold: broken}, Failed, 260},
		{"its work is checked", ended, Context{Status: "idle", Checks: &Hold{Since: 270}}, Waiting, 270},
		{"checked while it works again", func(tr *Tracker) { begin(tr, 100) }, Context{Status: "running", Checks: &Hold{Since: 270}}, Working, 100},
		{"asks although it is held", ended, Context{Status: "idle", Queued: 1, Hold: broken, Asks: ask}, Reply, 150},
	} {
		tr := New("")
		c.after(tr)
		c.ctx.Now = 500
		if got := tr.Summary(c.ctx); got.State != c.want || got.Since != c.since {
			t.Errorf("%s: %s since %d, want %s since %d", c.name, got.State, got.Since, c.want, c.since)
		} else if by := got.Wait != nil && *got.Wait == (Wait{Kind: "prepare", Text: "pnpm install"}); by != (c.since == 250 || c.since == 260) {
			t.Errorf("%s: waits for %+v", c.name, got.Wait)
		}
	}
	// The one that waits longest is shown; how many there are only when there are more.
	tr := New("")
	begin(tr, 100)
	asks := append([]Ask{{Kind: "permission", Text: "make install", Since: 300}}, ask...)
	if got := tr.Summary(Context{Status: "running", Now: 500, Asks: asks}); got.Ask.Text != ask[0].Text || got.Asks != 2 {
		t.Errorf("two requests: %+v of %d", got.Ask, got.Asks)
	}
	if got := tr.Summary(Context{Status: "running", Now: 500, Asks: ask}); got.Asks != 0 {
		t.Errorf("one request is counted: %d", got.Asks)
	}
}

// A list read can tell what a gap in the stream hid.
func TestObserve(t *testing.T) {
	tr := New("")
	tr.Observe("busy", 100)
	if got := tr.Summary(Context{Status: "busy", Now: 150}); got.State != Working || got.Started != 0 {
		t.Errorf("found running: %+v, its start is not known", got)
	}
	tr.Observe("idle", 200)
	if got := tr.Summary(Context{Status: "idle", Now: 200}); got.State != Done || got.Ended != 200 || got.Outcome != "unknown" {
		t.Errorf("ended out of sight: %+v", got)
	}
	tr.Observe("idle", 300)
	if got := tr.Summary(Context{Status: "idle", Now: 300}); got.Ended != 200 {
		t.Errorf("an idle session ended again: %+v", got)
	}
	begin(tr, 400)
	tr.Observe("busy", 410)
	if got := tr.Summary(Context{Status: "busy", Now: 420}); got.Started != 400 {
		t.Errorf("the known start is lost: %+v", got)
	}
	use(tr, 420, "m1", "c1", "shell", map[string]any{"command": "make"})
	tr.Observe("interrupted", 500)
	if got := tr.Summary(Context{Status: "interrupted", Now: 500}); got.State != Idle || got.Tool != nil {
		t.Errorf("stopped out of sight: %+v", got)
	}
	tr.Observe("idle", 600)
	if got := tr.Summary(Context{Status: "idle", Now: 600}); got.Ended != 500 || got.State != Idle {
		t.Errorf("a later list read changes how it ended: %+v", got)
	}
}

// The session's own record and the stream tell of the same end, and not at the
// same millisecond. Whichever comes first, an end that was seen stays seen.
func TestAnEndToldTwice(t *testing.T) {
	for _, apart := range []int64{-3, 0, 3} {
		var tr Tracker
		begin(&tr, 100)
		tr.Apply("session.execution.snapshot", map[string]any{"status": "succeeded", "started": 100.0, "ended": 500.0}, 500)
		tr.Apply("session.execution.succeeded", nil, 500+apart)
		if got := tr.Summary(Context{Status: "idle", Now: 600}); got.State != Done || got.Ended != 500 {
			t.Fatalf("%d ms apart: %+v", apart, got)
		}
		if got := tr.Summary(Context{Status: "idle", Now: 600, Seen: 500}); got.State != Idle {
			t.Fatalf("%d ms apart, seen: %+v", apart, got)
		}
	}
	// An end long after it is the end of a run whose start the stream lost.
	var tr Tracker
	begin(&tr, 100)
	tr.Apply("session.execution.succeeded", nil, 500)
	tr.Apply("session.execution.succeeded", nil, 5000)
	if got := tr.Summary(Context{Status: "idle", Now: 6000, Seen: 500}); got.State != Done || got.Ended != 5000 {
		t.Fatalf("a later end: %+v", got)
	}
}

func TestCurrentCall(t *testing.T) {
	tr := New("/w")
	begin(tr, 100)
	apply(tr, 110, "session.tool.input.started", map[string]any{"assistantMessageID": "m1", "id": "c1", "name": "write"})
	if got := tr.Summary(Context{Status: "running", Now: 110}); !reflect.DeepEqual(got.Tool, &Tool{Name: "write", Kind: "edit", Started: 110}) {
		t.Errorf("its input is being written: %+v", got.Tool)
	}
	use(tr, 120, "m1", "c1", "", map[string]any{"path": "/w/a.go"})
	use(tr, 130, "m1", "c2", "read", map[string]any{"path": "/w/b.go"})
	got := tr.Summary(Context{Status: "running", Now: 140})
	if !reflect.DeepEqual(got.Tool, &Tool{Name: "write", Kind: "edit", Target: "a.go", Started: 120}) || got.Tools != 2 {
		t.Errorf("the call that runs longest: %+v of %d", got.Tool, got.Tools)
	}
	finish(tr, 150, "m1", "c1")
	if got := tr.Summary(Context{Status: "running", Now: 150}); got.Tool.Target != "b.go" || got.Tools != 0 || got.Files != 1 || got.Calls != 2 {
		t.Errorf("one left: %+v %+v", got, got.Tool)
	}
	// The end of c2 was missed; the model cannot go on before its calls ended.
	apply(tr, 160, "session.step.started", map[string]any{"assistantMessageID": "m2"})
	if got := tr.Summary(Context{Status: "running", Now: 160}); got.Tool != nil || got.Phase != "model" {
		t.Errorf("next step: %+v", got)
	}
}

// OpenCode runs MCP tools inside its execute tool.
func TestInnerCalls(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	use(tr, 110, "m1", "c1", "execute", map[string]any{"code": "await tools.ask_fixture.ask_user({})"})
	progress := func(at int64, calls ...any) {
		apply(tr, at, "session.tool.progress", map[string]any{"assistantMessageID": "m1", "id": "c1", "metadata": map[string]any{"toolCalls": calls}})
	}
	progress(120, map[string]any{"tool": "docs.search", "status": "completed"}, map[string]any{"tool": "github.get_issue", "status": "running", "input": map[string]any{"query": "login"}})
	if got := tr.Summary(Context{Status: "running", Now: 130}).Tool; !reflect.DeepEqual(got, &Tool{Name: "github.get_issue", Kind: "mcp", Target: "login", Started: 120}) {
		t.Errorf("inner = %+v", got)
	}
	progress(140, map[string]any{"tool": "github.get_issue", "status": "completed"})
	if got := tr.Summary(Context{Status: "running", Now: 150}).Tool; got == nil || got.Name != "execute" {
		t.Errorf("between inner calls = %+v", got)
	}
}

func TestRepeatedCalls(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	for i := range 6 {
		use(tr, int64(110+i*10), "m1", string(rune('a'+i)), "shell", map[string]any{"command": "go build ./...", "timeout": 1.0})
		finish(tr, int64(115+i*10), "m1", string(rune('a'+i)))
		got := tr.Summary(Context{Status: "running", Now: 200}).Repeat
		if want := map[bool]int{true: i + 1}[i >= 4]; got != want {
			t.Errorf("after %d equal calls: %d, want %d", i+1, got, want)
		}
	}
	use(tr, 300, "m2", "z", "shell", map[string]any{"command": "go vet ./..."})
	if got := tr.Summary(Context{Status: "running", Now: 300}).Repeat; got != 0 {
		t.Errorf("another call: %d", got)
	}
}

func TestPlanNotices(t *testing.T) {
	tr := New("")
	plan := func(at int64, items ...string) {
		entries := []any{}
		for i := 0; i+1 < len(items); i += 2 {
			entries = append(entries, map[string]any{"content": items[i], "status": items[i+1]})
		}
		apply(tr, at, "session.plan.updated", map[string]any{"entries": entries})
	}
	at := func(status string, now int64) *Plan { return tr.Summary(Context{Status: status, Now: now}).Plan }
	begin(tr, 100)
	plan(110, "Read", "completed", "Fix", "pending", "Drop", "cancelled")
	if got := at("running", 110); !reflect.DeepEqual(got, &Plan{Done: 1, Total: 2, Next: "Fix"}) {
		t.Errorf("plan = %+v", got)
	}
	end(tr, 200, "succeeded")
	begin(tr, 300)
	if got := at("running", 300); got == nil || got.Total != 2 {
		t.Errorf("an open plan goes on in the next run: %+v", got)
	}
	plan(310, "Read", "completed", "Fix", "completed")
	end(tr, 400, "succeeded")
	if got := at("idle", 400); !reflect.DeepEqual(got, &Plan{Done: 2, Total: 2}) {
		t.Errorf("the finished plan stays with its run: %+v", got)
	}
	begin(tr, 500)
	if got := at("running", 500); got != nil {
		t.Errorf("a finished plan is not the next run's: %+v", got)
	}
	plan(510, "A", "in_progress")
	plan(520)
	if got := at("running", 520); got != nil {
		t.Errorf("cleared: %+v", got)
	}
}

func TestNamedAgents(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	use(tr, 110, "m1", "t1", "task", map[string]any{"agent": "explore"})
	update := func(at int64, agents ...any) {
		apply(tr, at, "session.subagent.updated", map[string]any{"id": "t1", "agents": agents})
	}
	agent := func(id, status string) any {
		return map[string]any{"id": id, "name": id, "agent": "explore", "task": "Look at " + id, "status": status, "tool": "read", "target": "/x.go", "toolCount": 3.0}
	}
	update(120, agent("Auth", "running"), agent("Cache", "queued"), agent("Docs", "failed"), agent("Web", "succeeded"))
	if got := tr.Summary(Context{Status: "running", Now: 120}); got.Agents != (Agents{Running: 1, Waiting: 1, Failed: 1, Done: 1}) || got.Phase != "agents" {
		t.Errorf("counts = %+v", got)
	}
	// OMP repeats an old state after a newer one.
	update(130, agent("Auth", "queued"))
	if got := tr.Summary(Context{Status: "running", Now: 130}).Agents; got != (Agents{Running: 1, Waiting: 1, Failed: 1, Done: 1}) {
		t.Errorf("counts after a stale state = %+v", got)
	}
	if got := tr.Detail().Agents[0]; got.Name != "Auth" || got.Kind != "explore" || got.Task != "Look at Auth" || got.Tool == nil || got.Tool.Name != "read" || got.Calls != 3 {
		t.Errorf("detail = %+v", got)
	}
	// Agents inside the CLI end with its run, whatever was last heard of them.
	end(tr, 200, "interrupted")
	if got := tr.Summary(Context{Status: "interrupted", Now: 200}); got.State != Idle || got.Agents.Running != 0 || got.Agents.Waiting != 0 {
		t.Errorf("after the run: %+v", got)
	}
}

func TestAgentWaitsForTheUser(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	job := func(at int64, status string) {
		apply(tr, at, "experimental.job.updated", map[string]any{"info": map[string]any{"kind": "subagent", "id": "ses_1", "childSessionID": "ses_1", "status": status, "title": "Read"}})
	}
	job(110, "running")
	end(tr, 120, "succeeded")
	got := tr.Summary(Context{Status: "idle", Now: 130, Asks: []Ask{{Kind: "permission", Text: "shell: rm", Since: 125, Agent: "ses_1"}}})
	if got.State != Reply || got.Agents != (Agents{Waiting: 1}) {
		t.Errorf("asks: %+v", got)
	}
	// The child's own row says it ended even when the job's event was missed.
	tr.Child("ses_1", "failed", 200)
	if got := tr.Summary(Context{Status: "idle", Now: 201}); got.State != Working || got.Recheck != 200+handover {
		t.Errorf("the parent goes on right after its agents: %+v", got)
	}
	if got := tr.Summary(Context{Status: "idle", Now: 200 + handover}); got.State != Done || got.Ended != 200 || got.Agents != (Agents{Failed: 1}) {
		t.Errorf("nothing followed: %+v", got)
	}
	if tr.Child("ses_9", "running", 300) {
		t.Error("a child the session never started is counted")
	}
}

func subagentJob(tr *Tracker, at int64, id, status string) {
	apply(tr, at, "experimental.job.updated", map[string]any{"info": map[string]any{"kind": "subagent", "id": id, "childSessionID": id, "status": status, "title": "Read"}})
}

func TestAgentsOutliveTheRun(t *testing.T) {
	// The list can show the parent's next run before its start arrives.
	tr := New("")
	begin(tr, 100)
	subagentJob(tr, 110, "ses_1", "running")
	end(tr, 120, "succeeded")
	subagentJob(tr, 200, "ses_1", "completed")
	tr.Observe("busy", 210)
	begin(tr, 215)
	if got := tr.Summary(Context{Status: "running", Now: 220}); got.State != Working || got.Started != 100 || got.Agents != (Agents{Done: 1}) {
		t.Errorf("went on: %+v", got)
	}
	end(tr, 300, "succeeded")

	// The next prompt is a new piece of work.
	begin(tr, 300+settle)
	if got := tr.Summary(Context{Status: "running", Now: 300 + settle}); got.Started != 300+settle || got.Agents != (Agents{}) {
		t.Errorf("next prompt: %+v", got)
	}

	// Stopping the parent does not stop its agents.
	subagentJob(tr, 5000, "ses_2", "running")
	end(tr, 5010, "interrupted")
	if got := tr.Summary(Context{Status: "interrupted", Now: 5020}); got.State != Working || got.Phase != "agents" {
		t.Errorf("stopped: %+v", got)
	}
	tr.Child("ses_2", "interrupted", 5030)
	if got := tr.Summary(Context{Status: "interrupted", Now: 5030}); got.State != Idle {
		t.Errorf("all stopped: %+v", got)
	}

	// The user ends the work after the parent's own run.
	begin(tr, 5100)
	subagentJob(tr, 5110, "ses_4", "running")
	end(tr, 5120, "succeeded")
	tr.Stopped(5130)
	if got := tr.Summary(Context{Status: "idle", Now: 5130}); got.State != Working {
		t.Errorf("until its agents have stopped: %+v", got)
	}
	subagentJob(tr, 5140, "ses_4", "cancelled")
	if got := tr.Summary(Context{Status: "idle", Now: 5140}); got.State != Idle || got.Outcome != "interrupted" {
		t.Errorf("stopped work is no result: %+v", got)
	}

	// A failure is told at once; what goes on, after it was seen.
	begin(tr, 6000)
	subagentJob(tr, 6010, "ses_3", "running")
	end(tr, 6020, "failed")
	if got := tr.Summary(Context{Status: "failed", Now: 6030}); got.State != Failed || got.Agents.Running != 1 {
		t.Errorf("failed: %+v", got)
	}
	if got := tr.Summary(Context{Status: "failed", Now: 6030, Seen: 6025}); got.State != Working {
		t.Errorf("failed and seen: %+v", got)
	}
	tr.Cut(6100)
	if got := tr.Summary(Context{Status: "idle", Now: 6110, Seen: 6025}); got.State != Failed || got.Outcome != "cut" || got.Agents != (Agents{Failed: 1}) {
		t.Errorf("the process ended under its agents: %+v", got)
	}
}

// waits puts what an agent brought back, or a prompt of the user, in the inbox.
func waits(tr *Tracker, at int64, id, kind, text string) {
	tr.Apply("session.inbox.enqueued", map[string]any{"inboxID": id, "item": map[string]any{"type": kind, "payload": map[string]any{"text": text}}}, at)
}

const broughtBack = `<background-result kind="subagent" sessionID="ses_1" state="completed" description="Read">` + "\nThe other one is sessionID=\"ses_2\".\n</background-result>"

// A busy OpenCode can take long to begin the run with an agent's result. The
// result waits in the inbox meanwhile, and the work is not over.
func TestAnAgentsResultWaitsForTheNextRun(t *testing.T) {
	delegated := func() *Tracker {
		tr := New("")
		begin(tr, 100)
		subagentJob(tr, 110, "ses_1", "running")
		end(tr, 120, "succeeded")
		return tr
	}
	state := func(tr *Tracker, now int64) Summary {
		t.Helper()
		return tr.Summary(Context{Status: "idle", Now: now})
	}

	tr := delegated()
	waits(tr, 200, "msg_1", "synthetic", broughtBack)
	subagentJob(tr, 200, "ses_1", "completed")
	if got := state(tr, 201+settle); got.State != Working || got.Phase != "agents" || got.Recheck != 200+handover || !tr.Woken(201+settle) {
		t.Errorf("its result waits: %+v", got)
	}
	if got := state(tr, 200+handover); got.State != Done || got.Ended != 200 || tr.Woken(200+handover) {
		t.Errorf("nobody takes it up: %+v", got)
	}
	begin(tr, 5000)
	tr.Apply("session.inbox.delivered", map[string]any{"inboxID": "msg_1"}, 5001)
	end(tr, 5100, "succeeded")
	if got := state(tr, 5101); got.State != Done || got.Started != 100 || got.Ended != 5100 {
		t.Errorf("taken up: %+v", got)
	}

	// Nobody says that it was taken up. The run that began after it did so.
	tr = delegated()
	waits(tr, 200, "msg_1", "synthetic", broughtBack)
	subagentJob(tr, 200, "ses_1", "completed")
	begin(tr, 5000)
	end(tr, 5100, "succeeded")
	if got := state(tr, 5101); got.State != Done || got.Started != 100 || got.Ended != 5100 {
		t.Errorf("taken up without a word: %+v", got)
	}

	// One that comes too late for a run begins another.
	tr = delegated()
	subagentJob(tr, 130, "ses_2", "running")
	subagentJob(tr, 200, "ses_2", "completed")
	begin(tr, 210)
	subagentJob(tr, 220, "ses_1", "completed")
	waits(tr, 220, "msg_1", "synthetic", broughtBack)
	end(tr, 230, "succeeded")
	if got := state(tr, 240); got.State != Working || got.Started != 100 {
		t.Errorf("a result is left: %+v", got)
	}
	tr.Apply("session.inbox.cancelled", map[string]any{"inboxID": "msg_1"}, 245)
	if got := state(tr, 250); got.State != Done || got.Ended != 230 {
		t.Errorf("it was taken out of the inbox: %+v", got)
	}

	// What else waits says nothing of the agents.
	for name, put := range map[string]func(*Tracker){
		"a prompt": func(tr *Tracker) { waits(tr, 200, "msg_1", "user", broughtBack) },
		"another session's": func(tr *Tracker) {
			waits(tr, 200, "msg_1", "synthetic", strings.ReplaceAll(broughtBack, "ses_1", "ses_3"))
		},
		"named in its text": func(tr *Tracker) { waits(tr, 200, "msg_1", "synthetic", "A shell command ended.\n"+broughtBack) },
		"without an ID":     func(tr *Tracker) { waits(tr, 200, "", "synthetic", broughtBack) },
		"the process has ended": func(tr *Tracker) {
			waits(tr, 200, "msg_1", "synthetic", broughtBack)
			tr.Cut(210)
			tr.run.Outcome = "succeeded"
		},
	} {
		tr := delegated()
		subagentJob(tr, 200, "ses_1", "completed")
		put(tr)
		if got := state(tr, 210+settle); got.State != Done || tr.Woken(210+settle) {
			t.Errorf("%s: %+v", name, got)
		}
	}

	// An agent has ended, and what it brings back is still on its way. The call
	// that sent it out says so, and so does its job where there are such events.
	for name, sent := range map[string]func(*Tracker){
		"job": func(tr *Tracker) { subagentJob(tr, 110, "ses_1", "running") },
		"call": func(tr *Tracker) {
			call := map[string]any{"assistantMessageID": "m1", "id": "c1", "name": "subagent", "input": map[string]any{"description": "Read"}, "metadata": map[string]any{"sessionID": "ses_1", "status": "running"}}
			apply(tr, 105, "session.tool.called", call)
			apply(tr, 110, "session.tool.success", call)
		},
	} {
		tr := New("")
		begin(tr, 100)
		sent(tr)
		end(tr, 120, "succeeded")
		tr.Child("ses_1", "succeeded", 200)
		if got := state(tr, 201+settle); got.State != Working || got.Recheck != 200+handover {
			t.Errorf("%s: it is on its way: %+v", name, got)
		}
		if got := state(tr, 200+handover); got.State != Done || got.Ended != 200 {
			t.Errorf("%s: it never comes: %+v", name, got)
		}
		over := *tr
		over.agents = slices.Clone(tr.agents)
		apply(&over, 300, "experimental.job.snapshot", map[string]any{"ids": []any{}})
		if got := state(&over, 201+settle); got.State != Done || got.Ended != 200 {
			t.Errorf("%s: the list has the job no more: %+v", name, got)
		}
		waits(tr, 5000, "msg_1", "synthetic", broughtBack)
		subagentJob(tr, 5010, "ses_1", "completed")
		if got := state(tr, 9000); got.State != Working {
			t.Errorf("%s: it is there: %+v", name, got)
		}
		begin(tr, 9000)
		tr.Apply("session.inbox.delivered", map[string]any{"inboxID": "msg_1"}, 9001)
		end(tr, 9100, "succeeded")
		if got := state(tr, 9101); got.State != Done || got.Started != 100 || got.Ended != 9100 {
			t.Errorf("%s: taken up: %+v", name, got)
		}
	}

	// Stopped work does not wait for a result, though one still begins a run.
	tr = delegated()
	tr.Stopped(150)
	subagentJob(tr, 200, "ses_1", "cancelled")
	waits(tr, 200, "msg_1", "synthetic", broughtBack)
	if got := state(tr, 201+settle); got.State != Idle || got.Outcome != "interrupted" || !tr.Woken(201+settle) {
		t.Errorf("stopped: %+v", got)
	}
	// So can what that run leaves, stopped as well. A prompt begins the user's.
	tr.Skip(290)
	end(tr, 300, "interrupted")
	if !tr.Woken(201 + settle) {
		t.Error("stopped again: the next run would be taken for new work")
	}
	waits(tr, 310, "msg_2", "user", "Go on.")
	if tr.Woken(320) {
		t.Error("prompted: the next run would be taken for one that the result began")
	}
	tr.Apply("session.inbox.cancelled", map[string]any{"inboxID": "msg_2"}, 330)
	if !tr.Woken(340) {
		t.Error("the prompt was taken back, and still counts")
	}
}

// OpenCode can begin one more run in stopped work when nothing is left to do.
// Such a run ends before anybody could stop it, and completes nothing.
func TestARunThatDoesNothingCompletesNoStoppedWork(t *testing.T) {
	stopped := func() *Tracker {
		tr := New("")
		begin(tr, 100)
		subagentJob(tr, 110, "ses_1", "running")
		end(tr, 120, "interrupted")
		subagentJob(tr, 130, "ses_1", "cancelled")
		tr.Skip(200)
		return tr
	}
	state := func(tr *Tracker) (State, string) {
		s := tr.Summary(Context{Status: "succeeded", Now: 5000})
		return s.State, s.Outcome
	}
	tr := stopped()
	end(tr, 210, "succeeded")
	if state, outcome := state(tr); state != Idle || outcome != "interrupted" {
		t.Errorf("nothing was done: %s, %s", state, outcome)
	}
	tr = stopped()
	tr.Apply("session.step.started", map[string]any{"assistantMessageID": "msg_1"}, 205)
	end(tr, 210, "succeeded")
	if state, outcome := state(tr); state != Done || outcome != "succeeded" {
		t.Errorf("the model has answered: %s, %s", state, outcome)
	}
	// Nor does it say anything of the run after it.
	tr = stopped()
	end(tr, 210, "interrupted")
	begin(tr, 300)
	end(tr, 310, "succeeded")
	if state, outcome := state(tr); state != Done || outcome != "succeeded" {
		t.Errorf("a new prompt: %s, %s", state, outcome)
	}
}

// The request to stop can come when the run is over already, which the stream
// tells later. Its agents are stopped by it all the same.
func TestAStopAfterTheEndOfTheRun(t *testing.T) {
	for _, test := range []struct {
		what    string
		then    func(tr *Tracker)
		state   State
		outcome string
	}{
		{"the agent worked on", func(tr *Tracker) {
			end(tr, 120, "succeeded")
			subagentJob(tr, 130, "ses_1", "cancelled")
		}, Idle, "interrupted"},
		{"a list told of the end first", func(tr *Tracker) {
			tr.Observe("succeeded", 125)
			end(tr, 120, "succeeded")
			subagentJob(tr, 130, "ses_1", "cancelled")
		}, Idle, "interrupted"},
		{"the agent was through", func(tr *Tracker) {
			subagentJob(tr, 115, "ses_1", "completed")
			end(tr, 120, "succeeded")
		}, Done, "succeeded"},
		{"the run failed", func(tr *Tracker) {
			end(tr, 120, "failed")
			subagentJob(tr, 130, "ses_1", "cancelled")
		}, Failed, "failed"},
		{"the CLI could not be told", func(tr *Tracker) {
			tr.NotStopped()
			end(tr, 120, "succeeded")
			subagentJob(tr, 130, "ses_1", "completed")
		}, Done, "succeeded"},
		{"a prompt goes on with it", func(tr *Tracker) {
			end(tr, 120, "succeeded")
			begin(tr, 200)
			end(tr, 210, "succeeded")
			subagentJob(tr, 230, "ses_1", "completed")
		}, Done, "succeeded"},
	} {
		tr := New("")
		begin(tr, 100)
		subagentJob(tr, 110, "ses_1", "running")
		tr.Stopped(112)
		if s := tr.Summary(Context{Status: "running", Now: 113}); s.State != Working {
			t.Errorf("%s: before that it is %s", test.what, s.State)
		}
		test.then(tr)
		if s := tr.Summary(Context{Status: "succeeded", Now: 5000}); s.State != test.state || s.Outcome != test.outcome {
			t.Errorf("%s: %s, %s", test.what, s.State, s.Outcome)
		}
	}
}

func TestJobsOfAHistoryRead(t *testing.T) {
	info := func(id, status string, done float64) map[string]any {
		return map[string]any{"info": map[string]any{"kind": "subagent", "id": id, "childSessionID": id, "status": status, "time": map[string]any{"completed": done}}}
	}
	tr := New("")
	tr.Restore(Saved{Started: 1000, Latest: 1000, Ended: 1500, Outcome: "succeeded"})
	tr.Recover([]Event{
		{Type: "session.execution.snapshot", Data: map[string]any{"status": "succeeded", "started": 1000.0, "ended": 1500.0}, At: 1500},
		{Type: "experimental.job.updated", Data: info("ses_old", "completed", 500), At: 500},
		{Type: "experimental.job.updated", Data: info("ses_1", "running", 0), At: 1100},
	}, nil)
	// Without the job the restarted Daemon would call the delegated work done.
	if got := tr.Summary(Context{Status: "idle", Now: 9000}); got.State != Working || got.Started != 1000 || got.Agents != (Agents{Running: 1}) {
		t.Errorf("recovered: %+v", got)
	}
}

// OpenCode lists only the agents that still run in the background, while the
// call that sent one out keeps saying that it does.
func TestAHistoryReadStartsNoAgentAgain(t *testing.T) {
	event := func(at int64, typ string, data map[string]any) Event { return Event{Type: typ, Data: data, At: at} }
	// The second run of the work, begun with what the agents brought back.
	read := func(running ...string) []Event {
		events := []Event{
			event(210, "session.execution.snapshot", map[string]any{"status": "running", "started": 210.0, "ended": 0.0}),
			event(105, "session.step.started", map[string]any{"assistantMessageID": "m1"}),
		}
		for _, id := range []string{"1", "2"} {
			call := map[string]any{"assistantMessageID": "m1", "id": "c" + id, "name": "subagent", "input": map[string]any{"description": "Read"},
				"metadata": map[string]any{"sessionID": "ses_" + id, "status": "running"}}
			events = append(events, event(106, "session.tool.called", call), event(110, "session.tool.success", call))
		}
		events = append(events, event(212, "session.step.started", map[string]any{"assistantMessageID": "m2"}))
		ids := []any{"sh_1"}
		for _, id := range running {
			ids = append(ids, id)
			events = append(events, event(110, "experimental.job.updated", map[string]any{"info": map[string]any{
				"kind": "subagent", "id": id, "childSessionID": id, "status": "running", "time": map[string]any{"started": 110.0}}}))
		}
		return append(events, event(300, "experimental.job.snapshot", map[string]any{"ids": ids}))
	}
	followed := func() *Tracker {
		tr := New("")
		begin(tr, 100)
		subagentJob(tr, 110, "ses_1", "running")
		subagentJob(tr, 111, "ses_2", "running")
		end(tr, 120, "succeeded")
		subagentJob(tr, 200, "ses_1", "completed")
		subagentJob(tr, 201, "ses_2", "failed")
		begin(tr, 210)
		return tr
	}
	agents := func(tr *Tracker) string {
		var all []string
		for _, a := range tr.Detail().Agents {
			all = append(all, fmt.Sprintf("%s %s %d-%d", a.Session, a.Status, a.Started, a.Ended))
		}
		return strings.Join(all, ", ")
	}

	tr := followed()
	tr.Recover(read(), nil)
	if got := agents(tr); got != "ses_1 succeeded 110-200, ses_2 failed 111-201" {
		t.Errorf("both have ended: %s", got)
	}
	end(tr, 400, "succeeded")
	if got := tr.Summary(Context{Status: "succeeded", Now: 400}); got.State != Done || got.Started != 100 {
		t.Errorf("after the end: %+v", got)
	}

	tr = followed()
	subagentJob(tr, 220, "ses_2", "running")
	tr.Recover(read("ses_2"), nil)
	if got := agents(tr); got != "ses_1 succeeded 110-200, ses_2 running 220-0" {
		t.Errorf("one works again: %s", got)
	}

	// The stream broke off before they ended, or this Daemon was not there.
	gap := New("")
	begin(gap, 100)
	subagentJob(gap, 110, "ses_1", "running")
	subagentJob(gap, 111, "ses_2", "running")
	late := New("")
	late.Restore(Saved{Started: 100, Latest: 210})
	for name, tr := range map[string]*Tracker{"after a gap": gap, "after a restart": late} {
		tr.Recover(read(), map[string]string{"ses_1": "interrupted", "ses_2": "idle", "ses_3": "failed"})
		// Nobody has told when, so there is no time they took.
		if got := agents(tr); got != "ses_1 interrupted 0-110, ses_2 succeeded 0-110" {
			t.Errorf("%s: %s", name, got)
		}
	}

	// A CLI that has no such list says nothing of agents that ended.
	tr = followed()
	events := read()
	tr.Recover(events[:len(events)-1], nil)
	if got := tr.Summary(Context{Status: "running", Now: 400}).Agents; got.Running != 2 {
		t.Errorf("without a list: %+v", got)
	}
}

// A run that began with what an agent of stopped work brought back is stopped
// as well. A history read names it as the latest, which it is not for the user.
func TestAHistoryReadAfterAStop(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	subagentJob(tr, 110, "ses_1", "running")
	end(tr, 120, "interrupted")
	subagentJob(tr, 200, "ses_1", "cancelled")
	tr.Skip(210)
	end(tr, 220, "interrupted")
	tr.Recover([]Event{
		{Type: "session.execution.snapshot", Data: map[string]any{"status": "interrupted", "started": 210.0, "ended": 220.0}, At: 220},
		{Type: "experimental.job.snapshot", Data: map[string]any{"ids": []any{}}, At: 300},
	}, nil)
	if got := tr.Summary(Context{Status: "interrupted", Now: 300}); got.State != Idle || got.Started != 100 || got.Ended != 220 || got.Agents != (Agents{Failed: 1}) {
		t.Errorf("the stopped work: %+v", got)
	}
	begin(tr, 400)
	if got := tr.Summary(Context{Status: "running", Now: 400}); got.Started != 400 || got.Agents != (Agents{}) {
		t.Errorf("the next prompt: %+v", got)
	}
}

func TestCompactionOutsideARun(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	end(tr, 200, "succeeded")
	apply(tr, 300, "session.compaction.started", map[string]any{"reason": "manual"})
	apply(tr, 310, "session.compaction.ended", map[string]any{"reason": "manual"})
	if got := tr.Summary(Context{Status: "idle", Now: 400}); got.State != Done || got.Phase != "" {
		t.Errorf("the finished run is hidden: %+v", got)
	}
}

func TestCompare(t *testing.T) {
	base := Summary{State: Working, Signal: 1, Phase: "tool", Tool: &Tool{Name: "shell"}, Plan: &Plan{Total: 2}}
	for _, c := range []struct {
		name string
		edit func(*Summary)
		want Change
	}{
		{"equal", func(s *Summary) { s.Tool = &Tool{Name: "shell"}; s.Recheck = 5 }, Same},
		{"signal", func(s *Summary) { s.Signal = 2 }, SignalOnly},
		{"tool", func(s *Summary) { s.Tool = nil; s.Phase = "model" }, Details},
		{"first tool target", func(s *Summary) { s.Calls = 1; s.Tool = &Tool{Name: "shell", Target: "pwd"} }, Now},
		{"later tool target", func(s *Summary) { s.Calls = 2; s.Tool = &Tool{Name: "shell", Target: "pwd"} }, Details},
		{"plan", func(s *Summary) { s.Plan = &Plan{Done: 1, Total: 2} }, Now},
		{"state", func(s *Summary) { s.State = Reply }, Now},
	} {
		next := base
		c.edit(&next)
		if got := Compare(base, next); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNotes(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	apply(tr, 110, "session.notice", map[string]any{"level": "info", "message": "hello"})
	if got := tr.Summary(Context{Status: "running", Now: 110}).Note; got != nil {
		t.Errorf("info = %+v", got)
	}
	apply(tr, 120, "session.notice", map[string]any{"level": "warning", "message": "disk\nis full"})
	if got := tr.Summary(Context{Status: "running", Now: 120}).Note; !reflect.DeepEqual(got, &Note{Level: "warning", Text: "disk is full", At: 120}) {
		t.Errorf("warning = %+v", got)
	}
	apply(tr, 130, "session.execution.failed", map[string]any{"error": map[string]any{"message": "Out of credit"}})
	if got := tr.Summary(Context{Status: "failed", Now: 130}); !reflect.DeepEqual(got.Note, &Note{Level: "error", Text: "Out of credit", At: 130}) || got.State != Failed {
		t.Errorf("failure = %+v %+v", got, got.Note)
	}
	begin(tr, 200)
	if got := tr.Summary(Context{Status: "running", Now: 200}).Note; got != nil {
		t.Errorf("the next run = %+v", got)
	}
	apply(tr, 210, "session.extension.updated", map[string]any{"key": "status:git", "text": "main"})
	if got := tr.Detail().Texts; !reflect.DeepEqual(got, []Text{{"status:git", "main"}}) {
		t.Errorf("texts = %+v", got)
	}
	apply(tr, 220, "session.extension.updated", map[string]any{"key": "status:git", "text": ""})
	if got := tr.Detail().Texts; len(got) != 0 {
		t.Errorf("cleared texts = %+v", got)
	}
}

func TestSignal(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	for i, typ := range []string{"session.text.delta", "session.reasoning.delta", "session.tool.progress", "session.step.ended"} {
		at := int64(200 + i)
		apply(tr, at, typ, map[string]any{"assistantMessageID": "m1", "delta": "x"})
		if got := tr.Summary(Context{Status: "running", Now: at}).Signal; got != at {
			t.Errorf("%s: signal = %d", typ, got)
		}
	}
	// What the user or the list does is no sign of the agent.
	for _, typ := range []string{"session.inbox.enqueued", "session.renamed", "session.updated", "session.model.selected"} {
		if tr.Apply(typ, map[string]any{}, 900) {
			t.Errorf("%s changed the progress", typ)
		}
	}
	if got := tr.Summary(Context{Status: "running", Now: 900}).Signal; got != 203 {
		t.Errorf("signal = %d", got)
	}
	tr.Heard(950)
	if got := tr.Summary(Context{Status: "running", Now: 950}).Signal; got != 950 {
		t.Errorf("command output: signal = %d", got)
	}
}

// Text deltas arrive many times a second: they say nothing new after the first.
func TestApplyReportsChanges(t *testing.T) {
	tr := New("")
	delta := map[string]any{"assistantMessageID": "m1", "delta": "x"}
	if !tr.Apply("session.execution.started", nil, 100) || !tr.Apply("session.text.delta", delta, 110) {
		t.Error("a new phase is a change")
	}
	if tr.Apply("session.text.delta", delta, 120) {
		t.Error("another delta is no change")
	}
}

func TestRecover(t *testing.T) {
	tr := New("/w")
	apply(tr, 50, "session.plan.updated", map[string]any{"entries": []any{map[string]any{"content": "A", "status": "in_progress"}}})
	tr.Observe("busy", 100)
	event := func(at int64, typ string, data map[string]any) Event { return Event{Type: typ, Data: data, At: at} }
	tr.Recover([]Event{
		event(1000, "session.execution.snapshot", map[string]any{"status": "running", "started": 1000.0, "ended": 0.0}),
		event(400, "session.step.started", map[string]any{"assistantMessageID": "m0"}),
		event(410, "session.tool.called", map[string]any{"assistantMessageID": "m0", "id": "c0", "name": "edit", "input": map[string]any{"path": "/w/old.go"}}),
		event(420, "session.tool.success", map[string]any{"assistantMessageID": "m0", "id": "c0", "name": "edit"}),
		event(1010, "session.step.started", map[string]any{"assistantMessageID": "m1"}),
		event(1020, "session.tool.called", map[string]any{"assistantMessageID": "m1", "id": "c1", "name": "edit", "input": map[string]any{"path": "/w/new.go"}}),
		event(1030, "session.tool.success", map[string]any{"assistantMessageID": "m1", "id": "c1", "name": "edit"}),
		event(1040, "session.step.started", map[string]any{"assistantMessageID": "m2"}),
		event(1050, "session.tool.called", map[string]any{"assistantMessageID": "m2", "id": "c2", "name": "shell", "input": map[string]any{"command": "make"}}),
	}, nil)
	got := tr.Summary(Context{Status: "busy", Now: 1100})
	if got.State != Working || got.Started != 1000 || got.Calls != 2 || got.Files != 1 || !reflect.DeepEqual(got.Tool, &Tool{Name: "shell", Kind: "shell", Target: "make", Started: 1050}) {
		t.Errorf("recovered = %+v %+v", got, got.Tool)
	}
	if got.Plan == nil || got.Plan.Current != "A" {
		t.Errorf("the plan only the stream told is lost: %+v", got.Plan)
	}
	// A history read says how a run ended that ended out of sight.
	tr.Recover([]Event{event(2000, "session.execution.snapshot", map[string]any{"status": "failed", "started": 1000.0, "ended": 2000.0})}, nil)
	if got := tr.Summary(Context{Status: "idle", Now: 2100}); got.State != Failed || got.Ended != 2000 || got.Started != 1000 || got.Tool != nil {
		t.Errorf("ended = %+v", got)
	}
}

func TestSaved(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	apply(tr, 110, "session.plan.updated", map[string]any{"entries": []any{map[string]any{"content": "A", "status": "completed"}, map[string]any{"content": "B", "status": "pending"}}})
	end(tr, 200, "succeeded")
	raw, err := json.Marshal(tr.Save())
	if err != nil {
		t.Fatal(err)
	}
	var saved Saved
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	next := New("")
	next.Restore(saved)
	a, b := tr.Summary(Context{Status: "idle", Now: 300}), next.Summary(Context{Status: "idle", Now: 300})
	if a.State != Done || b.State != a.State || b.Started != 100 || b.Ended != 200 || !reflect.DeepEqual(a.Plan, b.Plan) {
		t.Errorf("restored %+v, saved %+v", b, a)
	}
	// A run the Daemon did not see end is still open.
	begin(tr, 400)
	next = New("")
	next.Restore(tr.Save())
	next.Observe("idle", 900)
	if got := next.Summary(Context{Status: "idle", Now: 1000}); got.State != Done || got.Ended != 900 {
		t.Errorf("ended while the Daemon was down: %+v", got)
	}
	// So is the limit a run failed at, until the next one begins.
	apply(tr, 1000, "session.execution.failed", map[string]any{"error": map[string]any{"message": "used up", "resumeAt": float64(9000)}})
	next = New("")
	next.Restore(tr.Save())
	if got := next.Summary(Context{Status: "failed", Now: 1050}); got.State != Failed || got.Limit != 9000 {
		t.Errorf("stopped by a limit: %+v", got)
	}
	if got := next.Summary(Context{Status: "failed", Now: 1050, Seen: 1040, Resume: 9500}); got.State != Waiting || got.Since != 1000 || *got.Wait != (Wait{Kind: "limit", Until: 9500}) {
		t.Errorf("goes on after the limit: %+v", got)
	}
	begin(next, 1060)
	if got := next.Summary(Context{Status: "running", Now: 1070, Resume: 9500}); got.State != Working || got.Limit != 0 || next.Limit() != 0 {
		t.Errorf("went on: %+v", got)
	}
	// Compacting on request is no result, for the next Daemon as well.
	begin(tr, 1100)
	apply(tr, 1110, "session.compaction.started", map[string]any{"reason": "manual"})
	end(tr, 1200, "succeeded")
	next = New("")
	next.Restore(tr.Save())
	if got := next.Summary(Context{Status: "idle", Now: 1300}); got.State != Idle || !got.Chore {
		t.Errorf("only compacted: %+v", got)
	}
}

func TestLimits(t *testing.T) {
	tr := New("")
	begin(tr, 100)
	long := strings.Repeat("가", 5000)
	entries := []any{}
	for range 5000 {
		entries = append(entries, map[string]any{"content": long, "status": "pending"})
	}
	apply(tr, 110, "session.plan.updated", map[string]any{"entries": entries})
	for i := range 5000 {
		id := string(rune(0x4e00 + i))
		use(tr, 120, "m1", id, long, map[string]any{"command": long, "path": id})
		apply(tr, 121, "session.extension.updated", map[string]any{"key": id, "text": long})
		apply(tr, 122, "experimental.job.updated", map[string]any{"info": map[string]any{"kind": "shell", "id": id, "status": "running", "title": long}})
		apply(tr, 123, "session.subagent.updated", map[string]any{"id": id, "agents": []any{map[string]any{"id": id, "name": long, "task": long, "status": "running"}}})
	}
	summary, err := json.Marshal(tr.Summary(Context{Status: "running", Now: 200, Asks: []Ask{{Text: long}}}))
	if err != nil || len(summary) > 4<<10 {
		t.Errorf("summary holds %d bytes, %v", len(summary), err)
	}
	detail, err := json.Marshal(tr.Detail())
	if err != nil || len(detail) > 256<<10 {
		t.Errorf("detail holds %d bytes, %v", len(detail), err)
	}
}

// A list can report the end while the terminal stream event is still
// queued. The timestamp of that event can be much earlier than receipt.
func TestDelayedTerminalEventPreservesSeenAndRestart(t *testing.T) {
	tr := New("")
	begin(tr, 1494)
	tr.Observe("succeeded", 1865)
	before := tr.Summary(Context{Status: "idle", Now: 1900})
	tr.Apply("session.execution.succeeded", nil, 1741)
	after := New("")
	after.Restore(tr.Save())
	for _, tracker := range []*Tracker{tr, after} {
		older := tracker.Summary(Context{Status: "idle", Now: 2200, Seen: before.Ended - 1})
		if older.State != Done || older.Ended != before.Ended || older.Started != before.Started || older.Outcome != before.Outcome {
			t.Errorf("stale seen marker changed the result: before %+v, now %+v", before, older)
		}
		if got := tracker.Summary(Context{Status: "idle", Now: 2200, Seen: before.Ended}); got.State != Idle {
			t.Errorf("seen result is news again: %+v", got)
		}
		begin(tracker, 2220)
		tracker.Apply("session.execution.succeeded", nil, 2230)
		if got := tracker.Summary(Context{Status: "idle", Now: 2240, Seen: before.Ended}); got.Ended != 2230 || got.State != Done {
			t.Errorf("lost a new run: %+v", got)
		}
	}
}
