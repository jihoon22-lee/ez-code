package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
)

func TestSearchResumesUnreadHistoryAcrossRestart(t *testing.T) {
	var requested []string
	s, _ := historyTestState(t, "v2", func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("cursor")
		requested = append(requested, cursor)
		page := []obj{{"id": "msg_old", "type": "user", "text": "earliest marker"}}
		next := obj{}
		if cursor == "" {
			page = nil
			for i := range maxHistoryLimit {
				page = append(page, obj{"id": fmt.Sprintf("msg_%d", i), "type": "user", "text": "common marker"})
			}
			next["next"] = "old-page"
		}
		json.NewEncoder(w).Encode(obj{"data": page, "cursor": next})
	})
	dbPath := filepath.Join(t.TempDir(), "registry.db")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite3", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		applyTestStoreSchema(t, db)
		idx, err := initMessageSearchIndex(db)
		if err != nil {
			t.Fatal(err)
		}
		s.searchIndex = idx
		return db
	}
	ctx := context.Background()
	key := "provider~ses_one"
	db := open()
	if !s.indexSessionPage(ctx, key, indexProgress{}, map[string]indexVisit{}) {
		t.Fatal("first page not indexed")
	}
	db.Close()
	db = open()
	defer db.Close()
	progress, err := s.searchIndex.loadProgress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	prev := progress[key]
	if prev.Cursor.Native != "old-page" || prev.Complete {
		t.Fatal(prev)
	}
	if !s.indexSessionPage(ctx, key, prev, map[string]indexVisit{}) {
		t.Fatal("restarted worker made no progress")
	}
	hits, _, err := s.searchIndex.search(ctx, "earliest", 10, map[string]string{key: prev.Owner})
	if err != nil || len(hits) != 1 || len(requested) != 2 || requested[1] != "old-page" {
		t.Fatal(hits, requested, err)
	}
	delete(s.projects, "one")
	if s.indexSessionPage(ctx, key, prev, map[string]indexVisit{}) || len(requested) != 2 {
		t.Fatal("unregistered workspace re-read")
	}
}

func TestSearchRebuildsTermsFromAnUntaggedDatabase(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	applyTestStoreSchema(t, db)
	idx, err := initMessageSearchIndex(db)
	if err != nil {
		t.Fatal(err)
	}
	row := Session{Key: "session-a", Project: "project-a"}
	ctx := context.Background()
	progress := indexProgress{Owner: "owned", Complete: true}
	msg := historyMessage{ID: "one", Role: "user", Text: "cold archive"}
	idx.useFTS = false
	if err = idx.savePage(ctx, row, progress, true, []historyMessage{msg}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE message_search_backend SET terms_current=0"); err != nil {
		t.Fatal(err)
	}
	applyTestStoreSchema(t, db)
	idx, err = initMessageSearchIndex(db)
	if err != nil {
		t.Fatal(err)
	}
	if !idx.useFTS {
		return
	}
	check := func(terms string, want int) {
		t.Helper()
		var count int
		err := db.QueryRow("SELECT count(*) FROM message_search_terms WHERE message_search_terms MATCH ?", terms).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("%s: %d, %v", terms, count, err)
		}
	}
	check("archive", 1)
	msg.Text = "replacement"
	if err = idx.savePage(ctx, row, progress, false, []historyMessage{msg}); err != nil {
		t.Fatal(err)
	}
	check("archive", 0)
	check("replacement", 1)
	if err = idx.savePage(ctx, row, progress, true, nil); err != nil {
		t.Fatal(err)
	}
	check("replacement", 0)
}
