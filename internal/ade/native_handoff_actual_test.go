package ade

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type handoffDropTransport struct {
	base  http.RoundTripper
	match func(*http.Request) bool
	after bool
	calls atomic.Int32
}

func (d *handoffDropTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !d.match(r) {
		return d.base.RoundTrip(r)
	}
	d.calls.Add(1)
	if d.after {
		v, err := d.base.RoundTrip(r)
		if err != nil {
			return v, err
		}
		_ = v.Body.Close()
	}
	return nil, io.ErrUnexpectedEOF
}

func waitHandoffActual(t *testing.T, p *Provider, ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) nativeHandoffObservation {
	t.Helper()
	var outcome nativeHandoffObservation
	var err error
	stop := time.Now().Add(12 * time.Second)
	for time.Now().Before(stop) {
		outcome, err = p.observeHandoff(ctx, spec, target)
		if err == nil && (outcome.State == handoffResultReady || outcome.State == handoffSucceeded) {
			return outcome
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("%s handoff result state=%+v err=%v", p.ID, outcome, err)
	return outcome
}

// Read only this fixture's Native durable cursor. Live text deltas still come
// from the Provider stream, and are deliberately not required in this log.
func verifySessionLog(t *testing.T, p *Provider, session string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := "/api/experimental/session/" + url.PathEscape(session) + "/log"
	open := func(query string) *bufio.Scanner {
		res, err := p.request(ctx, http.MethodGet, path+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatal("expected SSE log")
		}
		scanner := bufio.NewScanner(res.Body)
		scanner.Buffer(make([]byte, 4096), 4<<20)
		return scanner
	}
	next := func(scan *bufio.Scanner) obj {
		for scan.Scan() {
			line, ok := strings.CutPrefix(scan.Text(), "data:")
			if !ok {
				continue
			}
			var value obj
			if err := json.Unmarshal([]byte(line), &value); err != nil {
				t.Fatal(err)
			}
			return value
		}
		if err := scan.Err(); err != nil {
			t.Fatal(err)
		}
		return nil
	}
	replay := open("?follow=false")
	last := -1
	types := map[string]bool{}
	for item := next(replay); item != nil; item = next(replay) {
		if item["type"] == "log.synced" {
			continue
		}
		d := object(item["durable"])
		seq, ok := d["seq"].(float64)
		if !ok || d["aggregateID"] != session || int(seq) <= last {
			t.Fatalf("invalid %s durable sequence, type=%s", p.Version, item["type"])
		}
		last = int(seq)
		types[str(item["type"])] = true
	}
	if types["session.text.delta"] {
		t.Fatal("unexpected durable text delta")
	}
	t.Logf("%s stored event types: %v, last durable seq %d", p.Version, types, last)
	live := open("?follow=true&after=" + strconv.Itoa(max(last, 0)))
	if item := next(live); item["type"] != "log.synced" {
		t.Fatalf("%s cursor did not resume at the synced marker: %v", p.Version, item["type"])
	}
	if _, err := p.call(ctx, http.MethodPatch, p.sessionPath(session), obj{"title": "Verified durable follow"}); err != nil {
		t.Fatal(err)
	}
	if last < 0 {
		for live.Scan() {
			if strings.HasPrefix(live.Text(), "data:") {
				t.Fatal("unexpected live durable item with persistence disabled")
			}
		}
		if !errors.Is(live.Err(), context.DeadlineExceeded) {
			t.Fatalf("follow closed prematurely: %v", live.Err())
		}
		return
	}
	item := next(live)
	if item["type"] != "session.renamed" || object(item["durable"])["aggregateID"] != session {
		t.Fatalf("%s live follow type=%v", p.Version, item["type"])
	}
}

func verifyNativeJob(t *testing.T, p *Provider, cancelled <-chan string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	session, err := p.create(ctx, "Disposable job fixture", "build", "demo/demo")
	if err != nil {
		t.Fatal(err)
	}
	id := str(session["id"])
	path := "/api/experimental/job?sessionID=" + url.QueryEscape(id)
	if p.Version == "2.2.5" {
		if _, err := p.call(ctx, "GET", path, nil); nativeStatus(err) != 404 {
			t.Fatalf("unexpected job endpoint: %v", err)
		}
		return
	}
	_, err = p.call(ctx, "PATCH", p.sessionPath(id), obj{"permissions": []obj{{"action": "shell", "effect": "allow", "resource": "*"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = p.prompt(ctx, id, "Disposable background job", "build", "demo/demo"); err != nil {
		t.Fatal(err)
	}
	jobID := ""

	for ctx.Err() == nil {
		v, err := p.call(ctx, "GET", path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range rows(p.unwrap(v)) {
			job := object(value)

			if job["sessionID"] != id || job["kind"] != "shell" {
				continue
			}
			if jobID != "" && job["id"] == jobID && job["status"] == "cancelled" {
				return
			}
			if jobID == "" && job["status"] == "running" {
				jobID = str(job["id"])
				if _, err := p.call(ctx, "POST", "/api/experimental/job/"+url.PathEscape(jobID)+"/cancel", nil); err != nil {
					t.Fatal(err)
				}
			}
		}
		select {
		case result := <-cancelled:
			if jobID == "" || !strings.Contains(result, `id="`+jobID+`"`) {
				t.Fatal("wrong cancelled job result")
			}
			return
		case <-time.After(40 * time.Millisecond):
		}
	}
	t.Fatal("fixture job did not reach cancelled")
}

func TestActualPinnedNativeHandoffBothDirections(t *testing.T) {
	root := os.Getenv("EZ_HANDOFF_REAL_ROOT")
	if root == "" {
		t.Skip("requires a disposable pinned Native profile fixture")
	}
	live, _ := os.UserHomeDir()
	if !filepath.IsAbs(root) || root == filepath.Join(live, ".local/share/ez-code-dev") {
		t.Fatal("handoff probe needs a private fixture")
	}
	raw, err := os.ReadFile(filepath.Join(root, "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var configs []Config
	if err = json.Unmarshal(raw, &configs); err != nil {
		t.Fatal(err)
	}
	workspace := Workspace{ID: "workspace-actual-handoff", Directory: filepath.Join(root, "test-workspaces/demo")}
	const result = "The reviewed Native handoff was completed."
	var calls, blockingCalls atomic.Int32
	cancelled := make(chan string, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []obj
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		text := ""
		for _, msg := range body.Messages {
			if msg["role"] == "user" {
				text = fmt.Sprint(msg["content"])
			}
		}
		if strings.Contains(text, "Cancellation fixture") {
			blockingCalls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, ": waiting for Native cancellation\n\n")
			_ = http.NewResponseController(w).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(20 * time.Second):
				t.Error("Native did not cancel the blocked model request")
			}
			return
		}
		delta := obj{"content": result}
		reason := "stop"
		if strings.Contains(text, "Disposable background job") {
			if body.Messages[len(body.Messages)-1]["role"] != "tool" {
				reason = "tool_calls"
				delta = obj{"tool_calls": []obj{{"index": 0, "id": "call_job_fixture", "type": "function", "function": obj{"name": "shell", "arguments": `{"command":"sleep 30","background":true}`}}}}
			}
		} else if strings.Contains(text, `<background-result kind="shell"`) && strings.Contains(text, `state="cancelled"`) {
			select {
			case cancelled <- text:
			default:
			}
		} else if strings.Contains(text, "Native handoff approved") {
			calls.Add(1)
		} else {
			t.Error("unexpected fixture input")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i, delta := range []obj{{"role": "assistant"}, delta, {}} {
			var finish any
			if i == 2 {
				finish = reason
			}
			chunk := obj{"id": "chatcmpl-handoff-fixture", "object": "chat.completion.chunk",
				"model": body.Model, "created": 1, "choices": []obj{{"index": 0, "delta": delta, "finish_reason": finish}}}
			data, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	providers := map[string]*Provider{}
	for _, c := range configs {
		if c.Profile == "" || !strings.HasPrefix(c.Profile, root+"/profiles/") {
			t.Fatalf("non-fixture profile %v", c.ID)
		}
		provider, err := startProvider(ctx, c, workspace.Directory, model.URL+"/v1", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func(p *Provider) { cancel(); <-p.exited }(provider)
		ready := time.Now().Add(30 * time.Second)
		for {
			catalog, err := provider.discoverChoices(ctx)
			if err == nil && slices.Contains(catalog.agents, "build") && slices.Contains(catalog.models, "demo/demo") {
				provider.catalog.Store(catalog)
				break
			}
			if time.Now().After(ready) {
				t.Fatalf("missing Native choices for %s: %+v %v", c.ID, catalog, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		providers[c.ID] = provider.inWorkspace("project-actual-handoff", workspace)
	}
	if len(configs) != 2 {
		t.Fatal("requires two providers")
	}
	for i, pair := range [][2]string{{configs[0].ID, configs[1].ID}, {configs[1].ID, configs[0].ID}} {
		source, target := providers[pair[0]], providers[pair[1]]
		origin, err := source.create(ctx, "Source approved workflow", "build", "demo/demo")
		if err != nil {
			t.Fatal(err)
		}
		spec := nativeHandoffSpec{TaskID: fmt.Sprintf("actual-handoff-%d", i), Title: "Native handoff child", Agent: "build",
			Model: "demo/demo", Text: "Native handoff approved. Use only the reviewed context.", IntentAt: time.Now().UnixMilli()}
		planned, err := target.prepareHandoff(spec)
		if err != nil {
			t.Fatal(err)
		}

		// Lose the create response after Native handled it. Recover by exact ID
		// on V2 and by in-scope opaque metadata on V1.
		base := target.client
		dropCreate := &handoffDropTransport{base: base.Transport, after: true, match: func(r *http.Request) bool {
			return r.Method == "POST" && (r.URL.Path == "/session" || r.URL.Path == "/api/session")
		}}
		dropped := *base
		dropped.Transport = dropCreate
		target.client = &dropped
		if _, err = target.createHandoff(ctx, spec, planned); !errors.Is(err, errHandoffUncertain) {
			t.Fatalf("%s create ambiguity %v", target.Protocol, err)
		}
		target.client = base
		planned, err = target.recoverHandoffSession(ctx, spec, planned)
		if err != nil || planned.Session == "" || dropCreate.calls.Load() != 1 {
			t.Fatalf("%s recovery %+v %v", target.Protocol, planned, err)
		}

		// Lose the Native prompt response after acceptance. A read-only
		// observation finds delivery and result without any resend.
		dropPrompt := &handoffDropTransport{base: base.Transport, after: true, match: func(r *http.Request) bool {
			return r.Method == "POST" && strings.Contains(r.URL.Path, "/prompt")
		}}
		dropped.Transport = dropPrompt
		target.client = &dropped
		if _, err = target.sendHandoff(ctx, spec, planned); !errors.Is(err, errHandoffUncertain) {
			t.Fatalf("%s prompt ambiguity %v", target.Protocol, err)
		}
		target.client = base
		outcome := waitHandoffActual(t, target, ctx, spec, planned)
		if !outcome.Accepted || outcome.Result == nil || outcome.Result.Text != result ||
			dropPrompt.calls.Load() != 1 || calls.Load() != int32(i+1) {
			t.Fatalf("%s wrong committed handoff result %+v count=%d", target.Protocol, outcome, calls.Load())
		}
		if _, err := target.sendHandoff(ctx, spec, planned); err != nil || calls.Load() != int32(i+1) {
			t.Fatalf("%s accepted prompt was not deduplicated: %v count=%d", target.Protocol, err, calls.Load())
		}
		if target.v2() {
			verifySessionLog(t, target, planned.Session)
			verifyNativeJob(t, target, cancelled)
		}
		originMessages, err := source.messages(ctx, str(origin["id"]))
		if err != nil || len(originMessages) != 0 {
			t.Fatalf("source session mutated during delivery: %d %v", len(originMessages), err)
		}
		t.Logf("%s to %s: lost receipts recovered, %s, one model call", source.Version, target.Version, outcome.State)
	}
	for index, protocol := range []string{configs[0].ID, configs[1].ID} {
		target := providers[protocol]
		spec := nativeHandoffSpec{TaskID: "cancellation-" + protocol, Title: "Cancel approved child", Agent: "build",
			Model: "demo/demo", Text: "Cancellation fixture", IntentAt: time.Now().UnixMilli()}
		planned, err := target.prepareHandoff(spec)
		if err != nil {
			t.Fatal(err)
		}
		created, err := target.createHandoff(ctx, spec, planned)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = target.sendHandoff(ctx, spec, created); err != nil {
			t.Fatal(err)
		}
		started := time.Now().Add(8 * time.Second)
		for blockingCalls.Load() <= int32(index) && time.Now().Before(started) {
			time.Sleep(40 * time.Millisecond)
		}
		if blockingCalls.Load() != int32(index+1) {
			t.Fatalf("%s cancellation fixture never invoked the model", protocol)
		}
		if ack, err := target.cancelHandoff(ctx, spec, created); err != nil || !ack.Requested || target.v2() && !ack.Interrupted {
			t.Fatalf("%s cancellation %+v %v", protocol, ack, err)
		}
		settled := time.Now().Add(8 * time.Second)
		for {
			active, err := target.activity(ctx)
			if err == nil && !executing(active[created.Session]) {
				break
			}
			if time.Now().After(settled) {
				t.Fatalf("%s stayed active after cancellation", protocol)
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Logf("%s: native cancellation stopped the approved child", protocol)
	}

	t.Run("ordinary prompt receipts", func(t *testing.T) {
		verifyActualPromptReceipts(t, ctx, providers, &calls)
	})

}
