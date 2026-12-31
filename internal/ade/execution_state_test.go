package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Hold the canonical read open while a newer native tool completion arrives.
// A repeatable REST read must never roll the visible tool back to running.
func TestExecutionRecoveryPreservesConcurrentNativeObservation(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce atomic.Bool
	wsDir := t.TempDir()
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/ses_a":
			writeJSON(w, obj{"data": obj{"id": "ses_a", "location": obj{"directory": wsDir}, "time": obj{"busy": 10}, "outcome": ""}})
		case "/api/session/ses_a/message":
			if enteredOnce.CompareAndSwap(false, true) {
				close(entered)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			writeJSON(w, obj{"data": []obj{{"id": "msg_a", "type": "assistant", "time": obj{"created": 10}, "content": []obj{{"type": "tool", "id": "call_a", "name": "read", "state": obj{"status": "running"}, "time": obj{"created": 10, "ran": 11}}}}}})
		case "/api/experimental/job":
			writeJSON(w, obj{"data": []obj{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer native.Close()
	s := newState()
	ws := Workspace{ID: "ws", Directory: wsDir}
	project := Project{ID: "demo", Workspaces: []Workspace{ws}}
	s.projects[project.ID] = project
	p := &Provider{Config: Config{ID: "p", Protocol: "v2"}, client: native.Client(), address: native.URL, epoch: "a", jobSupport: new(atomic.Int32)}
	s.providers[p.ID] = p
	row := Session{Key: "p~ses_a", Project: "demo", Workspace: "ws", Native: "ses_a", Provider: "p", Status: "running"}
	s.sessions[row.Key] = row
	s.executionFor(row.Key)
	done := make(chan struct{})
	go func() { s.recoverExecution(t.Context(), p, row.Key); close(done) }()
	waitForRefresh(t, entered)
	s.nativeEvent(t.Context(), p, obj{"type": "session.tool.failed", "id": "evt_fail", "created": float64(20), "durable": obj{"seq": float64(5)}, "data": obj{"sessionID": "ses_a", "assistantMessageID": "msg_a", "id": "call_a", "name": "read"}})
	close(release)
	waitForRefresh(t, done)
	record := s.executions[row.Key]
	for _, item := range record.tracker.items() {
		if item.Kind == "tool" && item.Status == "failed" && record.pending {
			return
		}
	}
	t.Fatal("late history replaced the tool failure or failed to request reconciliation", record)
}

// After a restart OpenCode can list the job of an agent that was stopped as
// running for good. The agent's own session says whether it works.
func TestAnAgentThatRestsIsNotWaitedFor(t *testing.T) {
	const native, child, below = "ses_1", "ses_child", "ses_below"
	now := time.Now().UnixMilli()
	run := func(h *featureHarness, id string, began, ended int64, outcome string) {
		h.s.nativeEvent(t.Context(), h.p, obj{"type": "session.execution.started", "created": float64(began), "data": obj{"sessionID": id}})
		if outcome != "" {
			h.s.nativeEvent(t.Context(), h.p, obj{"type": "session.execution." + outcome, "created": float64(ended), "data": obj{"sessionID": id}})
		}
	}
	job := func(h *featureHarness, session, agent string, began int64) {
		h.s.nativeEvent(t.Context(), h.p, obj{"type": "experimental.job.updated", "created": float64(began), "data": obj{"sessionID": session,
			"info": obj{"id": agent, "kind": "subagent", "sessionID": session, "childSessionID": agent, "status": "running", "time": obj{"started": float64(began)}}}})
	}
	for _, tt := range []struct {
		name  string
		began int64 // when the job did, in ms before now
		agent func(*featureHarness)
		works bool
	}{
		{"stopped", 5_000, func(h *featureHarness) {
			job(h, native, child, now-5_000)
			run(h, child, now-4_900, now-3_000, "interrupted")
		}, false},
		{"stopped before anyone looked", 60_000, func(*featureHarness) {}, false},
		{"begins just now", 1_000, func(*featureHarness) {}, true},
		{"begins once more", 1_000, func(h *featureHarness) { run(h, child, now-9_000, now-8_000, "succeeded") }, true},
		{"works", 60_000, func(h *featureHarness) { run(h, child, now-59_000, 0, "") }, true},
		{"waits for its own", 60_000, func(h *featureHarness) {
			run(h, child, now-59_000, 0, "")
			job(h, child, below, now-50_000)
			run(h, child, 0, now-40_000, "succeeded")
		}, true},
		{"not known", 60_000, nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var dir string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/session/" + native:
					writeJSON(w, obj{"data": obj{"id": native, "location": obj{"directory": dir}, "time": obj{"busy": now - 70_000, "idle": now - 58_000}, "outcome": "succeeded"}})
				case "/api/session/" + native + "/message":
					writeJSON(w, obj{"data": []obj{}})
				case "/api/experimental/job":
					writeJSON(w, obj{"data": []obj{{"id": child, "kind": "subagent", "sessionID": native, "childSessionID": child, "status": "running", "title": "살펴보기", "time": obj{"started": now - tt.began}}}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			h := newFeatureHarness(t, "2.4.3", native, server.URL, server.Client())
			dir = h.p.workspace
			if tt.agent != nil {
				h.s.save(h.p, obj{"id": child, "parentID": native}, "idle", nil)
				tt.agent(h)
			}
			h.s.mu.Lock()
			h.s.executionFor(h.key).pending = true
			h.s.mu.Unlock()
			h.s.recoverExecution(t.Context(), h.p, h.key)
			h.s.mu.Lock()
			defer h.s.mu.Unlock()
			if h.s.agentsAtWork(h.key) != tt.works {
				t.Errorf("the session waits for its agent: %t", !tt.works)
			}
			if shown := h.s.executions[h.key].tracker.row("job:" + child); shown != nil && executionActive(shown.Status) != tt.works {
				t.Errorf("the job is shown as %s", shown.Status)
			}
		})
	}
}

// A stalled browser may miss the retained window while writing its snapshot.
// Publishing stays independent. Its next frame must contain the newest snapshot.
type pausedEventClient struct {
	*httptest.ResponseRecorder
	entered chan struct{}
	resume  chan struct{}
	frames  int
	cancel  context.CancelFunc
}

func (w *pausedEventClient) FlushError() error {
	w.frames++
	if w.frames == 1 {
		close(w.entered)
		<-w.resume
	}
	if w.frames == 2 {
		w.cancel()
		return errors.New("reader closed")
	}
	return nil
}

func TestPausedEventClientRecoversLatestExecutionRevision(t *testing.T) {
	s := newState()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	client := &pausedEventClient{httptest.NewRecorder(), make(chan struct{}), make(chan struct{}), 0, cancel}
	done := make(chan struct{})
	go func() { s.events(client, httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)); close(done) }()
	waitForRefresh(t, client.entered)
	s.mu.Lock()
	total := maxReplayEvents + 30
	for range total {
		s.emit("", "execution", obj{"session": "p~s"})
	}
	s.mu.Unlock()
	close(client.resume)
	waitForRefresh(t, done)
	if client.frames != 2 || !strings.Contains(client.Body.String(), fmt.Sprintf("id: %s:%d\nevent: snapshot\n", s.generation, total)) {
		t.Fatal("consumer did not recover the latest snapshot")
	}
}

func TestProviderReconnectRecoversMissedToolOutcome(t *testing.T) {
	s := newState()
	ws := Workspace{ID: "ws", Directory: t.TempDir()}
	s.projects["prj"] = Project{ID: "prj", Workspaces: []Workspace{ws}}
	p := &Provider{Config: Config{ID: "p", Protocol: "v2"}, epoch: "one", jobSupport: new(atomic.Int32), recovery: make(chan struct{}, 1)}
	s.providers[p.ID] = p
	info := obj{"id": "ses_a", "title": "run", "location": obj{"directory": ws.Directory}, "time": obj{"busy": 10}}
	s.save(p.inWorkspace("prj", ws), info, "running", nil)
	var connections atomic.Int32
	gap := make(chan struct{})
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected resubmission %s", r.Method)
			http.Error(w, "unexpected", 400)
			return
		}
		switch r.URL.Path {
		case "/api/event":
			n := connections.Add(1)
			event := obj{"type": "session.tool.called", "id": "evt_original", "created": float64(15), "location": obj{"directory": ws.Directory}, "durable": obj{"seq": float64(2)}, "data": obj{"sessionID": "ses_a", "assistantMessageID": "msg_a", "id": "call_a", "name": "read"}}
			data, _ := json.Marshal(event)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", data)
			w.(http.Flusher).Flush()
			if n == 1 {
				select {
				case <-gap:
				case <-r.Context().Done():
				}
				return
			}
			<-r.Context().Done()
		case "/api/session":
			writeJSON(w, obj{"data": []obj{info}})
		case "/api/session/ses_a":
			writeJSON(w, obj{"data": info})
		case "/api/session/active":
			writeJSON(w, obj{"data": obj{"ses_a": obj{"type": "running"}}})
		case "/api/permission/request", "/api/form", "/api/experimental/job":
			writeJSON(w, obj{"data": []obj{}})
		case "/api/session/ses_a/message":
			state := "running"
			if connections.Load() > 1 {
				state = "error"
			}
			writeJSON(w, obj{"data": []obj{{"id": "msg_a", "type": "assistant", "time": obj{"created": 10}, "content": []obj{{"type": "tool", "id": "call_a", "name": "read", "state": obj{"status": state}, "time": obj{"created": 10, "ran": 15, "completed": 20}}}}}})
		case "/api/info":
			writeJSON(w, obj{"data": obj{"version": "2.4.3"}})
		default:
			http.NotFound(w, r)
		}
	})
	native := httptest.NewServer(mux)
	defer native.Close()
	p.address, p.client = native.URL, native.Client()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan struct{})
	go func() { s.monitor(ctx, p); close(done) }()
	defer func() { cancel(); <-done }()
	waitTool := func(status string) {
		t.Helper()
		for {
			s.mu.Lock()
			var matches []ExecutionItem
			for _, item := range s.executions["p~ses_a"].tracker.items() {
				if item.Kind == "tool" {
					matches = append(matches, item)
				}
			}
			wake := s.broker.nextSignal()
			s.mu.Unlock()
			if len(matches) == 1 && matches[0].Status == status {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("expected %s after %d connections, saw %+v", status, connections.Load(), matches)
			case <-wake:
			}
		}
	}
	waitTool("running")
	close(gap)
	waitTool("failed")
	if connections.Load() != 2 {
		t.Fatalf("expected exactly one reconnection: %d", connections.Load())
	}
}

