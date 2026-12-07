package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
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
	p := &Provider{Config: Config{ID: "one", Protocol: "v2", Profile: t.TempDir()}, projectID: "project", workspaceID: "workspace", workspace: t.TempDir(), epoch: "first", client: native.Client(), address: native.URL}
	file := filepath.Join(t.TempDir(), "receipts.sqlite")
	s := promptTestState(t, file)
	if err := initCheckpoints(s.registry.db); err != nil {
		t.Fatal(err)
	}
	p.workspace = initTestGitRepo(t)
	s.projects[p.projectID] = Project{ID: p.projectID, Workspaces: []Workspace{{ID: p.workspaceID, Directory: p.workspace}}}
	row := Session{Key: "one~ses_1", Native: "ses_1", Project: p.projectID, Workspace: p.workspaceID}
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
	checkpoints, err := s.listCheckpoints(row.Key)
	if err != nil || len(checkpoints) != 1 {
		t.Fatalf("concurrent retry created %d checkpoints: %v", len(checkpoints), err)
	}
	var message string
	if err := s.registry.db.QueryRow("SELECT message_id FROM prompt_receipts WHERE request_id=?", id).Scan(&message); err != nil || checkpoints[0].MessageID != message {
		t.Fatalf("checkpoint did not bind the dispatched Native message: %v", err)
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
