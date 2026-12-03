package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type handoffFixture struct {
	mu                                 sync.Mutex
	protocol                           string
	spec                               nativeHandoffSpec
	target                             nativeHandoffTarget
	workspace                          string
	created, queued, delivered, moved  bool
	reorder, unrelated, active         bool
	creates, sends, interrupts, clears int
}

func (f *handoffFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	write := func(payload any) {
		w.Header().Set("Content-Type", "application/json")
		if f.protocol == "v2" && r.URL.Path != "/api/session/"+f.target.Session+"/interrupt" {
			payload = obj{"data": payload}
		}
		_ = json.NewEncoder(w).Encode(payload)
	}
	decode := func() obj {
		var payload obj
		_ = json.NewDecoder(r.Body).Decode(&payload)
		return payload
	}
	prefix := "/session"
	if f.protocol == "v2" {
		prefix = "/api/session"
	}
	base := prefix + "/" + f.target.Session
	model := obj{"providerID": "fixture", "id": "test"}
	current := obj{"id": f.target.Session, "agent": "build", "model": model, "directory": f.workspace,
		"location": obj{"directory": f.workspace}, "metadata": obj{nativeHandoffTag: handoffDigest(f.spec)},
		"outcome": "succeeded", "time": obj{"busy": 2000, "idle": 3000}}
	if f.moved {
		current["directory"] = f.workspace + "-replacement"
		current["location"] = obj{"directory": f.workspace + "-replacement"}
	}
	inbox := obj{"id": f.target.Message, "sessionID": f.target.Session, "type": "user",
		"payload": obj{"text": f.spec.Text, "metadata": obj{nativeHandoffTag: handoffDigest(f.spec)}}}
	message := obj{"id": f.target.Message, "type": "user", "text": f.spec.Text, "time": obj{"created": 2000},
		"metadata": obj{nativeHandoffTag: handoffDigest(f.spec)}}
	result := obj{"id": "msg_result", "type": "assistant", "time": obj{"created": 2100, "completed": 3000},
		"content": []obj{{"type": "text", "text": "A Native review result."}}, "finish": "stop"}
	if f.protocol == "v1" {
		message = obj{"info": obj{"id": f.target.Message, "sessionID": f.target.Session, "role": "user"},
			"parts": []obj{{"type": "text", "text": f.spec.Text}}}
		result = obj{"info": obj{"id": "msg_result", "sessionID": f.target.Session, "role": "assistant",
			"parentID": f.target.Message, "time": obj{"created": 2100, "completed": 3000}, "finish": "stop"},
			"parts": []obj{{"type": "text", "text": "A Native review result."}}}
	}
	switch {
	case r.Method == "POST" && r.URL.Path == prefix:
		f.creates++
		f.created = true
		_ = decode()
		write(current)
	case r.Method == "GET" && r.URL.Path == "/experimental/session":
		if r.URL.Query().Get("directory") != f.workspace {
			http.Error(w, "wrong directory", 400)
			return
		}
		if f.created {
			write([]obj{current})
		} else {
			write([]obj{})
		}
	case r.Method == "GET" && r.URL.Path == base && f.created:
		write(current)
	case r.Method == "GET" && r.URL.Path == base+"/message/"+f.target.Message:
		if !f.delivered {
			http.NotFound(w, r)
			return
		}
		write(message)
	case r.Method == "GET" && r.URL.Path == base+"/inbox":
		in := []obj{}
		if f.reorder && f.queued && f.sends > 0 {
			f.queued, f.delivered = false, true
		}
		if f.queued && f.sends > 0 {
			in = append(in, inbox)
		}
		write(in)
	case r.Method == "GET" && r.URL.Path == base+"/message":
		rows := []obj{}
		filter := r.URL.Query().Get("type")
		if f.delivered && filter != "assistant" {
			rows = append(rows, message)
		}
		if f.delivered && filter != "user" {
			rows = append(rows, result)
		}
		if f.unrelated && filter != "assistant" {
			if f.protocol == "v1" {
				rows = append(rows, obj{"info": obj{"id": "msg_unrelated", "sessionID": f.target.Session, "role": "user"}, "parts": []obj{}})
			} else {
				rows = append(rows, obj{"id": "msg_unrelated", "type": "user"})
			}
		}
		write(rows)
	case r.Method == "GET" && (r.URL.Path == "/session/status" || r.URL.Path == "/api/session/active"):
		out := obj{}
		if f.active {
			out[f.target.Session] = obj{"type": "running"}
		}
		write(out)
	case r.Method == "POST" && (r.URL.Path == base+"/prompt" || r.URL.Path == base+"/prompt_async"):
		input := decode()
		f.sends++
		if f.protocol == "v1" {
			if input["messageID"] != f.target.Message {
				http.Error(w, "missing correlation", 400)
				return
			}
			f.delivered = true
			w.WriteHeader(204)
			return
		}
		if input["id"] != f.target.Message || input["delivery"] != "queue" {
			http.Error(w, "missing queue correlation", 400)
			return
		}
		if !f.queued {
			f.delivered = true
		}
		write(inbox)
	case r.Method == "DELETE" && r.URL.Path == base+"/inbox/"+f.target.Message:
		f.clears++
		f.queued = false
		w.WriteHeader(204)
	case r.Method == "POST" && (r.URL.Path == base+"/abort" || r.URL.Path == base+"/interrupt"):
		f.interrupts++
		if f.protocol == "v1" {
			w.WriteHeader(204)
			return
		}
		write(obj{"interrupted": f.active})
	default:
		http.NotFound(w, r)
	}
}

