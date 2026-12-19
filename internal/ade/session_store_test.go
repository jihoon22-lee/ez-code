package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreSwitchKeepsSharedRowsAndRejectsStaleClients(t *testing.T) {
	f := newSharedFixture(t)
	ctx := context.Background()
	cfg := Config{ID: "v2", Protocol: protocolOpenCodeV2, Profile: t.TempDir()}
	open := func(path string) Session {
		cfg.SessionPath = path
		if err := f.s.bindStore(ctx, &cfg); err != nil {
			t.Fatal(err)
		}
		f.s.providers[cfg.ID] = inactiveProvider(cfg)
		row := Session{Key: "v2~a", Native: "a", Provider: "v2", StorageScope: cfg.storageScope, storageProfile: cfg.storageKey()}
		f.s.sessions[row.Key] = row
		return row
	}
	pathA, pathB := filepath.Join(cfg.Profile, "a.db"), filepath.Join(cfg.Profile, "b.db")
	first := open(pathA)
	if first.storedKey() != first.Key {
		t.Fatal("the original store lost its historical keys")
	}
	f.put("/api/sessions/v2~a/draft", obj{"text": "first"})
	f.put("/api/sessions/v2~a/pin", obj{"pinned": true})
	second := open(pathB)
	if second.StorageScope == "" || second.Key != first.Key {
		t.Fatal("expected independent internal ownership with stable public key")
	}
	if got := f.list(); len(got.Drafts)+len(got.Pins) != 0 {
		t.Fatal("cross-store shared rows")
	}
	req := httptest.NewRequest("PUT", "/api/sessions/v2~a/draft", strings.NewReader("{\"text\":\"late\"}"))
	req.Header.Set("X-Ez-Session-Store", "v1:")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || rec.Header().Get(errorCodeHeader) != codeSessionStoreChanged {
		t.Fatalf("stale PUT returned %d", rec.Code)
	}
	f.put("/api/sessions/v2~a/draft", obj{"text": "second"})
	got := f.list()
	if len(got.Drafts) != 1 || got.Drafts[0].Session != second.Key || got.Drafts[0].Text != "second" {
		t.Fatalf("second store: %+v", got)
	}
	if err := f.s.purgeSession(ctx, second, ""); err != nil {
		t.Fatal(err)
	}
	if got = f.list(); len(got.Drafts) != 0 {
		t.Fatal("second draft not purged")
	}
	open(pathA)
	if got = f.list(); len(got.Drafts) != 1 || got.Drafts[0].Text != "first" || len(got.Pins) != 1 || !got.Pins[0].Pinned {
		t.Fatalf("first store after purge: %+v", got)
	}
	if open(pathB).storedKey() != second.storedKey() {
		t.Fatal("second store id changed")
	}
}

