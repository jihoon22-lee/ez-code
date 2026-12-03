package ade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
		if strings.Contains(text, "Native handoff approved") {
			calls.Add(1)
		} else {
			t.Errorf("unexpected model input role sequence")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i, delta := range []obj{{"role": "assistant"}, {"content": result}, {}} {
			var finish any
			if i == 2 {
				finish = "stop"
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
		providers[c.Protocol] = provider.inWorkspace("project-actual-handoff", workspace)
	}
	for i, pair := range [][2]string{{"v1", "v2"}, {"v2", "v1"}} {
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
		originMessages, err := source.messages(ctx, str(origin["id"]))
		if err != nil || len(originMessages) != 0 {
			t.Fatalf("source session mutated during delivery: %d %v", len(originMessages), err)
		}
		t.Logf("%s to %s: lost receipts recovered, %s, one model call", source.Protocol, target.Protocol, outcome.State)
	}
	for index, protocol := range []string{"v1", "v2"} {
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