func TestOfflineExecutionCacheRestoresOnlyRegisteredSessions(t *testing.T) {
	s := newState()
	reg, projects, err := openProjects(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer reg.db.Close()
	s.registry = reg
	project := projects[0]
	s.projects[project.ID] = project
	p := inactiveProvider(Config{ID: "p", Protocol: "v2", Profile: t.TempDir()})
	s.controls = map[string]*providerControl{"p": {config: p.Config}}
	s.providers["p"] = p
	row := Session{Key: "p~s", Native: "s", Provider: "p", Project: project.ID, Workspace: project.Workspaces[0].ID}
	s.sessions[row.Key] = row
	s.observeExecutionEvent(p, row, "session.execution.started", obj{"sessionID": "s"}, obj{"id": "evt_start", "created": float64(12), "durable": obj{"seq": float64(1)}})
	s.observeExecutionEvent(p, row, "session.execution.succeeded", obj{"sessionID": "s"}, obj{"id": "evt_done", "created": float64(16), "durable": obj{"seq": float64(2)}})
	if err := s.persistProvider("p", true); err != nil {
		t.Fatal(err)
	}
	clear(s.sessions)
	clear(s.executions)
	if _, err := s.restoreProvider(p, s.controls["p"]); err != nil {
		t.Fatal(err)
	}
	got := s.executions[row.Key].tracker.items()
	if len(got) != 1 || got[0].ID != "run:evt_start" || got[0].Status != "succeeded" || got[0].Epoch != p.epoch || got[0].Observed != 16 {
		t.Fatalf("wrong restored observations: %+v", got)
	}
	s.removeSession(row.Key)
	if err := s.persistProvider("p", false); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := reg.db.QueryRow("SELECT count(*) FROM execution_summary").Scan(&count); err != nil || count != 0 {
		t.Fatalf("removed session remains in cache: %d, %v", count, err)
	}
}
