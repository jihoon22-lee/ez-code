package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	"unicode/utf8"
)

// The fixtures are sanitized events from the pinned OpenCode serve binaries
// (scripts/native-features-test.py records what the real processes do).
type nativeFixture struct {
	Version  string           `json:"version"`
	Sections map[string][]obj `json:"sections"`
}

func loadNativeFixture(t *testing.T, version string) nativeFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "native-features-v"+version+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f nativeFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Version != version || len(f.Sections) == 0 {
		t.Fatalf("fixture %s: %+v", version, f.Version)
	}
	return f
}

func fixtureSession(t *testing.T, events []obj) string {
	t.Helper()
	for _, e := range events {
		if id := str(object(e["data"])["sessionID"]); id != "" {
			return id
		}
	}
	t.Fatal("no session in the fixture section")
	return ""
}

type featureHarness struct {
	s   *State
	p   *Provider
	key string
}

func newFeatureHarness(t *testing.T, version, native string, address string, client *http.Client) *featureHarness {
	t.Helper()
	s := newState()
	p := &Provider{Config: Config{ID: "v2", Name: "OpenCode", Protocol: "v2", Version: version, Management: "managed"}, epoch: "ep1",
		manageSessions: true, upstream: true, projectID: "project", workspaceID: "workspace", workspace: "/fixture/probe-provider-v2",
		address: address, client: client, exited: make(chan struct{}), jobSupport: new(atomic.Int32)}
	s.providers[p.ID] = p
	s.health[p.ID] = Health{Process: true, API: true, Stream: true}
	s.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
	s.projects[p.projectID] = Project{ID: p.projectID, Name: "project", Workspaces: []Workspace{{ID: p.workspaceID, Directory: p.workspace}}}
	s.save(p, obj{"id": native, "title": "작업"}, "idle", nil)
	// Registered after fastShellFollow's restore, so it runs first: no
	// follow still reads the test's timings when they are put back.
	t.Cleanup(func() {
		s.mu.Lock()
		for _, f := range s.shellFollows {
			s.forgetShellFollow(f)
		}
		s.mu.Unlock()
		s.background.Wait()
	})
	return &featureHarness{s: s, p: p, key: p.ID + "~" + native}
}

func (h *featureHarness) replay(events []obj, until func(obj) bool) []obj {
	for i, e := range events {
		h.s.nativeEvent(context.Background(), h.p, e)
		if until != nil && until(e) {
			return events[i+1:]
		}
	}
	return nil
}

func (h *featureHarness) row() Session {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.sessions[h.key]
}

// events returns the emitted events of a kind after seq.
func (h *featureHarness) events(kind string, after uint64) []json.RawMessage {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	var out []json.RawMessage
	for _, e := range h.s.history {
		if e.Kind == kind && e.Seq > after {
			out = append(out, e.Data)
		}
	}
	return out
}

func (h *featureHarness) seq() uint64 {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.revision
}

func isType(typ string) func(obj) bool {
	return func(e obj) bool { return e["type"] == typ }
}

func TestNativeFixturesShowTheRetryUntilTheAttemptRuns(t *testing.T) {
	for _, version := range pinnedVersions() {
		t.Run(version, func(t *testing.T) {
			f := loadNativeFixture(t, version)
			events := f.Sections["retry"]
			h := newFeatureHarness(t, version, fixtureSession(t, events), "", nil)
			before := h.seq()
			rest := h.replay(events, isType("session.retry.scheduled"))
			got := h.row().Retry
			if got.Attempt != 2 || got.At < 1_800_000_000_000 || got.Status != 429 || got.Kind != "provider.rate-limit" || got.Message != "Probe rate limited" {
				t.Fatalf("retry = %+v", got)
			}
			announced := false
			for _, raw := range h.events("session", before) {
				if strings.Contains(string(raw), `"retry":{"attempt":2`) {
					announced = true
				}
			}
			if !announced {
				t.Fatal("the retry was not announced")
			}
			h.replay(rest[:1], nil) // the attempt starts
			if got := h.row().Retry; got != (SessionRetry{}) {
				t.Fatalf("retry after the attempt started = %+v", got)
			}
			raw, _ := json.Marshal(h.row())
			if strings.Contains(string(raw), `"retry"`) || strings.Contains(string(raw), `"compaction"`) {
				t.Fatalf("empty activity is not omitted: %s", raw)
			}
			h.replay(rest[1:], nil)
			if row := h.row(); row.Retry != (SessionRetry{}) || row.Status != "succeeded" {
				t.Fatalf("after the run = %+v", row)
			}
		})
	}
}

// 2.5.1 declares session.tool.durable; no pinned binary sent it in any run
// recorded so far, so the event here is written from the schema. It is one
// of the session events ez-code has no name for: the pane is told to read
// that message again, and nothing of the event's content is passed on.
func TestADurableToolEventOnlyAsksForTheMessageAgain(t *testing.T) {
	h := newFeatureHarness(t, "2.5.1", "ses_fixture0001", "", nil)
	before, row := h.seq(), h.row()
	h.replay([]obj{{
		"id": "evt_fixture0001", "created": float64(1_800_000_000_000), "type": "session.tool.durable",
		"durable": obj{"aggregateID": "ses_fixture0001", "seq": float64(7), "version": float64(1)},
		"data": obj{"sessionID": "ses_fixture0001", "assistantMessageID": "msg_fixture0001", "id": "call_fixture0001",
			"data": obj{"marker": "durable-payload"}},
	}}, nil)
	if got := h.row(); !reflect.DeepEqual(got, row) {
		t.Fatalf("the session row changed: %+v", got)
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	var emitted []string
	for _, e := range h.s.history {
		if e.Seq > before {
			emitted = append(emitted, e.Kind+" "+string(e.Data))
		}
	}
	if want := []string{`detail {"key":"v2~ses_fixture0001","messageID":"msg_fixture0001","providerEpoch":"ep1"}`}; !reflect.DeepEqual(emitted, want) {
		t.Fatalf("emitted %q, want %q", emitted, want)
	}
}

func TestNativeFixturesShowACompactionAndItsOutcome(t *testing.T) {
	for _, version := range pinnedVersions() {
		for _, tc := range []struct{ section, state, message string }{
			{"compactEnded", "ended", ""},
			{"compactFailed", "failed", "Compaction summary did not match the required template"},
		} {
			t.Run(version+"/"+tc.section, func(t *testing.T) {
				f := loadNativeFixture(t, version)
				events := f.Sections[tc.section]
				h := newFeatureHarness(t, version, fixtureSession(t, events), "", nil)
				inbox := make(chan pushMessage, 8)
				h.s.mu.Lock()
				h.s.push = &pushService{inbox: inbox, now: time.Now}
				h.s.mu.Unlock()
				rest := h.replay(events, isType("session.compaction.started"))
				c := h.row().Compaction
				if c.State != "running" || c.Reason != "manual" || c.Started < 1_800_000_000_000 {
					t.Fatalf("started = %+v", c)
				}
				rest = h.replay(rest, isType("session.compaction."+tc.state))
				c = h.row().Compaction
				if c.State != tc.state || c.Reason != "manual" || c.Ended < c.Started || c.Message != tc.message {
					t.Fatalf("%s = %+v", tc.state, c)
				}
				h.replay(rest, nil)
				if got := h.row(); got.Compaction.State != tc.state || got.Status != "succeeded" {
					t.Fatalf("after its run = %+v", got)
				}
				// A compaction the user asked for is not a finished task.
				select {
				case m := <-inbox:
					t.Fatalf("pushed %+v", m)
				default:
				}
				// The next run starts: the outcome has been seen.
				h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.started", "data": obj{"sessionID": h.row().Native}})
				if got := h.row().Compaction; got != (SessionCompaction{}) {
					t.Fatalf("after the next run started = %+v", got)
				}
			})
		}
	}
}

func TestAnAutomaticCompactionKeepsTheRunsNotification(t *testing.T) {
	h := newFeatureHarness(t, "2.4.3", "ses_1", "", nil)
	inbox := make(chan pushMessage, 8)
	h.s.mu.Lock()
	h.s.push = &pushService{inbox: inbox, now: time.Now}
	h.s.mu.Unlock()
	for _, typ := range []string{"session.execution.started", "session.compaction.started", "session.compaction.ended", "session.execution.succeeded"} {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": typ, "data": obj{"sessionID": "ses_1", "reason": "auto"}})
	}
	select {
	case m := <-inbox:
		if m.Kind != "completed" {
			t.Fatalf("pushed %+v", m)
		}
	default:
		t.Fatal("the run with an automatic compaction was not announced")
	}
}

func TestACompactionWhoseEndWasNotSeenIsDropped(t *testing.T) {
	h := newFeatureHarness(t, "2.4.3", "ses_1", "", nil)
	for _, typ := range []string{"session.execution.started", "session.compaction.started"} {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": typ, "data": obj{"sessionID": "ses_1", "reason": "manual"}})
	}
	// A REST read sees the session settled.
	h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "idle", nil)
	if got := h.row().Compaction; got != (SessionCompaction{}) {
		t.Fatalf("after a settled read = %+v", got)
	}
	// The run's end arrives without the compaction's.
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}})
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.compaction.started", "data": obj{"sessionID": "ses_1", "reason": "manual"}})
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.interrupted", "data": obj{"sessionID": "ses_1"}})
	if got := h.row().Compaction; got != (SessionCompaction{}) {
		t.Fatalf("after its run ended = %+v", got)
	}
	// A read during a run keeps what the stream showed.
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}})
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.retry.scheduled", "data": obj{"sessionID": "ses_1", "attempt": 2.0, "at": 5.0}})
	h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "busy", nil)
	if got := h.row().Retry; got.Attempt != 2 {
		t.Fatalf("a read during the run dropped the retry: %+v", got)
	}
	h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "idle", nil)
	if got := h.row().Retry; got != (SessionRetry{}) {
		t.Fatalf("a settled read kept the retry: %+v", got)
	}
}