func newHandoffFixture(t *testing.T, protocol string) (*Provider, *handoffFixture) {
	t.Helper()
	fixture := &handoffFixture{protocol: protocol, workspace: t.TempDir(),
		spec: nativeHandoffSpec{TaskID: "task-fixture", Title: "Review", Agent: "build", Model: "fixture/test",
			Text: "Reviewed context. No implicit source history.", IntentAt: time.Now().UnixMilli()}}
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	p := &Provider{Config: Config{ID: "provider-" + protocol, Protocol: protocol, Profile: t.TempDir()},
		workspace: fixture.workspace, workspaceID: "workspace", projectID: "project", epoch: "initial",
		address: server.URL, client: server.Client(), catalog: new(atomic.Pointer[nativeCatalog])}
	p.catalog.Store(&nativeCatalog{agents: []string{"build"}, models: []string{"fixture/test"}})
	target, err := p.prepareHandoff(fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	fixture.target = target
	if !p.v2() {
		fixture.target.Session = "ses_fixture_v1"
	}
	return p, fixture
}

func TestHandoffDoesNotRetryLostCreationOrPromptReceipts(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprint(protocol, after), func(t *testing.T) {
				p, f := newHandoffFixture(t, protocol)
				ctx := context.Background()
				planned, _ := p.prepareHandoff(f.spec)
				client := p.client
				origin := client.Transport
				if origin == nil {
					origin = http.DefaultTransport
				}
				drop := &handoffDropTransport{base: origin, after: after, match: func(r *http.Request) bool {
					return r.Method == "POST" && !strings.Contains(r.URL.Path, "prompt")
				}}
				wrapped := *client
				wrapped.Transport = drop
				p.client = &wrapped
				if _, err := p.createHandoff(ctx, f.spec, planned); !errors.Is(err, errHandoffUncertain) {
					t.Fatalf("create drop %v", err)
				}
				p.client = client
				recovered, err := p.recoverHandoffSession(ctx, f.spec, planned)
				if !after {
					if !errors.Is(err, errHandoffUncertain) || f.creates != 0 {
						t.Fatalf("missing create recovered or reissued: %v count %d", err, f.creates)
					}
					recovered, err = p.createHandoff(ctx, f.spec, planned) // explicit controlled first attempt for the next case.
				}
				if err != nil || recovered.Session == "" || f.creates != 1 {
					t.Fatalf("recovery %+v err=%v creates=%d", recovered, err, f.creates)
				}
				drop.match = func(r *http.Request) bool { return r.Method == "POST" && strings.Contains(r.URL.Path, "prompt") }
				p.client = &wrapped
				if _, err := p.sendHandoff(ctx, f.spec, recovered); !errors.Is(err, errHandoffUncertain) {
					t.Fatalf("prompt drop %v", err)
				}
				p.client = client
				observation, err := p.observeHandoff(ctx, f.spec, recovered)
				if err != nil || observation.Accepted != after || f.sends != map[bool]int{true: 1, false: 0}[after] {
					t.Fatalf("ambiguity recovery %+v err=%v sends=%d", observation, err, f.sends)
				}
				if after && (observation.Result == nil || observation.Result.ID != "msg_result") {
					t.Fatalf("missing original Native result %+v", observation)
				}
			})
		}
	}
}