func TestStoreLegacyBackupAndAssignment(t *testing.T) {
	for _, tc := range []struct {
		name     string
		profiles []string
		adopt    bool
	}{
		{"no proof", nil, false}, {"matching", []string{"current"}, true}, {"other", []string{"other"}, false}, {"conflict", []string{"current", "other"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, root := storeFixture(t)
			cfg := Config{ID: "v2", Protocol: protocolOpenCodeV2, Profile: t.TempDir()}
			ctx := context.Background()
			if err := s.backupLegacyStores(ctx); err != nil || len(storeBackups(root)) != 0 {
				t.Fatalf("backup on empty DB: %v", err)
			}
			if _, _, err := s.registry.writeShared(ctx, sharedDrafts, "v2~a", "retained", false); err != nil {
				t.Fatal(err)
			}
			for _, profile := range tc.profiles {
				if profile == "current" {
					profile = cfg.storageKey()
				}
				if _, err := s.registry.db.Exec("INSERT INTO provider_summary(id,profile,observed,sessions) VALUES(?,?,1,'[]')", cfg.ID, profile); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.backupLegacyStores(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.bindStore(ctx, &cfg); err != nil {
				t.Fatal(err)
			}
			if (cfg.storageScope == "") != tc.adopt {
				t.Fatalf("incorrect legacy ownership: %q", cfg.storageScope)
			}
			if err := s.backupLegacyStores(ctx); err != nil || len(storeBackups(root)) != 1 {
				t.Fatalf("expected one pre-migration backup: %v", err)
			}
			if rows, err := s.registry.listShared(ctx, sharedDrafts, ""); err != nil || len(rows) != 1 || rows[0].Value != "retained" {
				t.Fatalf("original rows changed: %v %v", rows, err)
			}
		})
	}
}

func TestStoreSwapNeverReplaysPreviousQueueOrSchedule(t *testing.T) {
	f := newScheduleFixture(t)
	schedules := []schedule{f.create(t, sessionSchedule(nil)), f.create(t, newSessionSchedule(nil))}
	f.insertFor(t, queueID(1), "waiting", f.queueFixture.row.Key, "proj", "ws")
	f.p.storageScope = "different-store"
	row := f.queueFixture.row
	row.StorageScope = f.p.storageScope
	f.s.sessions[row.Key] = row
	ctx := context.Background()
	for _, sc := range schedules {
		if code, unsure := f.c.placeGone(ctx, sc); code != goneStorage || unsure {
			t.Fatalf("storage not detected: %s, unsure=%v", code, unsure)
		}
		if _, failure := f.c.target(ctx, sc); failure == nil || !failure.disable || failure.code != http.StatusConflict {
			t.Fatalf("target followed another store: %+v", failure)
		}
	}
	for _, q := range f.queueRows(t) {
		f.s.drainQueueItem(ctx, f.db, q)
	}
	if len(f.opened()) != 0 || f.native.writes != 0 || f.state(t, queueID(1)) != "waiting" {
		t.Fatal("previous store's queued input was touched")
	}
	created := f.create(t, sessionSchedule(nil))
	if saved := f.row(t, created.ID); saved.storageScope != row.StorageScope {
		t.Fatal("new schedule lost storage binding")
	}
}

func TestStoreAdapterDeletionAndRename(t *testing.T) {
	for _, protocol := range []string{protocolPiRPC, protocolOMPACP} {
		t.Run(protocol, func(t *testing.T) {
			s, _ := storeFixture(t)
			cfg := Config{ID: "adapter", Protocol: protocol, Profile: t.TempDir(), SessionPath: t.TempDir(), storageScope: "scope"}
			dir := t.TempDir()
			file := filepath.Join(cfg.SessionPath, "id.jsonl")
			seed := func(id, cwd string) {
				raw, _ := json.Marshal(obj{"type": "session", "version": 3, "id": id, "cwd": cwd})
				if protocol == protocolOMPACP {
					raw = append([]byte("{\"type\":\"title\",\"v\":1,\"title\":\"title\"}\n"), raw...)
				}
				if err := os.WriteFile(file, append(raw, '\n'), 0600); err != nil {
					t.Fatal(err)
				}
			}
			seed("id", dir)
			open := func() *http.ServeMux {
				broker := &surfaceBroker{state: s}
				if protocol == protocolPiRPC {
					a := &piRPCAdapter{cfg: cfg, hub: newProviderSSEHub(), attn: newPendingAttentionStore(), sessions: map[string]*piSessionState{"id": {Directory: dir, ID: "id", FilePath: file}}}
					if err := a.store.open(cfg, broker); err != nil {
						t.Fatal(err)
					}
					a.buildRoutes()
					return a.mux
				}
				a := &ompACPAdapter{cfg: cfg, hub: newProviderSSEHub(), attn: newPendingAttentionStore(), sessions: map[string]*ompSessionState{"id": {Directory: dir, ID: "id", FilePath: file}}}
				if err := a.store.open(cfg, broker); err != nil {
					t.Fatal(err)
				}
				a.buildRoutes()
				return a.mux
			}
			mux := open()
			send := func(method, body string, want int) string {
				t.Helper()
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/session/id", strings.NewReader(body)))
				if rec.Code != want {
					t.Fatalf("%s returned %d: %s", method, rec.Code, rec.Body)
				}
				return rec.Body.String()
			}
			send("PATCH", "{\"title\":\"remember me\"}", 200)
			mux = open()
			if !strings.Contains(send("GET", "", 200), "remember me") {
				t.Fatal("lost title on restart")
			}
			for _, bad := range [][2]string{{"different", dir}, {"id", t.TempDir()}} {
				seed(bad[0], bad[1])
				send("DELETE", "", 502)
				if _, err := os.Stat(file); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(send("GET", "", 200), "remember me") {
					t.Fatal("removed in-memory state after a failed delete")
				}
			}
			seed("id", dir)
			send("DELETE", "", 204)
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatal("file still exists")
			}
			send("GET", "", 404)
			if err := removeAgentHistory(cfg.SessionPath, "id", dir, file); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStoreUsageStaysWithItsOriginalSession(t *testing.T) {
	s, mux := usageQueryState(t)
	key := "provider~ses_other"
	query := "/api/usage/summary?from=2026-03-01&to=2026-03-03&project=other"
	selectStore := func(scope string, want int64) {
		t.Helper()
		s.providers["provider"].storageScope = scope
		row := s.sessions[key]
		row.StorageScope = scope
		s.sessions[key] = row
		var out usageTestSummary
		usageGET(t, mux, query, 200, &out)
		if out.Totals.Total != want {
			t.Fatalf("store %q returned %d tokens, want %d", scope, out.Totals.Total, want)
		}
	}
	original := turnTotal(40) + turnTotal(50)
	selectStore("", original)
	selectStore("alternate", 0)
	other, _ := nativeUsageRecord(usageItem("o1", ms("2026-03-03T01:00:00Z"), 200))
	if err := s.usage.save(context.Background(), s.sessions[key], nil, []usageRecord{other}); err != nil {
		t.Fatal(err)
	}
	selectStore("alternate", turnTotal(200))
	selectStore("", original)
	selectStore("alternate", turnTotal(200))
}

func TestStorePurgePreservesOtherProfileReceipts(t *testing.T) {
	f := newPurgeFixture(t)
	row := f.session("ses_1")
	f.exec("INSERT INTO attention_delivery(provider,profile,session,kind,request) VALUES(?,'other',?,'question','same')", row.Provider, row.Key)
	f.exec("INSERT INTO execution_summary(id,profile,session,items) VALUES(?,'other',?,'[]')", row.Provider, row.Key)
	if err := f.s.purgeSession(context.Background(), row, ""); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"attention_delivery", "execution_summary"} {
		var profile string
		if err := f.s.registry.db.QueryRow("SELECT profile FROM "+table+" WHERE session=?", row.Key).Scan(&profile); err != nil || profile != "other" {
			t.Fatalf("%s: %q %v", table, profile, err)
		}
	}
}