func TestStreamedActivityIsNotStoredInTheProviderCache(t *testing.T) {
	s := newState()
	registry, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	s.registry = registry
	project := projects[0]
	s.projects[project.ID] = project
	p := inactiveProvider(Config{ID: "example", Profile: t.TempDir()})
	c := &providerControl{config: p.Config, lastSeen: 12345}
	s.controls = map[string]*providerControl{p.ID: c}
	s.providers[p.ID] = p
	row := Session{Native: "one", Key: "example~one", Provider: p.ID, Project: project.ID, Workspace: project.Workspaces[0].ID, Status: "running",
		Retry: SessionRetry{Attempt: 2, At: 1}, Compaction: SessionCompaction{State: "running", Reason: "manual", Started: 1}}
	s.sessions[row.Key] = row
	if err = s.setStopped(p.Config, true); err != nil {
		t.Fatal(err)
	}
	if err = s.persistProvider(p.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := s.sessions[row.Key]; got.Retry != row.Retry || got.Compaction != row.Compaction {
		t.Fatalf("persisting changed the live row: %+v", got)
	}
	clear(s.sessions)
	if _, err := s.restoreProvider(p, &providerControl{}); err != nil {
		t.Fatal(err)
	}
	got := s.sessions[row.Key]
	if got.Native != "one" || got.Retry != (SessionRetry{}) || got.Compaction != (SessionCompaction{}) {
		t.Fatalf("restored %+v", got)
	}
}

func TestNativeFixturesAnnounceMCPChanges(t *testing.T) {
	for _, version := range pinnedVersions() {
		t.Run(version, func(t *testing.T) {
			f := loadNativeFixture(t, version)
			h := newFeatureHarness(t, version, "ses_1", "", nil)
			before := h.seq()
			h.replay(f.Sections["mcp"], nil)
			got := h.events("mcp", before)
			// Every MCP change the capture holds is announced; how many a
			// server makes while it connects differs between recordings.
			want := len(f.Sections["mcp"])
			if want < 2 || len(got) != want {
				t.Fatalf("mcp events = %d", len(got))
			}
			for _, raw := range got {
				if string(raw) != `{"provider":"v2","server":"probe"}` {
					t.Fatalf("mcp event = %s", raw)
				}
			}
			// An event from an earlier process of the Provider says nothing.
			old := *h.p
			old.epoch = "ep0"
			h.s.nativeEvent(context.Background(), &old, f.Sections["mcp"][0])
			if n := len(h.events("mcp", before)); n != want {
				t.Fatalf("a stale event was announced (%d)", n)
			}
		})
	}
}

// fakeShells serves GET /api/shell, /api/shell/{id} and /api/shell/{id}/output.
type fakeShells struct {
	mu        sync.Mutex
	command   string
	status    string
	output    string
	session   string
	directory []string
	reads     int
	gone      bool
	// grows is printed before every read of the output: a command that
	// never stops printing.
	grows string
}

func (f *fakeShells) append(text string) {
	f.mu.Lock()
	f.output += text
	f.mu.Unlock()
}

func (f *fakeShells) handler(t *testing.T, shell string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.directory = append(f.directory, r.URL.Query().Get("location[directory]"))
		info := obj{"id": shell, "status": f.status, "command": f.command, "cwd": "/fixture", "shell": "/bin/sh", "file": "/fixture/x.out",
			"metadata": obj{"sessionID": f.session}, "time": obj{"started": 1.0}}
		switch r.URL.Path {
		case "/api/shell":
			writeJSON(w, obj{"location": obj{"directory": "/fixture"}, "data": []obj{info}})
		case "/api/shell/" + shell:
			if f.gone {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, obj{"location": obj{"directory": "/fixture"}, "data": info})
		case "/api/shell/" + shell + "/output":
			if f.gone {
				http.NotFound(w, r)
				return
			}
			f.reads++
			f.output += f.grows
			// Like Native: a byte offset, at most limit bytes, the total size.
			var cursor, limit int
			fmt.Sscan(r.URL.Query().Get("cursor"), &cursor)
			fmt.Sscan(r.URL.Query().Get("limit"), &limit)
			cursor = min(cursor, len(f.output))
			end := len(f.output)
			if limit > 0 {
				end = min(end, cursor+limit)
			}
			writeJSON(w, obj{"location": obj{"directory": "/fixture"}, "data": obj{"output": f.output[cursor:end], "cursor": end, "size": len(f.output), "truncated": false}})
		default:
			t.Errorf("unexpected native request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
}

func featureWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fastShellFollow(t *testing.T) {
	every, limit := shellFollowEvery, shellFollowLimit
	shellFollowEvery = 5 * time.Millisecond
	t.Cleanup(func() { shellFollowEvery, shellFollowLimit = every, limit })
}

func toolUpdates(t *testing.T, h *featureHarness, after uint64) []LiveToolUpdateForTest {
	t.Helper()
	var out []LiveToolUpdateForTest
	for _, raw := range h.events("tool-update", after) {
		var u LiveToolUpdateForTest
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

type LiveToolUpdateForTest struct {
	Key, MessageID, Call, Name, Status, Summary, Output, Error string
}

func (h *featureHarness) follows() int {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return len(h.s.shellFollows)
}

// reading counts the follows still reading their shell.
func (h *featureHarness) reading() int {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	n := 0
	for _, f := range h.s.shellFollows {
		if !f.closed {
			n++
		}
	}
	return n
}

func TestNativeFixturesStreamARunningShellToolsOutput(t *testing.T) {
	for _, version := range pinnedVersions() {
		t.Run(version, func(t *testing.T) {
			fastShellFollow(t)
			f := loadNativeFixture(t, version)
			events := f.Sections["progress"]
			var progress obj
			for _, e := range events {
				if e["type"] == "session.tool.progress" {
					progress = e
				}
			}
			shell := str(object(object(progress["data"])["metadata"])["shellID"])
			call := str(object(progress["data"])["id"])
			fake := &fakeShells{command: "for i in 1 2 3; do echo probe-$i; sleep 1; done", status: "running"}
			native := httptest.NewServer(fake.handler(t, shell))
			defer native.Close()
			h := newFeatureHarness(t, version, fixtureSession(t, events), native.URL, native.Client())
			before := h.seq()
			rest := h.replay(events, isType("session.tool.progress"))
			fake.append("probe-1\n")
			featureWait(t, "the first output", func() bool { return len(toolUpdates(t, h, before)) >= 1 })
			fake.append("probe-2\n")
			featureWait(t, "the second output", func() bool {
				u := toolUpdates(t, h, before)
				return u[len(u)-1].Output == "probe-1\nprobe-2\n"
			})
			// A page opened now has it at once, not with the next line printed.
			read := []historyMessage{{Parts: []conversationPart{{Call: "other", Status: "running"}, {Call: call, Status: "running"}, {Call: call, Status: "completed", Output: "all"}}}}
			h.s.shellOutputSoFar(h.key, read)
			h.s.shellOutputSoFar("another~session", read)
			if parts := read[0].Parts; parts[0].Output != "" || parts[1].Output != "probe-1\nprobe-2\n" || parts[2].Output != "all" {
				t.Errorf("a conversation read now shows %+v", parts)
			}
			for _, u := range toolUpdates(t, h, before) {
				if u.Key != h.key || u.Call != call || u.Name != "shell" || u.Status != "running" || u.Summary != fake.command || u.MessageID == "" {
					t.Fatalf("update = %+v", u)
				}
			}
			want := str(object(progress["location"])["directory"])
			fake.mu.Lock()
			for _, dir := range fake.directory {
				if want == "" || dir != want {
					t.Errorf("read the shell in %q, want %q", dir, want)
				}
			}
			fake.mu.Unlock()
			// The call ends: one final update with its result, then nothing.
			h.replay(rest, nil)
			updates := toolUpdates(t, h, before)
			final := updates[len(updates)-1]
			if final.Status != "completed" || !strings.Contains(final.Output, "probe-6") || final.Call != call {
				t.Fatalf("final update = %+v", final)
			}
			featureWait(t, "the follow to end", func() bool { return h.follows() == 0 })
			fake.append("late\n")
			time.Sleep(30 * time.Millisecond)
			if after := toolUpdates(t, h, before); len(after) != len(updates) {
				t.Fatalf("updates after the call ended: %+v", after[len(updates):])
			}
		})
	}
}

// The toolFailed sections hold the toolfail turn of
// scripts/native-features-test.py: a read of a file that is not there, a
// shell command that exits with 3 (a success in Native) and a read whose
// arguments the tool refuses. A failed call's result names neither its tool
// nor its input, only its start does, and its error is an object.
func TestNativeFixturesShowAFailedToolCallWithItsNameAndError(t *testing.T) {
	for _, version := range pinnedVersions() {
		t.Run(version, func(t *testing.T) {
			fastShellFollow(t)
			events := loadNativeFixture(t, version).Sections["toolFailed"]
			names := map[string]string{}
			var failed []obj
			var shell, command string
			for _, e := range events {
				data := object(e["data"])
				switch e["type"] {
				case "session.tool.input.started":
					names[str(data["id"])] = str(data["name"])
				case "session.tool.called":
					if c := str(object(data["input"])["command"]); c != "" {
						command = c
					}
				case "session.tool.progress":
					shell = str(object(data["metadata"])["shellID"])
				case "session.tool.failed":
					if data["name"] != nil || data["input"] != nil || str(object(data["error"])["message"]) == "" {
						t.Fatalf("the fixture's failed call is not the shape this test is about: %v", data)
					}
					failed = append(failed, data)
				}
			}
			if len(failed) != 2 || shell == "" || command == "" {
				t.Fatalf("fixture: %d failed calls, shell %q running %q", len(failed), shell, command)
			}
			fake := &fakeShells{command: command, status: "exited", output: "toolfail-before\n"}
			native := httptest.NewServer(fake.handler(t, shell))
			defer native.Close()
			h := newFeatureHarness(t, version, fixtureSession(t, events), native.URL, native.Client())
			before := h.seq()
			h.replay(events, nil)
			featureWait(t, "the shell's follow to end", func() bool { return h.follows() == 0 })
			updates := toolUpdates(t, h, before)
			h.s.mu.Lock()
			steps := map[string]ExecutionItem{}
			for _, item := range h.s.executions[h.key].tracker.items() {
				if item.Kind == "tool" {
					steps[item.Part] = item
				}
			}
			h.s.mu.Unlock()
			for _, data := range failed {
				call := str(data["id"])
				want := LiveToolUpdateForTest{Key: h.key, MessageID: str(data["assistantMessageID"]), Call: call, Name: names[call], Status: "error",
					Error: clippedText(str(object(data["error"])["message"]), 1024)}
				var shown []LiveToolUpdateForTest
				for _, u := range updates {
					if u.Call == call {
						shown = append(shown, u)
					}
				}
				if want.Name == "" || len(shown) != 1 || shown[0] != want {
					t.Errorf("call %s: updates %+v, want only %+v", call, shown, want)
				}
				if step := steps[call]; step.Status != "failed" || step.Title != names[call] {
					t.Errorf("call %s: step %+v, want failed %q", call, step, names[call])
				}
			}
			for _, u := range updates {
				if u.Status == "error" && !slices.ContainsFunc(failed, func(data obj) bool { return str(data["id"]) == u.Call }) {
					t.Errorf("an error shown for a call Native did not fail: %+v", u)
				}
			}
		})
	}
}

func TestNativeFixturesMoveABlockingShellToTheBackground(t *testing.T) {
	for _, version := range pinnedVersions() {
		t.Run(version, func(t *testing.T) {
			fastShellFollow(t)
			f := loadNativeFixture(t, version)
			events := f.Sections["background"]
			var shell string
			for _, e := range events {
				if e["type"] == "session.tool.progress" {
					shell = str(object(object(e["data"])["metadata"])["shellID"])
				}
			}
			fake := &fakeShells{command: "sleep 45; echo bg-done", status: "running"}
			native := httptest.NewServer(fake.handler(t, shell))
			defer native.Close()
			h := newFeatureHarness(t, version, fixtureSession(t, events), native.URL, native.Client())
			before := h.seq()
			rest := h.replay(events, isType("session.tool.progress"))
			featureWait(t, "the follow", func() bool { fake.mu.Lock(); defer fake.mu.Unlock(); return fake.reads > 0 })
			// A silent command still shows as running, with its command.
			featureWait(t, "the running update", func() bool { return len(toolUpdates(t, h, before)) == 1 })
			if u := toolUpdates(t, h, before)[0]; u.Status != "running" || u.Output != "" || u.Summary != fake.command || u.Name != "shell" {
				t.Fatalf("running update = %+v", u)
			}
			rest = h.replay(rest, isType("session.tool.success"))
			updates := toolUpdates(t, h, before)
			if len(updates) != 2 || updates[1].Status != "completed" || !strings.Contains(updates[1].Output, "Command moved to the background") || updates[1].Name != "shell" {
				t.Fatalf("updates = %+v", updates)
			}
			featureWait(t, "the follow to end", func() bool { return h.follows() == 0 })
			h.replay(rest, nil)
			if row := h.row(); row.Status != "succeeded" {
				t.Fatalf("after the background result = %+v", row)
			}
		})
	}
}

// unverifiedFeatureCases are Providers whose Native version was not observed
// with the v0.8.0 features: another version, or not the official build.
var unverifiedFeatureCases = []struct {
	name    string
	version string
	build   func(*Provider)
}{
	{"2.5.0", "2.5.0", func(*Provider) {}},
	{"2.4.3 not the official build", "2.4.3", func(p *Provider) { p.upstream = false }},
}

func TestUnverifiedNativeShowsNoRetryOrCompaction(t *testing.T) {
	for _, version := range pinnedVersions() {
		for _, tc := range unverifiedFeatureCases {
			for _, section := range []string{"retry", "compactEnded", "compactFailed"} {
				t.Run(version+"/"+tc.name+"/"+section, func(t *testing.T) {
					events := loadNativeFixture(t, version).Sections[section]
					h := newFeatureHarness(t, tc.version, fixtureSession(t, events), "", nil)
					tc.build(h.p)
					h.replay(events, nil)
					row := h.row()
					if row.Retry != (SessionRetry{}) || row.Compaction != (SessionCompaction{}) {
						t.Fatalf("activity = %+v %+v", row.Retry, row.Compaction)
					}
					if row.Status != "succeeded" {
						t.Fatalf("ordinary events were not applied: %q", row.Status)
					}
				})
			}
		}
	}
}

func TestUnverifiedNativeDoesNotFollowAShellTool(t *testing.T) {
	for _, version := range pinnedVersions() {
		for _, tc := range unverifiedFeatureCases {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				fastShellFollow(t)
				events := loadNativeFixture(t, version).Sections["progress"]
				var shell string
				for _, e := range events {
					if e["type"] == "session.tool.progress" {
						shell = str(object(object(e["data"])["metadata"])["shellID"])
					}
				}
				fake := &fakeShells{command: "sleep 45", status: "running"}
				native := httptest.NewServer(fake.handler(t, shell))
				defer native.Close()
				h := newFeatureHarness(t, tc.version, fixtureSession(t, events), native.URL, native.Client())
				tc.build(h.p)
				before := h.seq()
				h.replay(events, nil)
				// A follow would read at its first tick.
				time.Sleep(5 * shellFollowEvery)
				fake.mu.Lock()
				reads := fake.reads
				fake.mu.Unlock()
				if reads != 0 || h.follows() != 0 {
					t.Fatalf("a shell was followed (reads %d, follows %d)", reads, h.follows())
				}
				if updates := toolUpdates(t, h, before); len(updates) != 0 {
					t.Fatalf("tool updates = %+v", updates)
				}
			})
		}
	}
}

func TestUnverifiedNativeAnnouncesNoMCPChange(t *testing.T) {
	for _, version := range pinnedVersions() {
		for _, tc := range unverifiedFeatureCases {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				f := loadNativeFixture(t, version)
				h := newFeatureHarness(t, tc.version, "ses_1", "", nil)
				tc.build(h.p)
				before := h.seq()
				h.replay(f.Sections["mcp"], nil)
				if n := len(h.events("mcp", before)); n != 0 {
					t.Fatalf("mcp events = %d", n)
				}
			})
		}
	}
}

func TestShellFollowsEnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(h *featureHarness, fake *fakeShells)
	}{
		{"run ended", func(h *featureHarness, _ *fakeShells) {
			h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.interrupted", "data": obj{"sessionID": "ses_1"}})
		}},
		{"shell exited", func(h *featureHarness, _ *fakeShells) {
			h.s.nativeEvent(context.Background(), h.p, obj{"type": "shell.exited", "data": obj{"id": "sh_1", "exit": 0.0, "status": "exited"}})
		}},
		{"stream lost", func(h *featureHarness, _ *fakeShells) {
			h.s.setHealth(h.p, func(health *Health) { health.Stream = false })
		}},
		{"shell gone", func(_ *featureHarness, fake *fakeShells) {
			fake.mu.Lock()
			fake.gone = true
			fake.mu.Unlock()
		}},
		{"settled read", func(h *featureHarness, _ *fakeShells) {
			h.s.save(h.p, obj{"id": "ses_1", "title": "작업"}, "idle", nil)
		}},
		{"time limit", func(_ *featureHarness, _ *fakeShells) {
			shellFollowLimit = 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastShellFollow(t)
			fake := &fakeShells{command: "make", status: "running"}
			native := httptest.NewServer(fake.handler(t, "sh_1"))
			defer native.Close()
			if tc.name == "time limit" {
				tc.end(nil, fake)
			}
			h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
			h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}})
			h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_1", "assistantMessageID": "msg_1", "metadata": obj{"shellID": "sh_1"}}})
			if tc.name != "time limit" {
				fake.append("one\n")
				featureWait(t, "output", func() bool { return len(h.events("tool-update", 0)) > 0 })
				tc.end(h, fake)
			}
			featureWait(t, "the follow to stop reading", func() bool { return h.reading() == 0 })
			n := len(h.events("tool-update", 0))
			fake.append("two\n")
			time.Sleep(30 * time.Millisecond)
			if got := len(h.events("tool-update", 0)); got != n {
				t.Fatalf("%d updates after the follow ended", got-n)
			}
			// The call's result still shows once, then the follow is gone.
			h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.success", "data": obj{"sessionID": "ses_1", "id": "call_1",
				"content": []any{obj{"type": "text", "text": "one\ntwo\n"}}}})
			if h.follows() != 0 {
				t.Fatal("the follow outlived its call")
			}
			final := len(h.events("tool-update", 0)) - n
			wantFinal := 0
			if tc.name == "shell exited" || tc.name == "shell gone" || tc.name == "time limit" {
				wantFinal = 1 // stopped reading, but its call was still on
			}
			if final != wantFinal {
				t.Fatalf("final updates = %d, want %d", final, wantFinal)
			}
		})
	}
}

