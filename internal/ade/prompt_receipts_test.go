package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func promptTestState(t *testing.T, file string) *State {
	t.Helper()
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if err := initPromptReceipts(db); err != nil {
		t.Fatal(err)
	}
	s := newState()
	s.registry = &projectRegistry{db: db}
	return s
}

func TestPromptReceiptReservationSurvivesConcurrentLostResponses(t *testing.T) {
	var writes atomic.Int32
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writes.Add(1)
			w.WriteHeader(502)
			return
		}
		http.NotFound(w, r)
	}))
	defer native.Close()
	ctx := context.Background()
	p := &Provider{Config: Config{ID: "one", Protocol: "v1", Profile: t.TempDir()}, projectID: "project", workspaceID: "workspace", workspace: t.TempDir(), epoch: "first", client: native.Client(), address: native.URL}
	file := filepath.Join(t.TempDir(), "receipts.sqlite")
	s := promptTestState(t, file)
	row := Session{Key: "one~ses_1", Native: "ses_1"}
	id := token()[:32]
	var concurrent sync.WaitGroup
	for range 8 {
		concurrent.Go(func() {
			r, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello")
			if err != nil || r.Status != "uncertain" {
				t.Errorf("concurrent submit: %+v %v", r, err)
			}
		})
	}
	concurrent.Wait()
	if writes.Load() != 1 {
		t.Fatal("Native writes", writes.Load())
	}
	s = promptTestState(t, file)
	p.epoch = "restarted"
	for _, test := range []struct {
		session, text string
		want          error
	}{{"ses_1", "hello", nil}, {"ses_1", "changed", errPromptConflict}, {"ses_2", "hello", errPromptConflict}} {
		row.Native = test.session
		_, err := s.submitIdentifiedPrompt(ctx, p, row, id, test.text)
		if !errors.Is(err, test.want) {
			t.Fatal(test, err)
		}
	}
	p.workspace = t.TempDir()
	row.Native = "ses_1"
	if _, err := s.submitIdentifiedPrompt(ctx, p, row, id, "hello"); !errors.Is(err, errPromptConflict) {
		t.Fatal("rebound workspace", err)
	}
	if writes.Load() != 1 {
		t.Fatal("Native writes after reopen", writes.Load())
	}
}

func verifyActualPromptReceipts(t *testing.T, ctx context.Context, providers map[string]*Provider, calls *atomic.Int32) {
	const text = "Native handoff approved. Repeat this ordinary prompt intentionally."
	file := filepath.Join(t.TempDir(), "receipts.sqlite")
	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			s := promptTestState(t, file)
			p := *providers[protocol]
			value, err := p.create(ctx, "Ordinary prompt receipt", "build", "demo/demo")
			if err != nil {
				t.Fatal(err)
			}
			row := Session{Native: str(value["id"]), Provider: p.ID, Agent: "build", Model: "demo/demo"}
			row.Key = p.ID + "~" + row.Native
			base := p.client
			dropped := *base
			drop := &handoffDropTransport{base: base.Transport, after: true, match: func(r *http.Request) bool { return r.Method == "POST" && strings.Contains(r.URL.Path, "/prompt") }}
			dropped.Transport = drop
			p.client = &dropped
			before := calls.Load()
			id := token()[:32]
			first, err := s.submitIdentifiedPrompt(ctx, &p, row, id, text)
			if err != nil || first.Status != "uncertain" {
				t.Fatal(first, err)
			}
			// Reopen the durable registry while Native continues. Simulate manual
			// retries with the response-dropping transport still counting writes.
			s = promptTestState(t, file)
			deadline := time.Now().Add(12 * time.Second)
			for {
				got, err := s.submitIdentifiedPrompt(ctx, &p, row, id, text)
				if err != nil {
					t.Fatal(err)
				}
				messages, _ := p.messages(ctx, row.Native)
				if got.Status == "accepted" && len(messages) >= 2 && calls.Load() == before+1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("unsettled %+v messages=%d calls=%d", got, len(messages), calls.Load()-before)
				}
				time.Sleep(50 * time.Millisecond)
			}
			if drop.calls.Load() != 1 {
				t.Fatal("duplicate writes", drop.calls.Load())
			}
			p.client = base
			second, err := s.submitIdentifiedPrompt(ctx, &p, row, token()[:32], text)
			if err != nil || second.Status != "accepted" || second.Message == first.Message {
				t.Fatal(second, err)
			}
			deadline = time.Now().Add(12 * time.Second)
			for {
				messages, _ := p.messages(ctx, row.Native)
				userIDs := map[string]bool{}
				for _, m := range messages {
					if m.Role == "user" && m.Text == text {
						userIDs[m.ID] = true
					}
				}
				if len(userIDs) == 2 && userIDs[first.Message] && userIDs[second.Message] && calls.Load() == before+2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("intentional second prompt: ids=%v calls=%d", userIDs, calls.Load()-before)
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Log("one Native POST after receipt loss and repeated observations; explicit second operation created a distinct user message and model call")
		})
	}
}
