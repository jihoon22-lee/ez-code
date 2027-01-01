package ade

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type purgeFixture struct {
	t        *testing.T
	s        *State
	p        *Provider
	dir      string
	project  Project
	mux      *http.ServeMux
	mu       sync.Mutex
	deleted  map[string]bool // Native sessions the fake Native no longer has
	answered chan string     // Native session reads, in order
}

// newPurgeFixture opens every table the Daemon creates at startup, registers
// one repository and connects a fake Native holding ses_1 and ses_2.
func newPurgeFixture(t *testing.T) *purgeFixture {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EZ_CODE_INSTANCE_ROOT", root)
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.db.Close() })
	f := &purgeFixture{t: t, s: newState(), dir: initTestGitRepo(t), mux: http.NewServeMux(), deleted: map[string]bool{}, answered: make(chan string, 16)}
	s := f.s
	s.registry = reg
	// The same openers server.go runs, in its order.
	for _, open := range []func() error{
		s.loadReadOnlyReviews, s.loadArchives,
		func() (err error) { s.searchIndex, err = initMessageSearchIndex(reg.db); return },
		func() (err error) { s.usage, err = initUsageLedger(reg.db); return },
		s.initImports,
	} {
		if err := open(); err != nil {
			t.Fatal(err)
		}
	}
	if f.project, err = reg.register("project", f.dir, ""); err != nil {
		t.Fatal(err)
	}
	s.projects[f.project.ID] = f.project

	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, isSession := strings.CutPrefix(r.URL.Path, "/api/session/")
		switch {
		case r.URL.Path == "/api/session/active":
			writeJSON(w, obj{"data": obj{}})
		case r.URL.Path == "/api/permission/request", r.URL.Path == "/api/form":
			writeJSON(w, obj{"data": []obj{}})
		case isSession && r.Method == http.MethodDelete:
			f.mu.Lock()
			f.deleted[id] = true
			f.mu.Unlock()
			writeJSON(w, obj{"data": true})
		case isSession && r.Method == http.MethodGet:
			f.mu.Lock()
			gone := f.deleted[id]
			f.mu.Unlock()
			if gone {
				http.NotFound(w, r)
			} else {
				writeJSON(w, obj{"data": obj{"id": id, "title": "Title of " + id, "location": obj{"directory": f.dir}}})
			}
			f.answered <- id
		default:
			t.Errorf("unexpected Native request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(native.Close)
	f.p = &Provider{Config: Config{ID: "v2", Protocol: "v2", Profile: t.TempDir()}, epoch: "epoch-1", client: native.Client(), address: native.URL, manageSessions: true}
	s.providers[f.p.ID] = f.p
	s.controls = map[string]*providerControl{f.p.ID: {lifecycle: "running"}}
	s.health[f.p.ID] = Health{API: true}
	s.managementRoutes(f.mux, func(w http.ResponseWriter, r *http.Request) (Session, *Provider) {
		s.mu.Lock()
		defer s.mu.Unlock()
		row, ok := s.sessions[r.PathValue("key")]
		if !ok {
			http.NotFound(w, r)
			return row, nil
		}
		return row, f.scoped()
	})
	return f
}

func (f *purgeFixture) scoped() *Provider {
	return f.p.inWorkspace(f.project.ID, f.project.Workspaces[0])
}

func (f *purgeFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.s.registry.db.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

// session tracks a Native session and stores a row for it in every table
// that has one, including rows left by an earlier registration of the path.
func (f *purgeFixture) session(native string) Session {
	f.t.Helper()
	ctx := context.Background()
	ws := f.project.Workspaces[0]
	row := Session{storageProfile: f.p.storageKey(), Key: f.p.ID + "~" + native, Native: native, Provider: f.p.ID, Project: f.project.ID, Workspace: ws.ID, Title: "Title of " + native, Status: "idle", Attention: Attention{Known: true}}
	f.s.mu.Lock()
	f.s.sessions[row.Key] = row
	f.s.mu.Unlock()

	f.s.recordTurnCheckpoint(ctx, row, "msg_"+native, "prompt")
	tree := strings.TrimSpace(f.git("rev-parse", "HEAD^{tree}"))
	old := "cp_" + fmt.Sprintf("%024x", len(native)*1000+int(native[len(native)-1]))
	f.exec("INSERT INTO session_checkpoints(id,session,project,workspace,message_id,label,tree_oid,created) VALUES(?,?,?,?,?,?,?,1)", old, row.Key, "old-project", "old-ws", "msg_old", "old", tree)
	f.git("update-ref", checkpointRefPrefix("old-project", "old-ws", row.Key)+old, tree)
	f.s.recordCheckpointFailure(row, "msg_failed_"+native, "prompt", "Git 명령이 실패했습니다")
	f.s.recordMixedRestore(row, old, old, "Git 명령이 실패했습니다")

	tx, err := f.s.registry.db.Begin()
	if err != nil {
		f.t.Fatal(err)
	}
	if err = f.s.searchIndex.writeMessages(tx, row, []historyMessage{{ID: "msg_" + native, Role: "user", Text: "private words of " + native + " " + strings.Repeat("x", searchMessageLimit+64) + " tail_" + native}}, false); err == nil {
		err = tx.Commit()
	}
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec("INSERT INTO agent_history_offsets(file_path,dev,ino,size,mtime_ns,ctime_ns,native,cwd,leaf_id,entries,updated) VALUES(?,1,1,10,1,1,?,'','','[]',1)", "/tmp/"+native+".jsonl", native)
	binding, err := promptBinding(f.scoped(), native)
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec("INSERT INTO message_index_progress(session,owner,updated,cursor,anchor,newest,stop_at,complete) VALUES(?,'',0,'','','','',1)", row.Key)
	f.exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,'hash',?,'accepted')", "request-"+native, binding, "msg_receipt_"+native)
	f.exec("INSERT INTO session_plans(project,workspace,session,revision,items) VALUES(?,?,?,1,'[]'),('old-project','old-ws',?,1,'[]')", row.Project, row.Workspace, row.Key, row.Key)
	f.exec("INSERT INTO shared_values(kind,session,value,revision,updated) VALUES('draft',?,'unsent words',1,1),('pin',?,'1',2,1)", row.Key, row.Key)
	f.exec("INSERT INTO agent_message_links(session,public_id,turn,after_id,digest,sent) VALUES(?,'user','','','hash',1)", row.Key)
	f.exec("INSERT INTO agent_session_settings(session,native,directory,model,mode,thinking,review) VALUES(?,?,'dir','model','mode','high',0)", row.Key, row.Key)
	f.exec("INSERT INTO agent_session_names(session,title) VALUES(?,'renamed')", row.Key)
	f.exec("INSERT INTO claude_drafts VALUES(?,'','',1)", row.Key)
	f.exec("INSERT INTO agent_session_baselines(session,baseline) VALUES(?,'{}')", row.Key)
	f.exec("INSERT INTO a2a_task_state(session,state,since) VALUES(?,'TASK_STATE_COMPLETED',1)", row.Key)
	f.exec("INSERT INTO session_progress(session,seen,run) VALUES(?,1,'{}')", row.Key)
	f.exec("INSERT INTO note_deliveries(session,digest,sent) VALUES(?,'digest',1)", row.Key)
	f.exec("INSERT INTO check_rounds VALUES(?,'tsk_1',1,1,1,1,'',1,'[]',0)", row.Key)
	f.exec("INSERT INTO task_reviews VALUES(?,'place','tsk_1','base',1,'')", row.Key)
	f.exec("INSERT INTO work_openings VALUES(?,'gen','owner','req')", row.Key)
	f.exec("INSERT INTO work_requests VALUES(?,'binding','tsk_1','',?,'ws',0)", "req-"+native, row.Key)
	f.exec("INSERT INTO session_resume VALUES(?,1,1,'sch_1')", row.Key)
	f.exec("INSERT INTO session_own_writes VALUES(?,1,2,3)", row.Key)
	f.exec("INSERT INTO session_roles(session,name,text,sent) VALUES(?,'role','be brief',1)", row.Key)
	f.exec("INSERT INTO task_links(item,kind,target,label,role,created,heard) VALUES('tsk_1','session',?,'','',1,1)", row.Key)
	f.exec("INSERT INTO task_history(item,at,actor,session,kind,detail) VALUES('tsk_1',1,'agent',?,'comment','{}')", row.Key)
	f.exec("INSERT INTO boundary_grants(id,session,origin,project,workspace,target,action,pattern,created) VALUES(?,?,?,?,?,'other','external_directory','/elsewhere/*',1)", "bg_"+native, row.Key, row.Key, row.Project, row.Workspace)
	f.exec("INSERT INTO auto_answers VALUES(?,'msg','call','per','access',1)", row.Key)
	f.s.projectScope.grants[row.Key] = []boundaryGrant{{ID: "bg_" + native, Session: row.Key, Action: "external_directory", Pattern: "/elsewhere/*"}}
	f.exec("INSERT INTO generated_surfaces(id,project,workspace,provider,native,epoch,message,call_id,created,document) VALUES(?,?,?,?,?,'e','m','',1,'{}'),(?,'old-project','old-ws',?,?,'e','m','',1,'{}')",
		"surface-"+native, row.Project, row.Workspace, row.Provider, native, "surface-old-"+native, row.Provider, native)
	f.exec("INSERT INTO execution_summary(id,profile,session,items) VALUES(?,?,?,'[]')", row.Provider, f.p.Profile, row.Key)
	f.exec("INSERT INTO attention_delivery(provider,profile,session,kind,request) VALUES(?,?,?,'question','req')", row.Provider, f.p.Profile, row.Key)
	f.exec("INSERT INTO import_sessions(workspace,provider,native) VALUES(?,?,?)", ws.ID, row.Provider, native)
	f.exec("INSERT INTO usage_sessions(session,project,workspace,provider,native) VALUES(?,?,?,?,?)", row.Key, row.Project, row.Workspace, row.Provider, native)
	f.exec("INSERT INTO usage_ledger(session,message_id,project,workspace,provider,native,created) VALUES(?,'msg',?,?,?,?,1)", row.Key, row.Project, row.Workspace, row.Provider, native)
	if err = f.s.archiveSession(ctx, row, true); err != nil {
		f.t.Fatal(err)
	}
	if err = f.s.reserveReview(ctx, archiveKey{row.Project, row.Workspace, row.Key}); err != nil {
		f.t.Fatal(err)
	}
	f.s.mu.Lock()
	f.s.deliveries[attentionKey{Session: row.Key, Kind: "question", ID: "req"}] = "uncertain"
	if f.s.imports.filters[ws.ID] == nil {
		f.s.imports.filters[ws.ID] = importFilter{}
	}
	f.s.imports.filters[ws.ID].allow(row.Provider, native)
	f.s.mu.Unlock()
	return row
}

func (f *purgeFixture) git(args ...string) string {
	f.t.Helper()
	out, err := readGit(context.Background(), f.dir, 64<<10, args...)
	if err != nil {
		f.t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// stored counts the rows and refs of a session, by table.
func (f *purgeFixture) stored(row Session) map[string]int {
	f.t.Helper()
	counts := map[string]int{}
	binding, err := promptBinding(f.scoped(), row.Native)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, table := range append(slices.Clone(purgedSessionTables),
		struct{ name, where string }{"usage_ledger", "session=:key"}, struct{ name, where string }{"usage_sessions", "session=:key"},
		struct{ name, where string }{"work_requests", "session=:key"},
		struct{ name, where string }{"task_history", "session=:key"}) {
		var n int
		if err := f.s.registry.db.QueryRow("SELECT count(*) FROM "+table.name+" WHERE "+table.where,
			namedPurgeArgs(row, binding)...).Scan(&n); err != nil {
			f.t.Fatalf("%s: %v", table.name, err)
		}
		counts[table.name] = n
	}
	counts["refs"] = len(strings.Fields(f.git("for-each-ref", "--format=%(refname)", checkpointRefPrefix(row.Project, row.Workspace, row.Key)))) +
		len(strings.Fields(f.git("for-each-ref", "--format=%(refname)", checkpointRefPrefix("old-project", "old-ws", row.Key))))
	if f.s.searchIndex.useFTS {
		var terms int
		if err := f.s.registry.db.QueryRow("SELECT count(*) FROM message_search_terms WHERE message_search_terms MATCH ?", `"`+row.Native+`"`).Scan(&terms); err != nil {
			f.t.Fatal(err)
		}
		counts["message_search_terms"] = terms
		var chunkTerms int
		if err := f.s.registry.db.QueryRow("SELECT count(*) FROM message_chunks_fts WHERE message_chunks_fts MATCH ?", `"tail_`+row.Native+`"`).Scan(&chunkTerms); err != nil {
			f.t.Fatal(err)
		}
		counts["message_chunks_fts"] = chunkTerms
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	for k := range f.s.archives {
		if k.Session == row.Key {
			counts["memory"]++
		}
	}
	for k := range f.s.reviews {
		if k.Session == row.Key {
			counts["memory"]++
		}
	}
	for k := range f.s.deliveries {
		if k.Session == row.Key {
			counts["memory"]++
		}
	}
	if f.s.importAllows(row.Workspace, row.Provider, row.Native) {
		counts["memory"]++
	}
	counts["memory"] += len(f.s.projectScope.applied(row.Key))
	return counts
}

func (f *purgeFixture) expectPurged(row, kept Session) {
	f.t.Helper()
	for name, count := range f.stored(row) {
		if keep := keptSessionTables[name] != ""; keep != (count > 0) {
			f.t.Errorf("deleted session: %s has %d rows or entries", name, count)
		}
	}
	for name, count := range f.stored(kept) {
		if count == 0 && name != "prompt_queue" { // a queued prompt blocks the delete action
			f.t.Errorf("another session lost its %s", name)
		}
	}
}

func (f *purgeFixture) manage(row Session, action, title string) *httptest.ResponseRecorder {
	f.t.Helper()
	body := fmt.Sprintf(`{"project":%q,"workspace":%q,"epoch":%q,"generation":%q,"action":%q,"title":%q}`, row.Project, row.Workspace, f.p.epoch, f.s.generation, action, title)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/sessions/"+row.Key+"/manage", strings.NewReader(body)))
	return rec
}

func TestPermanentSessionDeleteRemovesDerivedRowsAndRefs(t *testing.T) {
	f := newPurgeFixture(t)
	doomed, kept := f.session("ses_1"), f.session("ses_2")
	for name, count := range f.stored(doomed) {
		if count == 0 && name != "prompt_queue" {
			t.Fatalf("fixture stored nothing in %s", name)
		}
	}
	if rec := f.manage(doomed, "delete", "wrong title"); rec.Code != http.StatusConflict {
		t.Fatalf("delete with a wrong title = %d", rec.Code)
	}
	if got := f.stored(doomed)["session_checkpoints"]; got != 2 {
		t.Fatalf("a refused delete removed checkpoints: %d left", got)
	}
	if rec := f.manage(doomed, "delete", doomed.Title); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	f.expectPurged(doomed, kept)
	f.s.mu.Lock()
	_, tracked := f.s.sessions[doomed.Key]
	f.s.mu.Unlock()
	if tracked {
		t.Fatal("deleted session is still tracked")
	}
}

func TestNativeDeletionEventPurgesOnlyAfterTheNativeConfirmsIt(t *testing.T) {
	f := newPurgeFixture(t)
	doomed, kept := f.session("ses_1"), f.session("ses_2")
	event := func(native string) {
		f.s.nativeEvent(context.Background(), f.p, obj{"type": "session.deleted", "data": obj{"info": obj{"id": native, "location": obj{"directory": f.dir}}}})
	}
	wait := func(native string) {
		t.Helper()
		select {
		case got := <-f.answered:
			if got != native {
				t.Fatalf("Native was asked about %s, want %s", got, native)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the Native was not asked whether the session still exists")
		}
	}
	refreshes := make(chan *Provider, 8)
	f.p.refreshRequests = refreshes
	// The event arrives but the Native still has the session: nothing is
	// purged, and its workspace is listed again to put it back.
	event(kept.Native)
	wait(kept.Native)
	select {
	case scope := <-refreshes:
		if scope.workspaceID != kept.Workspace || scope.projectID != kept.Project {
			t.Fatalf("refreshed %s/%s, want %s/%s", scope.projectID, scope.workspaceID, kept.Project, kept.Workspace)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the workspace of the session Native still has was not listed again")
	}
	if got := f.stored(kept); got["session_checkpoints"] != 2 || got["session_messages_index"] != 1 || got["refs"] != 2 {
		t.Fatalf("an unconfirmed deletion purged rows: %v", got)
	}

	f.mu.Lock()
	f.deleted[doomed.Native] = true
	f.mu.Unlock()
	event(doomed.Native)
	wait(doomed.Native)
	deadline := time.Now().Add(5 * time.Second)
	for f.stored(doomed)["refs"] != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	f.expectPurged(doomed, kept)
	select {
	case scope := <-refreshes:
		t.Fatalf("a confirmed deletion listed %s again", scope.workspaceID)
	default:
	}
}

func TestSessionAbsentFromAListKeepsItsStoredRows(t *testing.T) {
	f := newPurgeFixture(t)
	row := f.session("ses_1")
	before := f.stored(row)
	// What a refresh, an unregistration and a provider removal do.
	f.s.mu.Lock()
	f.s.removeSession(row.Key)
	f.s.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	select {
	case native := <-f.answered:
		t.Fatalf("forgetting a session asked the Native about %s", native)
	default:
	}
	if after := f.stored(row); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("rows changed without a deletion:\n%v\n%v", before, after)
	}
}

func TestSearchIndexRowsOfDeletedSessionArePurged(t *testing.T) {
	f := newPurgeFixture(t)
	doomed, kept := f.session("ses_1"), f.session("ses_2")
	f.exec("INSERT INTO prompt_queue(id,session,project,workspace,epoch,generation,text,state,revision,position) VALUES('q1',?,?,?,'e','g','queued words','waiting',1,1)", doomed.Key, doomed.Project, doomed.Workspace)
	binding, err := promptBinding(f.scoped(), doomed.Native)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.purgeSession(context.Background(), doomed, binding); err != nil {
		t.Fatal(err)
	}
	f.expectPurged(doomed, kept)
	hits, _, err := f.s.searchIndex.search(context.Background(), "private words", 10, map[string]string{doomed.Key: "", kept.Key: ""})
	if err != nil || len(hits) != 1 || hits[0].Session != kept.Key {
		t.Fatalf("search after purge = %+v, %v", hits, err)
	}
	// Purging again, or a session that never stored anything, is not an error.
	if err = f.s.purgeSession(context.Background(), doomed, binding); err != nil {
		t.Fatal(err)
	}
	if err = f.s.purgeSession(context.Background(), Session{Key: "v2~ses_none", Native: "ses_none", Provider: "v2"}, ""); err != nil {
		t.Fatal(err)
	}
}

// Every table that names a session is either purged or kept on purpose. A
// table added later fails here until it is put on one of the two lists.
func TestEverySessionKeyedTableIsPurgedOrKeptOnPurpose(t *testing.T) {
	f := newPurgeFixture(t)
	tables, err := f.s.registry.db.Query(`SELECT m.name, group_concat(c.name) FROM sqlite_master m JOIN pragma_table_info(m.name) c
		WHERE m.type='table' AND (c.name IN ('session','native','binding') OR m.name='task_links') GROUP BY m.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer tables.Close()
	found := map[string]bool{}
	for tables.Next() {
		var name, columns string
		if err = tables.Scan(&name, &columns); err != nil {
			t.Fatal(err)
		}
		found[name] = true
		purged := slices.ContainsFunc(purgedSessionTables, func(table struct{ name, where string }) bool { return table.name == name })
		if purged == (keptSessionTables[name] != "") {
			t.Errorf("table %s (%s) must be on exactly one of purgedSessionTables and keptSessionTables", name, columns)
		}
	}
	for _, table := range purgedSessionTables {
		if !found[table.name] {
			t.Errorf("purged table %s does not exist or has no session column", table.name)
		}
	}
	if len(found) < len(purgedSessionTables)+len(keptSessionTables) {
		t.Fatalf("found only %d session-keyed tables", len(found))
	}
}