func TestShellFollowsAreLimitedPerProvider(t *testing.T) {
	fastShellFollow(t)
	fake := &fakeShells{command: "make", status: "running"}
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Any shell: running, no output.
		id := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/shell/"), "/")[0]
		fake.handler(t, id).ServeHTTP(w, r)
	}))
	defer native.Close()
	h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
	for i := range shellFollowMax + 3 {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": fmt.Sprintf("call_%d", i), "metadata": obj{"shellID": fmt.Sprintf("sh_%d", i)}}})
	}
	if n := h.follows(); n != shellFollowMax {
		t.Fatalf("follows = %d, want %d", n, shellFollowMax)
	}
	// The same shell is followed once.
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_0", "metadata": obj{"shellID": "sh_0"}}})
	if n := h.follows(); n != shellFollowMax {
		t.Fatalf("follows = %d", n)
	}
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.failed", "data": obj{"sessionID": "ses_1"}})
	featureWait(t, "the follows to end", func() bool { return h.follows() == 0 })
}

func TestShellTailKeepsTheEndWithWholeCharacters(t *testing.T) {
	if got := shellTail("짧은 출력\n"); got != "짧은 출력\n" {
		t.Fatalf("short = %q", got)
	}
	var b strings.Builder
	for i := range 400 {
		fmt.Fprintf(&b, "줄 %03d 한국어 출력입니다\n", i)
	}
	got := shellTail(b.String())
	if n := utf8.RuneCountInString(got); n > shellTailRunes || n < shellTailRunes-256 {
		t.Fatalf("tail has %d characters", n)
	}
	if !utf8.ValidString(got) || !strings.HasPrefix(got, "줄 ") || !strings.HasSuffix(got, "줄 399 한국어 출력입니다\n") {
		t.Fatalf("tail = %q…%q", got[:40], got[len(got)-40:])
	}
	// A read that began inside a character.
	if got := shellTail("\x80\xbf끝"); got != "끝" {
		t.Fatalf("broken start = %q", got)
	}
}

