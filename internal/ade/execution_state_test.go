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
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		writeJSON(w, []obj{{"info": obj{"role": "assistant", "sessionID": "ses_a", "id": "msg_a", "time": obj{"created": 10}}, "parts": []obj{{"type": "tool", "id": "prt_a", "messageID": "msg_a", "sessionID": "ses_a", "tool": "read", "callID": "call_a", "state": obj{"status": "running", "time": obj{"start": 10}}}}}})
	}))
	defer native.Close()
	s := newState()
	ws := Workspace{ID: "ws", Directory: t.TempDir()}
	project := Project{ID: "demo", Workspaces: []Workspace{ws}}
	s.projects[project.ID] = project
	p := &Provider{Config: Config{ID: "p", Protocol: "v1"}, client: native.Client(), address: native.URL, epoch: "a", jobSupport: new(atomic.Int32)}
	s.providers[p.ID] = p
	row := Session{Key: "p~ses_a", Project: "demo", Workspace: "ws", Native: "ses_a", Provider: "p", Status: "busy"}
	s.sessions[row.Key] = row
	s.executionFor(row.Key)
	done := make(chan struct{})
	go func() { s.recoverExecution(t.Context(), p, row.Key); close(done) }()
	waitForRefresh(t, entered)
	s.nativeEvent(t.Context(), p, obj{"type": "message.part.updated", "properties": obj{"sessionID": "ses_a", "part": obj{"type": "tool", "id": "prt_a", "sessionID": "ses_a", "messageID": "msg_a", "callID": "call_a", "tool": "read", "state": obj{"status": "error", "time": obj{"start": 10, "end": 20}}}}})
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
	p := &Provider{Config: Config{ID: "p", Protocol: "v1"}, epoch: "one", jobSupport: new(atomic.Int32), recovery: make(chan struct{}, 1)}
	s.providers[p.ID] = p
	info := obj{"id": "ses_a", "title": "run", "directory": ws.Directory}
	s.save(p.inWorkspace("prj", ws), info, "busy", nil)
	var connections atomic.Int32
	gap := make(chan struct{})
	part := func(status string) obj {
		return obj{"sessionID": "ses_a", "messageID": "msg_a", "type": "tool", "tool": "read", "id": "prt_a", "state": obj{"status": status, "time": obj{"start": 10, "end": 20}}}
	}
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected resubmission %s", r.Method)
			http.Error(w, "unexpected", 400)
			return
		}
		switch r.URL.Path {
		case "/global/event":
			n := connections.Add(1)
			event := obj{"directory": ws.Directory, "payload": obj{"type": "message.part.updated", "id": "evt_original", "properties": obj{"part": part("running")}}}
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
		case "/session":
			writeJSON(w, []obj{info})
		case "/session/status":
			writeJSON(w, obj{"ses_a": obj{"type": "busy"}})
		case "/permission", "/question":
			writeJSON(w, []obj{})
		case "/session/ses_a/message":
			state := "running"
			if connections.Load() > 1 {
				state = "error"
			}
			writeJSON(w, []obj{{"info": obj{"id": "msg_a", "sessionID": "ses_a", "role": "assistant", "time": obj{"created": 10}}, "parts": []obj{part(state)}}})
		case "/global/health":
			writeJSON(w, obj{})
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
			wake := s.wake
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
	if err := s.openProviderCache(); err != nil {
		t.Fatal(err)
	}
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