func TestHandoffQueuedReceiptRecoveryEpochAndScope(t *testing.T) {
	p, f := newHandoffFixture(t, "v2")
	ctx := context.Background()
	f.queued = true
	created, err := p.createHandoff(ctx, f.spec, f.target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.sendHandoff(ctx, f.spec, created); err != nil {
		t.Fatal(err)
	}
	read, err := p.observeHandoff(ctx, f.spec, created)
	if err != nil || !read.Accepted || read.State != handoffQueued {
		t.Fatalf("queue %+v %v", read, err)
	}
	p.epoch = "restarted"
	if _, err = p.sendHandoff(ctx, f.spec, created); !errors.Is(err, errHandoffStale) {
		t.Fatalf("stale mutation %v", err)
	}
	f.mu.Lock()
	f.reorder = true
	f.mu.Unlock()
	read, err = p.observeHandoff(ctx, f.spec, created)
	if err != nil || read.State != handoffSucceeded || read.Result == nil || read.Target.Epoch != p.epoch || f.sends != 1 {
		t.Fatalf("dequeue reordered or epoch recovery lost %+v %v", read, err)
	}
	f.mu.Lock()
	f.moved = true
	f.mu.Unlock()
	if _, err = p.observeHandoff(ctx, f.spec, created); !errors.Is(err, errHandoffScope) {
		t.Fatalf("moved Native child accepted %v", err)
	}
	old := p.workspace
	if err = os.Rename(old, filepath.Join(filepath.Dir(old), "moved-fixture")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err = p.recoverHandoffSession(ctx, f.spec, created); !errors.Is(err, errHandoffScope) {
		t.Fatalf("workspace inode replacement accepted %v", err)
	}
}

func TestHandoffCancelScopesExactInboxAndFailsClosedOffline(t *testing.T) {
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			p, f := newHandoffFixture(t, protocol)
			f.queued, f.active = true, true
			ctx := context.Background()
			planned, _ := p.prepareHandoff(f.spec)
			created, err := p.createHandoff(ctx, f.spec, planned)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.sendHandoff(ctx, f.spec, created); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			f.unrelated = true
			f.mu.Unlock()
			if _, err = p.cancelHandoff(ctx, f.spec, created); !errors.Is(err, errHandoffScope) || f.interrupts != 0 {
				t.Fatalf("interrupted unrelated conversation %v", err)
			}
			f.mu.Lock()
			f.unrelated = false
			f.mu.Unlock()
			ack, err := p.cancelHandoff(ctx, f.spec, created)
			if err != nil || !ack.Requested || f.interrupts != 1 || p.v2() && (f.clears != 1 || !ack.Interrupted) {
				t.Fatalf("cancel ack %+v err=%v", ack, err)
			}
			p.exited = make(chan struct{})
			close(p.exited)
			if _, err = p.observeHandoff(ctx, f.spec, created); !errors.Is(err, errHandoffUncertain) {
				t.Fatalf("offline wrongly confirmed %v", err)
			}
			if _, err = p.cancelHandoff(ctx, f.spec, created); !errors.Is(err, errHandoffUncertain) || f.interrupts != 1 {
				t.Fatalf("offline cancel wrongly confirmed %v", err)
			}
		})
	}
}