func TestShellFollowSkipsToTheEndWhenFarBehind(t *testing.T) {
	fastShellFollow(t)
	// 30000 numbered lines (210 KB): more than three reads.
	var b strings.Builder
	for i := range 30000 {
		fmt.Fprintf(&b, "%06d\n", i)
	}
	fake := &fakeShells{command: "seq", status: "running", output: b.String()}
	native := httptest.NewServer(fake.handler(t, "sh_1"))
	defer native.Close()
	h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_1", "metadata": obj{"shellID": "sh_1"}}})
	fake.append("last line\n")
	featureWait(t, "the end of the output", func() bool {
		u := toolUpdates(t, h, 0)
		return len(u) > 0 && strings.HasSuffix(u[len(u)-1].Output, "last line\n")
	})
	for _, u := range toolUpdates(t, h, 0) {
		if utf8.RuneCountInString(u.Output) > shellTailRunes {
			t.Fatalf("update with %d characters", utf8.RuneCountInString(u.Output))
		}
		// The start and middle were skipped, not read and shown on the way.
		for _, line := range strings.Split(u.Output, "\n") {
			var n int
			if _, err := fmt.Sscanf(line, "%06d", &n); err == nil && len(line) == 6 && n < 28000 {
				t.Fatalf("an update showed line %d of 30000", n)
			}
		}
	}
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.failed", "data": obj{"sessionID": "ses_1"}})
	featureWait(t, "the follow to end", func() bool { return h.follows() == 0 })
}

func TestSessionControlCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name               string
		p                  Provider
		want               bool
		compactReason, bgR string
	}{
		{"2.2.5", Provider{Config: Config{Version: "2.2.5"}, manageSessions: true, upstream: true}, true, "", ""},
		{"2.4.3", Provider{Config: Config{Version: "2.4.3"}, manageSessions: true, upstream: true}, true, "", ""},
		{"2.5.1", Provider{Config: Config{Version: "2.5.1"}, manageSessions: true, upstream: true}, true, "", ""},
		{"other version", Provider{Config: Config{Version: "2.5.0"}, manageSessions: true, upstream: true}, false, "이 OpenCode 버전에서는 대화 압축 API가 확인되지 않았습니다.", "이 OpenCode 버전에서는 백그라운드 전환 API가 확인되지 않았습니다."},
		{"not the official build without schema", Provider{Config: Config{Version: "2.4.3"}, manageSessions: true}, false, "이 OpenCode 버전에서는 대화 압축 API가 확인되지 않았습니다.", "이 OpenCode 버전에서는 백그라운드 전환 API가 확인되지 않았습니다."},
		{"not ready", Provider{Config: Config{Version: "2.4.3"}, upstream: true}, false, "OpenCode V2 서버가 준비되면 활성화됩니다.", "OpenCode V2 서버가 준비되면 활성화됩니다."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.p
			p.jobSupport = new(atomic.Int32)
			p.catalog = new(atomic.Pointer[nativeCatalog])
			caps := p.nativeCapabilities()
			if caps.Compaction != tc.want || caps.Reasons["compaction"] != tc.compactReason {
				t.Fatalf("compaction = %v (%q), want %v (%q)", caps.Compaction, caps.Reasons["compaction"], tc.want, tc.compactReason)
			}
			if caps.BackgroundTools != tc.want || caps.Reasons["backgroundTools"] != tc.bgR {
				t.Fatalf("backgroundTools = %v (%q), want %v (%q)", caps.BackgroundTools, caps.Reasons["backgroundTools"], tc.want, tc.bgR)
			}
		})
	}
}

type nativeCall struct {
	method, path, body string
}

func sessionControlHarness(t *testing.T, version string, answer func(w http.ResponseWriter, r *http.Request)) (*featureHarness, *http.ServeMux, *[]nativeCall, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var calls []nativeCall
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, nativeCall{r.Method, r.URL.Path, string(body)})
		mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(native.Close)
	h := newFeatureHarness(t, version, "ses_1", native.URL, native.Client())
	mux := http.NewServeMux()
	h.s.sessionControlRoutes(context.Background(), mux, h.s.sessionLookup)
	return h, mux, &calls, &mu
}

// seen copies the Native calls so far. A check that fails while it holds the
// calls' lock would leave the fake Native waiting for it.
func seen(calls *[]nativeCall, mu *sync.Mutex) []nativeCall {
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(*calls)
}

func post(mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(http.MethodPost, path, nil)
	} else {
		r = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	}
	mux.ServeHTTP(w, r)
	return w
}

func TestCompactRoute(t *testing.T) {
	h, mux, calls, mu := sessionControlHarness(t, "2.4.3", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, obj{"data": obj{"id": "msg_compaction", "type": "compaction", "payload": obj{}, "delivery": "steer"}})
	})
	path := "/api/sessions/" + h.key + "/compact"
	if w := post(mux, "/api/sessions/v2~missing/compact", ""); w.Code != 404 {
		t.Fatal("unknown session", w.Code)
	}
	if w := post(mux, path, `{"epoch":"other"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "Provider 상태가 변경되었습니다.") {
		t.Fatal("stale epoch", w.Code, w.Body.String())
	}
	if w := post(mux, path, `{"generation":"other"}`); w.Code != 409 {
		t.Fatal("stale generation", w.Code)
	}
	h.s.mu.Lock()
	row := h.s.sessions[h.key]
	row.Status = "running"
	h.s.sessions[h.key] = row
	h.s.mu.Unlock()
	if w := post(mux, path, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "실행 중에는 대화를 압축할 수 없습니다.") {
		t.Fatal("running", w.Code, w.Body.String())
	}
	h.s.mu.Lock()
	row.Status, row.Compaction = "idle", SessionCompaction{State: "running", Reason: "manual"}
	h.s.sessions[h.key] = row
	h.s.mu.Unlock()
	if w := post(mux, path, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "이미 대화를 압축하고 있습니다.") {
		t.Fatal("compacting", w.Code, w.Body.String())
	}
	h.s.mu.Lock()
	row.Compaction = SessionCompaction{State: "ended"}
	h.s.sessions[h.key] = row
	h.s.mu.Unlock()
	if refused := seen(calls, mu); len(refused) != 0 {
		t.Fatalf("refused requests reached Native: %+v", refused)
	}
	w := post(mux, path, `{"epoch":"ep1","generation":"`+h.s.generation+`"}`)
	if w.Code != 202 || strings.TrimSpace(w.Body.String()) != `{"id":"msg_compaction"}` || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("compact", w.Code, w.Body.String(), w.Header())
	}
	if got := seen(calls, mu); len(got) != 1 || got[0] != (nativeCall{"POST", "/api/session/ses_1/compact", "{}"}) {
		t.Fatalf("native calls = %+v", got)
	}
}

func TestBackgroundRoute(t *testing.T) {
	h, mux, calls, mu := sessionControlHarness(t, "2.2.5", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	})
	path := "/api/sessions/" + h.key + "/background"
	if w := post(mux, path, ""); w.Code != 204 {
		t.Fatal("background", w.Code, w.Body.String())
	}
	if got := seen(calls, mu); len(got) != 1 || got[0] != (nativeCall{"POST", "/api/session/ses_1/background", ""}) {
		t.Fatalf("native calls = %+v", got)
	}
	if w := post(mux, path, `{"epoch":"other"}`); w.Code != 409 {
		t.Fatal("stale epoch", w.Code)
	}
}

func TestSessionControlsAreRefusedWhereUnverified(t *testing.T) {
	h, mux, calls, mu := sessionControlHarness(t, "2.5.0", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, tc := range []struct{ path, message string }{
		{"/compact", "이 Provider에서는 대화 압축을 쓸 수 없습니다."},
		{"/background", "이 Provider에서는 도구를 백그라운드로 옮길 수 없습니다."},
	} {
		if w := post(mux, "/api/sessions/"+h.key+tc.path, ""); w.Code != 409 || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	h.s.mu.Lock()
	h.s.controls[h.p.ID].lifecycle = "stopped"
	h.s.mu.Unlock()
	if w := post(mux, "/api/sessions/"+h.key+"/compact", ""); w.Code != 409 {
		t.Fatal("offline", w.Code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*calls) != 0 {
		t.Fatalf("refused requests reached Native: %+v", *calls)
	}
}

func TestSessionControlNativeErrorsPassThrough(t *testing.T) {
	h, mux, _, _ := sessionControlHarness(t, "2.4.3", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Session not found"}`, 404)
	})
	if w := post(mux, "/api/sessions/"+h.key+"/compact", ""); w.Code < 400 || w.Code == 202 {
		t.Fatal("native error", w.Code, w.Body.String())
	}
}

