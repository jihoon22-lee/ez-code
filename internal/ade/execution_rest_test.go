package ade

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func executionRESTProvider(t *testing.T, protocol string, handler http.HandlerFunc) (*Provider, Session) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	p := &Provider{
		Config: Config{ID: "test-provider", Protocol: protocol}, workspace: "/tmp/demo",
		projectID: "project", workspaceID: "worktree", address: server.URL, client: server.Client(),
		jobSupport: new(atomic.Int32),
	}
	row := Session{Provider: p.ID, Project: p.projectID, Workspace: p.workspaceID, Native: "ses_parent"}
	return p, row
}

func TestExecutionRESTV1Projection(t *testing.T) {
	p, row := executionRESTProvider(t, "v1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/session/ses_parent/message" || r.URL.Query().Get("limit") != "32" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		fmt.Fprint(w, `[
		  {"info":{"id":"msg_user","sessionID":"ses_parent","role":"user","time":{"created":1}},"parts":[]},
		  {"info":{"id":"msg_assistant","sessionID":"ses_parent","role":"assistant","time":{"created":2,"completed":8}},"parts":[
		    {"id":"prt_step","sessionID":"ses_parent","messageID":"msg_assistant","type":"step-start"},
		    {"id":"prt_tool","sessionID":"ses_parent","messageID":"msg_assistant","type":"tool","callID":"call_1","tool":"read","state":{"status":"error","time":{"start":3,"end":6}}},
		    {"id":"prt_text","sessionID":"ses_parent","messageID":"msg_assistant","type":"text","text":"filtered"},
		    {"id":"prt_finish","sessionID":"ses_parent","messageID":"msg_assistant","type":"step-finish","reason":"stop"}
		  ]}
		]`)
	})
	events, err := p.executionHistory(context.Background(), row)
	if err != nil || len(events) != 4 {
		t.Fatalf("history length %d, error %v", len(events), err)
	}
	wantTimes := []float64{2, 6, 8, 8}
	for i, event := range events {
		if event["source"] != "rest" || event["created"] != wantTimes[i] {
			t.Fatalf("event %d = %#v", i, event)
		}
	}
	tool := object(object(events[1]["properties"])["part"])
	if tool["id"] != "prt_tool" || object(tool["state"])["status"] != "error" || events[3]["type"] != "message.updated" {
		t.Fatalf("wrong native evidence %#v", events)
	}
}

func TestExecutionRESTV2Projection(t *testing.T) {
	p, row := executionRESTProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("history performed %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/session/ses_parent":
			fmt.Fprint(w, `{"data":{"id":"ses_parent","location":{"directory":"/tmp/demo"},"time":{"busy":10,"idle":48},"outcome":"succeeded"}}`)
		case "/api/session/ses_parent/message":
			q := r.URL.Query()
			if q.Get("order") != "desc" || q.Get("type") != "assistant" || q.Get("limit") != "32" {
				t.Errorf("unexpected message query %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"data":[
			  {"id":"msg_recent","type":"assistant","time":{"created":32,"completed":45},"finish":"stop","content":[]},
			  {"id":"msg_older","type":"assistant","time":{"created":13,"completed":30},"finish":"tool-calls","content":[
			    {"id":"tool_read","type":"tool","name":"read","state":{"status":"error"},"time":{"created":16,"ran":18,"completed":24}}
			  ]}
			]}`)
		case "/api/experimental/job":
			if r.URL.Query().Get("sessionID") != "ses_parent" || r.URL.Query().Get("descendants") != "false" {
				t.Errorf("unexpected job query %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"data":[{"id":"job_1","kind":"subagent","sessionID":"ses_parent","childSessionID":"ses_child","status":"cancelled","time":{"started":20,"completed":29}}]}`)
		default:
			t.Errorf("unexpected history path %s", r.URL)
			http.NotFound(w, r)
		}
	})
	events, err := p.executionHistory(context.Background(), row)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, event := range events {
		types = append(types, str(event["type"]))
		if event["source"] != "rest" {
			t.Fatalf("event source = %v", event)
		}
	}
	want := []string{
		"session.execution.snapshot", "session.step.started", "session.tool.input.started",
		"session.tool.called", "session.tool.failed", "session.step.ended", "session.step.started",
		"session.step.ended", "experimental.job.updated", "experimental.job.snapshot",
	}
	if !reflect.DeepEqual(types, want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
	if p.jobSupport.Load() != 1 || events[4]["created"] != float64(24) || events[8]["created"] != float64(29) {
		t.Fatalf("wrong capability or native time: %#v", events)
	}
	if data := object(events[0]["data"]); data["status"] != "succeeded" || data["started"] != float64(10) || data["ended"] != float64(48) {
		t.Fatalf("execution snapshot = %v", data)
	}
}

func TestExecutionRESTV2JobsCapability(t *testing.T) {
	for _, tc := range []struct {
		name, body            string
		status, sessionStatus int
		want                  int32
	}{
		{name: "valid empty", body: `{"data":[]}`, status: 200, want: 1},
		{name: "wrong owner", body: `{"data":[{"id":"job_other","sessionID":"ses_other"}]}`, status: 200},
		{name: "route missing", status: 404, sessionStatus: 200, want: -1},
		{name: "session removed", status: 404, sessionStatus: 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := executionRESTProvider(t, "v2", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/session/ses_parent" {
					w.WriteHeader(tc.sessionStatus)
					fmt.Fprint(w, `{"data":{"id":"ses_parent"}}`)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			events, err := p.executionJobs(context.Background(), "ses_parent")
			if got := p.jobSupport.Load(); got != tc.want || (err == nil) != (tc.want != 0) {
				t.Fatalf("capability = %d, error = %v", got, err)
			}
			if tc.want == 1 && (len(events) != 1 || events[0]["type"] != "experimental.job.snapshot") {
				t.Fatalf("missing empty job snapshot: %v", events)
			}
		})
	}
}
