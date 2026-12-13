package ade

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Event names of OpenCode servers older than the pinned releases. The Daemon
// acted on them until v0.9.0; no pinned schema declares them, and none of
// the pinned binaries sent one in the suites that count what each sends.
var retiredNativeEvents = []string{
	"session.updated", "session.error", "message.updated", "message.part.updated",
	"session.tool.started", "session.tool.updated", "session.tool.completed", "session.tool.error",
}

// What a session event changes: the events the Daemon emitted, the row and
// the push it posted. Sequence numbers aside.
type eventOutcome struct {
	Emitted []string
	Row     Session
	Pushes  int
	Armed   string
}

func outcomeOf(t *testing.T, typ string) eventOutcome {
	t.Helper()
	s := newState()
	inbox := make(chan pushMessage, 8)
	s.push = &pushService{inbox: inbox, now: time.Now}
	ws := Workspace{ID: "ws", Directory: t.TempDir()}
	s.projects["project"] = Project{ID: "project", Directory: ws.Directory, Workspaces: []Workspace{ws}}
	p := (&Provider{Config: Config{ID: "v2", Protocol: "v2", Version: "2.4.3"}, epoch: "ep1"}).inWorkspace("project", ws)
	s.providers[p.ID] = p
	s.save(p, obj{"id": "ses_1", "title": "Before", "location": obj{"directory": ws.Directory}}, "idle", nil)
	ctx := context.Background()
	s.nativeEvent(ctx, p, obj{"type": "session.execution.started", "data": obj{"sessionID": "ses_1"}})
	s.mu.Lock()
	start := len(s.history)
	s.mu.Unlock()
	// Everything the retired handlers read: a title, a text part, a tool
	// call with its input, a message.
	s.nativeEvent(ctx, p, obj{"type": typ, "location": obj{"directory": ws.Directory}, "data": obj{
		"sessionID": "ses_1", "messageID": "msg_1", "title": "After", "callID": "call_1", "name": "shell",
		"input": obj{"command": "go test ./..."},
		"info":  obj{"id": "ses_1", "title": "After", "agent": "plan", "time": obj{"updated": float64(99)}},
		"part":  obj{"id": "prt_1", "type": "text", "messageID": "msg_1"},
		"error": obj{"name": "APIError"},
	}})
	s.mu.Lock()
	defer s.mu.Unlock()
	out := eventOutcome{Row: s.sessions["v2~ses_1"], Pushes: len(inbox), Armed: s.pushArmed["v2~ses_1"]}
	for _, e := range s.history[start:] {
		out.Emitted = append(out.Emitted, e.Key+" "+e.Kind+" "+string(e.Data))
	}
	return out
}

// Each retired name is now handled as any event the Daemon does not know
// with the same prefix: no status, title, tool update or push of its own.
func TestRetiredNativeEventsAreTreatedAsUnknown(t *testing.T) {
	for _, name := range retiredNativeEvents {
		prefix := name[:strings.Index(name, ".")+1]
		got, unknown := outcomeOf(t, name), outcomeOf(t, prefix+"ez-made-up")
		if !reflect.DeepEqual(got, unknown) {
			t.Errorf("%s is not handled as an unknown %s event:\n got     %+v\n unknown %+v", name, prefix, got, unknown)
		}
		if got.Row.Status != "running" || got.Row.Title != "Before" || got.Pushes != 0 {
			t.Errorf("%s changed the session: %+v, %d pushes", name, got.Row, got.Pushes)
		}
	}
	// The declared events that replaced them still act.
	if failed := outcomeOf(t, "session.execution.failed"); failed.Row.Status != "failed" || failed.Pushes != 1 {
		t.Errorf("session.execution.failed: %+v", failed)
	}
	if renamed := outcomeOf(t, "session.renamed"); renamed.Row.Title != "After" {
		t.Errorf("session.renamed: %+v", renamed.Row)
	}
	tool := outcomeOf(t, "session.tool.failed")
	if !strings.Contains(strings.Join(tool.Emitted, "\n"), "tool-update") {
		t.Errorf("session.tool.failed emitted %v", tool.Emitted)
	}
}