func TestRunningShellsAreActiveWork(t *testing.T) {
	for _, tc := range []struct {
		name, version, session, status string
		want                           []string
	}{
		{"session's background command", "2.4.3", "ses_1", "running", []string{"작업 · 명령 1개 실행 중"}},
		{"command of an unlisted session", "2.2.5", "ses_other", "running", []string{"ses_other · 명령 1개 실행 중"}},
		{"command without a session", "2.4.3", "", "running", []string{"sleep 45; echo bg-done · 명령 실행 중"}},
		{"finished command", "2.4.3", "ses_1", "exited", nil},
		{"unverified version", "2.5.0", "ses_1", "running", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeShells{command: "sleep 45; echo bg-done", status: tc.status, session: tc.session}
			shells := fake.handler(t, "sh_1")
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session/active":
					writeJSON(w, obj{"data": obj{}})
				case "/api/permission/request", "/api/form":
					writeJSON(w, obj{"data": []obj{}})
				case "/api/shell":
					if tc.version == "2.5.0" {
						t.Error("an unverified version was asked for its shells")
					}
					shells.ServeHTTP(w, r)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer native.Close()
			h := newFeatureHarness(t, tc.version, "ses_1", native.URL, native.Client())
			var got []string
			for _, item := range h.s.impact(context.Background(), h.p) {
				got = append(got, item.Title+" · "+item.Reason)
			}
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("impact = %q, want %q", got, tc.want)
			}
			// A running command is not a pending approval: reloading the
			// extensions does not ask about it.
			if held := attentionImpact(h.s.impact(context.Background(), h.p)); len(held) != 0 {
				t.Fatalf("a reload would ask about %+v", held)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			for _, dir := range fake.directory {
				if dir != h.p.workspace {
					t.Fatalf("shells listed in %q", dir)
				}
			}
		})
	}
}

func TestAnUnreadableShellListIsUnknownWork(t *testing.T) {
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/active":
			writeJSON(w, obj{"data": obj{}})
		case "/api/permission/request", "/api/form":
			writeJSON(w, obj{"data": []obj{}})
		default:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	}))
	defer native.Close()
	h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
	impacts := h.s.impact(context.Background(), h.p)
	if len(impacts) != 1 || impacts[0].Reason != "실행 상태 확인 불가" {
		t.Fatalf("impact = %+v", impacts)
	}
	if held := attentionImpact(impacts); len(held) != 1 {
		t.Fatalf("a reload would not ask about unknown work: %+v", held)
	}
}

func TestUnregisterWaitsForRunningCommands(t *testing.T) {
	for _, tc := range []struct {
		name, shells string // "running", "exited", "unavailable"
		session, cwd string // cwd relative to the workspace; "/elsewhere" outside it
		want         int
		message      string
	}{
		{"session's background command", "running", "native-id", "", http.StatusConflict, "Existing conversation (명령 1개 실행 중)"},
		{"command without a session", "running", "", ".", http.StatusConflict, "sleep 45; echo bg-done (명령 실행 중)"},
		{"command without a session in a subdirectory", "running", "", "src/app", http.StatusConflict, "sleep 45; echo bg-done (명령 실행 중)"},
		{"command of another folder", "running", "", "/elsewhere", http.StatusNoContent, ""},
		{"command of a session not listed here, elsewhere", "running", "ses_other", "/elsewhere", http.StatusNoContent, ""},
		{"shell list unavailable", "unavailable", "native-id", "", http.StatusConflict, "Isolated provider (실행 상태를 확인하지 못했습니다)"},
		{"finished command", "exited", "native-id", "", http.StatusNoContent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			directory := lifecycleDirectory(t, filepath.Join(root, "project"))
			reg, _, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
			if err != nil {
				t.Fatal(err)
			}
			defer reg.db.Close()
			project, err := reg.register("test-project", directory, "")
			if err != nil {
				t.Fatal(err)
			}
			nativeSession := obj{"id": "native-id", "title": "Existing conversation", "directory": directory, "location": obj{"directory": directory}}
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any = []obj{}
				switch r.URL.Path {
				case "/api/session":
					data = []obj{nativeSession}
				case "/api/session/native-id":
					data = nativeSession
				case "/api/session/active":
					data = obj{}
				case "/api/permission/request", "/api/form":
				case "/api/shell":
					if got := r.URL.Query().Get("location[directory]"); got != directory {
						t.Errorf("shells listed in %q", got)
					}
					if tc.shells == "unavailable" {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					cwd := filepath.Join(directory, tc.cwd)
					if tc.cwd == "/elsewhere" {
						cwd = filepath.Join(root, "elsewhere")
					}
					data = []obj{{"id": "sh_1", "status": tc.shells, "command": "sleep 45; echo bg-done", "cwd": cwd, "metadata": obj{"sessionID": tc.session}}}
				default:
					if r.Method != http.MethodGet {
						t.Errorf("unregister attempted native mutation %s %s", r.Method, r.URL.Path)
					}
					http.NotFound(w, r)
					return
				}
				writeJSON(w, obj{"data": data})
			}))
			defer native.Close()
			state := newState()
			state.registry = reg
			state.projects[project.ID] = project
			p := &Provider{Config: Config{ID: "v2", Name: "Isolated provider", Protocol: "v2", Version: "2.4.3"}, manageSessions: true, upstream: true,
				epoch: "ep1", address: native.URL, client: native.Client(), exited: make(chan struct{})}
			state.providers[p.ID] = p
			state.health[p.ID] = Health{Process: true, API: true, Stream: true}
			state.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}}
			if err := state.refreshScope(context.Background(), p.inWorkspace(project.ID, project.Workspaces[0])); err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			state.projectRoutes(mux, context.Background())
			mux.HandleFunc("DELETE /api/projects/{project}", state.unregister)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest("DELETE", "/api/projects/"+project.ID, nil))
			if response.Code != tc.want || !strings.Contains(response.Body.String(), tc.message) {
				t.Fatalf("unregister = %d: %s; want %d with %q", response.Code, response.Body, tc.want, tc.message)
			}
		})
	}
}

func TestAShellCallKeepsItsToolName(t *testing.T) {
	fastShellFollow(t)
	fake := &fakeShells{command: "make", status: "running"}
	native := httptest.NewServer(fake.handler(t, "sh_1"))
	defer native.Close()
	h := newFeatureHarness(t, "2.2.5", "ses_1", native.URL, native.Client())
	for _, e := range []obj{
		{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}},
		{"type": "session.tool.input.started", "data": obj{"sessionID": "ses_1", "id": "call_1", "name": "bash", "assistantMessageID": "msg_1"}},
		{"type": "session.tool.called", "data": obj{"sessionID": "ses_1", "id": "call_1", "input": obj{"command": "make"}, "assistantMessageID": "msg_1"}},
		{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_1", "assistantMessageID": "msg_1", "metadata": obj{"shellID": "sh_1"}}},
	} {
		h.s.nativeEvent(context.Background(), h.p, e)
	}
	featureWait(t, "the running update", func() bool { return len(toolUpdates(t, h, 0)) > 0 })
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.failed", "data": obj{"sessionID": "ses_1", "id": "call_1", "assistantMessageID": "msg_1",
		"error": obj{"type": "tool.failed", "message": "timed out"}, "executed": true}})
	updates := toolUpdates(t, h, 0)
	last := updates[len(updates)-1]
	if last.Name != "bash" || last.Status != "error" || last.Error != "timed out" || last.Summary != "make" {
		t.Fatalf("final update = %+v", last)
	}
	for _, u := range updates {
		if u.Name != "bash" {
			t.Fatalf("an update lost the name: %+v", updates)
		}
	}
	// One result update: the generic tool update is not sent again over it.
	if n := len(updates); n != 2 {
		t.Fatalf("updates = %+v", updates)
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if len(h.s.toolNames) != 0 {
		t.Fatalf("names kept after the call: %v", h.s.toolNames)
	}
}

func TestToolNamesAreForgottenWithTheirRun(t *testing.T) {
	h := newFeatureHarness(t, "2.4.3", "ses_1", "", nil)
	for i := range toolNameLimit + 10 {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.input.started", "data": obj{"sessionID": "ses_1", "id": fmt.Sprintf("call_%d", i), "name": "read"}})
	}
	h.s.mu.Lock()
	if n := len(h.s.toolNames); n != toolNameLimit {
		t.Fatalf("names = %d", n)
	}
	h.s.mu.Unlock()
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.succeeded", "data": obj{"sessionID": "ses_1"}})
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if n := len(h.s.toolNames); n != 0 {
		t.Fatalf("names after the run = %d", n)
	}
}

func TestClosedAndEndedFollowsDoNotFillTheLimit(t *testing.T) {
	fastShellFollow(t)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/shell/"), "/")[0]
		(&fakeShells{command: "make", status: "running"}).handler(t, id).ServeHTTP(w, r)
	}))
	defer native.Close()
	h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
	progress := func(p *Provider, i int) {
		h.s.nativeEvent(context.Background(), p, obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": fmt.Sprintf("call_%d", i), "metadata": obj{"shellID": fmt.Sprintf("sh_%d", i)}}})
	}
	for i := range shellFollowMax {
		progress(h.p, i)
	}
	// Their shells exit: they stop reading but wait for their calls' results.
	for i := range shellFollowMax {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": "shell.exited", "data": obj{"id": fmt.Sprintf("sh_%d", i)}})
	}
	progress(h.p, 100)
	if n := h.reading(); n != 1 {
		t.Fatalf("reading = %d after the others stopped", n)
	}
	// A new process of the Provider: the old follows are forgotten.
	h.s.mu.Lock()
	next := *h.p
	next.epoch = "ep2"
	h.s.providers[h.p.ID] = &next
	h.s.mu.Unlock()
	for i := range shellFollowMax {
		progress(&next, 200+i)
	}
	h.s.mu.Lock()
	stale := 0
	for _, f := range h.s.shellFollows {
		if f.epoch != "ep2" {
			stale++
		}
	}
	h.s.mu.Unlock()
	if stale != 0 || h.reading() != shellFollowMax {
		t.Fatalf("stale follows = %d, reading = %d", stale, h.reading())
	}
}

func TestStreamedActivityEndsWithItsStreamOrProcess(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(h *featureHarness)
	}{
		{"stream lost", func(h *featureHarness) { h.s.setHealth(h.p, func(health *Health) { health.Stream = false }) }},
		{"provider stopped", func(h *featureHarness) {
			h.s.publish(h.s.controls[h.p.ID], h.p, "stopped", "", Health{})
		}},
		{"provider restarted", func(h *featureHarness) {
			next := *h.p
			next.epoch = "ep2"
			h.s.publish(h.s.controls[h.p.ID], &next, "running", "", Health{Process: true, API: true, Stream: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastShellFollow(t)
			fake := &fakeShells{command: "make", status: "running"}
			native := httptest.NewServer(fake.handler(t, "sh_1"))
			defer native.Close()
			h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
			h.s.save(h.p, obj{"id": "ses_2", "title": "다른 작업"}, "idle", nil)
			for _, e := range []obj{
				{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}},
				{"type": "session.retry.scheduled", "data": obj{"sessionID": "ses_1", "attempt": 2.0, "at": 9.0}},
				{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_1", "metadata": obj{"shellID": "sh_1"}}},
				{"type": "session.execution.started", "data": obj{"sessionID": "ses_2"}},
				{"type": "session.compaction.started", "data": obj{"sessionID": "ses_2", "reason": "auto"}},
			} {
				h.s.nativeEvent(context.Background(), h.p, e)
			}
			featureWait(t, "the follow", func() bool { return len(toolUpdates(t, h, 0)) > 0 })
			before := h.seq()
			tc.end(h)
			h.s.mu.Lock()
			one, two := h.s.sessions["v2~ses_1"], h.s.sessions["v2~ses_2"]
			follows := len(h.s.shellFollows)
			h.s.mu.Unlock()
			if one.Retry != (SessionRetry{}) || two.Compaction != (SessionCompaction{}) || follows != 0 {
				t.Fatalf("after the end: %+v / %+v, follows %d", one.Retry, two.Compaction, follows)
			}
			if n := len(h.events("session", before)); n != 2 {
				t.Fatalf("session updates = %d", n)
			}
		})
	}
}

func TestAnEndedCompactionOutlivesTheStream(t *testing.T) {
	h := newFeatureHarness(t, "2.4.3", "ses_1", "", nil)
	for _, typ := range []string{"session.execution.started", "session.compaction.started", "session.compaction.ended", "session.execution.succeeded"} {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": typ, "data": obj{"sessionID": "ses_1", "reason": "manual"}})
	}
	h.s.setHealth(h.p, func(health *Health) { health.Stream = false })
	if got := h.row().Compaction; got.State != "ended" {
		t.Fatalf("after the stream ended = %+v", got)
	}
}

// A session that runs, has a command going and waits for an approval is kept
// for the approval; without the approval a reload does not ask.
func TestAReloadAsksAboutApprovalsNotCommands(t *testing.T) {
	for _, tc := range []struct {
		name        string
		permissions int
		want        string
		held        int
	}{
		{"run and command", 0, "작업 · 실행 중 · 명령 1개 실행 중", 0},
		{"run, command and approval", 1, "작업 · 실행 중 · 승인 1 · 질문 0 · 명령 1개 실행 중", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeShells{command: "make", status: "running", session: "ses_1"}
			shells := fake.handler(t, "sh_1")
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session/active":
					writeJSON(w, obj{"data": obj{"ses_1": obj{"type": "running"}}})
				case "/api/permission/request":
					list := []obj{}
					for range tc.permissions {
						list = append(list, obj{"id": "per_1", "sessionID": "ses_1"})
					}
					writeJSON(w, obj{"data": list})
				case "/api/form":
					writeJSON(w, obj{"data": []obj{}})
				default:
					shells.ServeHTTP(w, r)
				}
			}))
			defer native.Close()
			h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
			impacts := h.s.impact(context.Background(), h.p)
			if len(impacts) != 1 || impacts[0].Title+" · "+impacts[0].Reason != tc.want {
				t.Fatalf("impact = %+v, want %q", impacts, tc.want)
			}
			if held := attentionImpact(impacts); len(held) != tc.held {
				t.Fatalf("held = %+v, want %d", held, tc.held)
			}
		})
	}
}

// A command that prints faster than a look can read is far behind at every
// look: each look still shows the end it found.
func TestShellFollowShowsACommandThatNeverStopsPrinting(t *testing.T) {
	fastShellFollow(t)
	fake := &fakeShells{command: "yes", status: "running", grows: strings.Repeat("y\n", 100_000)}
	native := httptest.NewServer(fake.handler(t, "sh_1"))
	defer native.Close()
	h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_1", "metadata": obj{"shellID": "sh_1"}}})
	featureWait(t, "output of a command that keeps printing", func() bool {
		for _, u := range toolUpdates(t, h, 0) {
			if strings.HasSuffix(u.Output, "y\ny\n") {
				return true
			}
		}
		return false
	})
	for _, u := range toolUpdates(t, h, 0) {
		if utf8.RuneCountInString(u.Output) > shellTailRunes {
			t.Fatalf("update with %d characters", utf8.RuneCountInString(u.Output))
		}
	}
}

// A second compaction request, sent while the first is on its way to Native,
// is refused, and the session counts as busy until Native reports the run.
func TestCompactRouteAdmitsOneRequestAtATime(t *testing.T) {
	entered, proceed := make(chan struct{}, 2), make(chan struct{})
	h, mux, calls, mu := sessionControlHarness(t, "2.4.3", func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-proceed
		writeJSON(w, obj{"data": obj{"id": "msg_compaction"}})
	})
	path := "/api/sessions/" + h.key + "/compact"
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- post(mux, path, "") }()
	<-entered
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- post(mux, path, "") }()
	select {
	case w := <-second:
		if w.Code != 409 || !strings.Contains(w.Body.String(), "실행 중에는 대화를 압축할 수 없습니다.") {
			close(proceed)
			t.Fatal("second request", w.Code, w.Body.String())
		}
	case <-entered:
		close(proceed)
		t.Fatal("the second request reached Native while the first was on its way")
	}
	close(proceed)
	if w := <-first; w.Code != 202 {
		t.Fatal("first request", w.Code, w.Body.String())
	}
	if got := seen(calls, mu); len(got) != 1 {
		t.Fatalf("native calls = %+v", got)
	}
	// Accepted, its run not yet reported: still busy (a queued prompt and
	// unregistering the Project wait for it).
	h.s.mu.Lock()
	busy := h.s.submitting[h.key]
	h.s.mu.Unlock()
	if !busy {
		t.Fatal("the session is not busy between the request and its run")
	}
	if w := post(mux, path, ""); w.Code != 409 {
		t.Fatal("request before the run was reported", w.Code)
	}
	h.s.nativeEvent(context.Background(), h.p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}})
	h.s.mu.Lock()
	busy = h.s.submitting[h.key]
	h.s.mu.Unlock()
	if busy {
		t.Fatal("the mark outlived the run's start")
	}
}

// A compaction Native refuses leaves the session free at once.
func TestARefusedCompactionLeavesTheSessionFree(t *testing.T) {
	h, mux, _, _ := sessionControlHarness(t, "2.4.3", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"no"}`, 400)
	})
	if w := post(mux, "/api/sessions/"+h.key+"/compact", ""); w.Code != 400 {
		t.Fatal("refused", w.Code, w.Body.String())
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if h.s.submitting[h.key] {
		t.Fatal("a refused compaction left the session busy")
	}
}

// Unregistering a Project holds its lock while it looks for work: a session
// control waits for it, as a prompt does.
func TestSessionControlsWaitForTheProjectLock(t *testing.T) {
	for _, control := range []string{"compact", "background"} {
		t.Run(control, func(t *testing.T) {
			h, mux, calls, mu := sessionControlHarness(t, "2.4.3", func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, obj{"data": obj{"id": "msg_1"}})
			})
			lock := h.s.projectLock("project")
			lock.Lock()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- post(mux, "/api/sessions/"+h.key+"/"+control, "") }()
			select {
			case w := <-done:
				lock.Unlock()
				t.Fatal("answered while the Project was locked", w.Code)
			case <-time.After(50 * time.Millisecond):
			}
			if got := seen(calls, mu); len(got) != 0 {
				lock.Unlock()
				t.Fatalf("reached Native while the Project was locked: %+v", got)
			}
			lock.Unlock()
			if w := <-done; w.Code/100 != 2 {
				t.Fatal("after the lock", w.Code, w.Body.String())
			}
			// Both locks were given back: the Project can be locked again.
			lock.Lock()
			//lint:ignore SA2001 taking the lock proves it was released; nothing runs under it
			lock.Unlock()
		})
	}
}

// A prompt sent while a compaction the user asked for runs joins that run:
// a model step follows the compaction, and the run's end is a finished task.
func TestAPromptDuringAManualCompactionIsAnnounced(t *testing.T) {
	h := newFeatureHarness(t, "2.4.3", "ses_1", "", nil)
	inbox := make(chan pushMessage, 8)
	h.s.mu.Lock()
	h.s.push = &pushService{inbox: inbox, now: time.Now}
	h.s.mu.Unlock()
	send := func(typ string) {
		h.s.nativeEvent(context.Background(), h.p, obj{"type": typ, "data": obj{"sessionID": "ses_1", "reason": "manual"}})
	}
	for _, typ := range []string{"session.execution.started", "session.compaction.started", "session.compaction.ended"} {
		send(typ)
	}
	if got := h.row().Compaction.State; got != "ended" {
		t.Fatalf("compaction = %q", got)
	}
	send("session.step.started")
	// The model works again: the compaction has been seen (the browser's
	// own notice of the run's end depends on it being gone).
	if got := h.row().Compaction; got != (SessionCompaction{}) {
		t.Fatalf("compaction after a model step = %+v", got)
	}
	send("session.execution.succeeded")
	select {
	case m := <-inbox:
		if m.Kind != "completed" {
			t.Fatalf("pushed %+v", m)
		}
	default:
		t.Fatal("the task that joined the compaction's run was not announced")
	}
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if len(h.s.pushArmed) != 0 {
		t.Fatalf("armed after the run = %v", h.s.pushArmed)
	}
}

// Once the Daemon stops its Providers it waits for the background work:
// an event still in the stream's buffer must not start a follow.
func TestNoShellFollowStartsWhileTheDaemonStops(t *testing.T) {
	fastShellFollow(t)
	fake := &fakeShells{command: "make", status: "running"}
	native := httptest.NewServer(fake.handler(t, "sh_1"))
	defer native.Close()
	progress := obj{"type": "session.tool.progress", "data": obj{"sessionID": "ses_1", "id": "call_1", "metadata": obj{"shellID": "sh_1"}}}
	h := newFeatureHarness(t, "2.4.3", "ses_1", native.URL, native.Client())
	h.s.mu.Lock()
	h.s.providersClosing = true
	h.s.mu.Unlock()
	h.s.nativeEvent(context.Background(), h.p, progress)
	if n := h.follows(); n != 0 {
		t.Fatalf("%d follows started while stopping", n)
	}
	h.s.mu.Lock()
	h.s.providersClosing = false
	h.s.mu.Unlock()
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	h.s.nativeEvent(ended, h.p, progress)
	if n := h.follows(); n != 0 {
		t.Fatalf("%d follows started on an ended stream", n)
	}
}
