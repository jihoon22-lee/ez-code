package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// queueFixture is one idle session with a queue, a Native that records what
// it is sent, and the session routes the queue panel uses.
type queueFixture struct {
	s      *State
	db     *sql.DB
	p      *Provider
	row    Session
	dir    string
	mux    *http.ServeMux
	native *queueNative
}

type queueNative struct {
	mu       sync.Mutex
	writes   int
	status   int            // answer to a prompt POST; 0 accepts it
	stored   map[string]obj // messages Native holds, by ID
	sessions map[string]bool
	deleted  []string       // sessions deleted, in order
	keeps    bool           // refuses to delete one
	opened   map[string]obj // those opened here, as they were asked for
}

func (n *queueNative) serve(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
	session := parts[0]
	reply := func(value any) { _ = json.NewEncoder(w).Encode(obj{"data": value}) }
	switch {
	case !strings.HasPrefix(r.URL.Path, "/api/session/"):
		http.NotFound(w, r)
	case r.Method == http.MethodGet && len(parts) == 1:
		if !n.sessions[session] {
			http.NotFound(w, r)
			return
		}
		if opened := n.opened[session]; opened != nil {
			reply(opened)
			return
		}
		reply(obj{"id": session})
	case r.Method == http.MethodDelete && len(parts) == 1:
		if !n.sessions[session] {
			http.NotFound(w, r)
			return
		}
		if n.keeps {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		delete(n.sessions, session)
		n.deleted = append(n.deleted, session)
		reply(true)
	case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "message":
		if !n.sessions[session] {
			http.NotFound(w, r)
			return
		}
		items := []any{}
		for _, message := range n.stored {
			if message["sessionID"] == session {
				items = append(items, message)
			}
		}
		reply(items)
	case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "prompt":
		n.writes++
		raw, _ := io.ReadAll(r.Body)
		var body obj
		_ = json.Unmarshal(raw, &body)
		message := obj{"id": body["id"], "sessionID": session, "type": "user", "text": body["text"], "files": body["files"], "payload": obj{"text": body["text"]}}
		if n.status != 0 {
			if n.status == http.StatusBadGateway {
				// The write arrived; only its answer was lost.
				n.stored[str(body["id"])] = message
			}
			w.WriteHeader(n.status)
			return
		}
		n.stored[str(body["id"])] = message
		reply(message)
	case r.Method == http.MethodGet && len(parts) == 3 && parts[1] == "message":
		message, ok := n.stored[parts[2]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		reply(message)
	case r.Method == http.MethodGet && len(parts) == 2 && parts[1] == "inbox":
		reply([]any{})
	default:
		http.NotFound(w, r)
	}
}

func (n *queueNative) sent() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.writes
}

func newQueueFixture(t *testing.T) *queueFixture {
	t.Helper()
	native := &queueNative{stored: map[string]obj{}, sessions: map[string]bool{"s1": true}}
	srv := httptest.NewServer(http.HandlerFunc(native.serve))
	t.Cleanup(srv.Close)
	// The real registry schema: queue, managed worktrees and workspaces.
	registry, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	db := registry.db
	t.Cleanup(func() { db.Close() })
	s := newState()
	lifetime, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	s.lifetime = lifetime
	s.generation = "gen"
	s.registry = registry
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := &Provider{Config: Config{ID: "native", Name: "Native", Protocol: "v2", Profile: t.TempDir()}, address: srv.URL, client: srv.Client(), catalog: new(atomic.Pointer[nativeCatalog]), epoch: "ep"}
	p.catalog.Store(&nativeCatalog{agents: []string{"build"}, listedAgents: []string{"build"}, models: []string{"demo/demo"}})
	s.providers[p.ID] = p
	s.health[p.ID] = Health{API: true, Stream: true}
	s.projects["proj"] = Project{ID: "proj", Directory: dir, Workspaces: []Workspace{{ID: "ws", Directory: dir}}}
	row := Session{Key: "native~s1", Native: "s1", Title: "결제 리팩터링", Provider: p.ID, Project: "proj", Workspace: "ws", Agent: "build", Model: "demo/demo", Status: "idle", Attention: Attention{Known: true}}
	s.sessions[row.Key] = row
	f := &queueFixture{s: s, db: db, p: p, row: row, dir: dir, mux: http.NewServeMux(), native: native}
	s.queueRoutes(f.mux, func(w http.ResponseWriter, r *http.Request) (Session, *Provider) {
		s.mu.Lock()
		defer s.mu.Unlock()
		row, ok := s.sessions[r.PathValue("key")]
		ws, registered := s.projects[row.Project].workspace(row.Workspace)
		prov := s.providers[row.Provider]
		if !ok || !registered || prov == nil {
			http.NotFound(w, r)
			return row, nil
		}
		return row, prov.inWorkspace(row.Project, ws)
	})
	return f
}

func (f *queueFixture) insert(t *testing.T, id, state string) {
	t.Helper()
	f.insertFor(t, id, state, f.row.Key, "proj", "ws")
}

func (f *queueFixture) insertFor(t *testing.T, id, state, session, project, workspace string) {
	t.Helper()
	if _, err := f.db.Exec("INSERT INTO prompt_queue(id,session,project,workspace,epoch,generation,text,state,revision,position) VALUES(?,?,?,?,?,?,?,?,1,(SELECT coalesce(max(position),0)+1 FROM prompt_queue))",
		id, session, project, workspace, "ep", "gen", "다음 단계를 진행해", state); err != nil {
		t.Fatal(err)
	}
}

// item reads a row; ok is false once it is gone.
func (f *queueFixture) item(t *testing.T, id string) (queueItem, bool) {
	t.Helper()
	q, err := scanQueue(f.db.QueryRow("SELECT "+queueColumns+" FROM prompt_queue WHERE id=?", id))
	if err == sql.ErrNoRows {
		return q, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return q, true
}

func (f *queueFixture) state(t *testing.T, id string) string {
	t.Helper()
	q, ok := f.item(t, id)
	if !ok {
		return "gone"
	}
	return q.State
}

// turnEnds is the session's run finishing: it is idle again.
func (f *queueFixture) turnEnds() {
	f.s.mu.Lock()
	delete(f.s.submitting, f.row.Key)
	f.s.mu.Unlock()
}

func (f *queueFixture) drain(t *testing.T, id string) {
	t.Helper()
	if q, ok := f.item(t, id); ok {
		f.s.drainQueueItem(t.Context(), f.db, q)
	}
}

func (f *queueFixture) act(t *testing.T, id, action string) int {
	t.Helper()
	q, _ := f.item(t, id)
	raw, _ := json.Marshal(obj{"id": id, "project": "proj", "workspace": "ws", "epoch": "ep", "generation": "gen", "action": action, "revision": q.Revision, "text": "고친 메시지"})
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/sessions/"+f.row.Key+"/queue", strings.NewReader(string(raw))))
	return w.Code
}

func (f *queueFixture) listed(t *testing.T) []queueItem {
	t.Helper()
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/"+f.row.Key+"/queue", nil))
	var items []queueItem
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("queue list %d: %s", w.Code, w.Body)
	}
	return items
}

func (f *queueFixture) receipts(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow("SELECT count(*) FROM prompt_receipts").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func queueID(n int) string { return strings.Repeat("0", 31) + string(rune('a'+n)) }

func shortQueueGrace(t *testing.T) {
	t.Helper()
	stall, retry := queueStallGrace, queueRetryDelay
	queueStallGrace, queueRetryDelay = 0, time.Hour
	t.Cleanup(func() { queueStallGrace, queueRetryDelay = stall, retry })
}

// The plain path: an idle session's first row is sent once and leaves the
// queue when Native has the message.
func TestQueuedPromptIsSentOnceAndLeavesTheQueue(t *testing.T) {
	f := newQueueFixture(t)
	f.insert(t, queueID(0), "waiting")
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "sending" || f.native.sent() != 1 {
		t.Fatalf("after the send: state %s, Native writes %d", got, f.native.sent())
	}
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "gone" || f.native.sent() != 1 {
		t.Fatalf("after the receipt: state %s, Native writes %d", got, f.native.sent())
	}
}

// A workspace that can no longer be bound (deleted, or replaced by a link)
// must not be claimed: the row used to turn "sending" and stay there, where
// no action was allowed, the unregister was refused and every Daemon update
// was blocked.
func TestQueuedPromptForAnUnbindableWorkspaceStaysActionable(t *testing.T) {
	for _, damage := range []string{"deleted", "symlink"} {
		t.Run(damage, func(t *testing.T) {
			f := newQueueFixture(t)
			f.insert(t, queueID(0), "waiting")
			if err := os.Remove(f.dir); err != nil {
				t.Fatal(err)
			}
			if damage == "symlink" {
				if err := os.Symlink(t.TempDir(), f.dir); err != nil {
					t.Fatal(err)
				}
			}
			f.drain(t, queueID(0))
			if got := f.state(t, queueID(0)); got != "waiting" {
				t.Fatalf("the row was claimed without a binding: %s", got)
			}
			if f.native.sent() != 0 || f.receipts(t) != 0 {
				t.Fatal("an unbindable prompt reached Native or left a receipt")
			}
			// It does not wait in silence either: once the failure has
			// lasted, the row stops with its reason and can be edited.
			shortQueueGrace(t)
			f.drain(t, queueID(0))
			if got := f.state(t, queueID(0)); got != "blocked" {
				t.Fatalf("a lasting binding failure must stop the row, got %s", got)
			}
			if items := f.listed(t); len(items) != 1 || items[0].Reason != "workspace" {
				t.Fatalf("the stopped row must say why: %+v", items)
			}
			if code := f.act(t, queueID(0), "remove"); code != http.StatusNoContent {
				t.Fatalf("removing the stopped row returned %d", code)
			}
		})
	}
}

// Rows a v0.7.0 Daemon left "sending" without ever storing a receipt were
// never sent. They become sendable again, and the user can remove them.
func TestClaimedRowWithoutAReceiptIsNeverStuck(t *testing.T) {
	f := newQueueFixture(t)
	f.insert(t, queueID(0), "sending")
	if code := f.act(t, queueID(0), "remove"); code != http.StatusNoContent {
		t.Fatalf("removing a claimed row that is not being sent returned %d", code)
	}

	f.insert(t, queueID(1), "sending")
	f.drain(t, queueID(1))
	if got := f.state(t, queueID(1)); got != "waiting" {
		t.Fatalf("a claimed row without a receipt must be sendable again, got %s", got)
	}
	f.drain(t, queueID(1))
	f.drain(t, queueID(1))
	if got := f.state(t, queueID(1)); got != "gone" || f.native.sent() != 1 {
		t.Fatalf("the recovered row: state %s, Native writes %d", got, f.native.sent())
	}

	// The same row with a workspace that cannot be bound: back to waiting,
	// then stopped with its reason. It never loops in "sending".
	f.turnEnds()
	f.insert(t, queueID(2), "sending")
	if err := os.Remove(f.dir); err != nil {
		t.Fatal(err)
	}
	shortQueueGrace(t)
	f.drain(t, queueID(2))
	if got := f.state(t, queueID(2)); got != "waiting" {
		t.Fatalf("got %s", got)
	}
	f.drain(t, queueID(2))
	f.drain(t, queueID(2))
	if got := f.state(t, queueID(2)); got != "blocked" {
		t.Fatalf("got %s", got)
	}
	if f.native.sent() != 1 {
		t.Fatalf("Native writes %d", f.native.sent())
	}
}

// The row being dispatched right now is the only one that cannot be removed.
func TestRowBeingDispatchedCannotBeRemoved(t *testing.T) {
	f := newQueueFixture(t)
	f.insert(t, queueID(0), "sending")
	f.s.queueUnavailable.Store(queueFlight(queueID(0)), true)
	if code := f.act(t, queueID(0), "remove"); code != http.StatusConflict {
		t.Fatalf("removing a row in flight returned %d", code)
	}
	f.s.queueUnavailable.Delete(queueFlight(queueID(0)))
	for _, action := range []string{"edit", "resume", "up"} {
		if code := f.act(t, queueID(0), action); code != http.StatusConflict {
			t.Fatalf("%s on a claimed row returned %d", action, code)
		}
	}
	if code := f.act(t, queueID(0), "remove"); code != http.StatusNoContent {
		t.Fatalf("removing the row after its dispatch returned %d", code)
	}
}

// A send that fails before its receipt is stored (SQLite busy) never reached
// Native. The row goes back to waiting and is sent on a later pass; it used
// to become "blocked", which only allows discarding it.
func TestSendFailureBeforeTheReceiptLeavesThePromptSendable(t *testing.T) {
	f := newQueueFixture(t)
	if _, err := f.db.Exec("CREATE TRIGGER receipt_busy BEFORE INSERT ON prompt_receipts BEGIN SELECT RAISE(ABORT,'busy'); END"); err != nil {
		t.Fatal(err)
	}
	f.insert(t, queueID(0), "waiting")
	f.drain(t, queueID(0))
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "waiting" {
		t.Fatalf("a send that never stored its receipt left the row %s", got)
	}
	if f.native.sent() != 0 {
		t.Fatal("Native was written without a receipt")
	}
	if f.s.submitting[f.row.Key] {
		t.Fatal("the failed send left the session marked as submitting")
	}
	if _, err := f.db.Exec("DROP TRIGGER receipt_busy"); err != nil {
		t.Fatal(err)
	}
	f.drain(t, queueID(0))
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "gone" || f.native.sent() != 1 {
		t.Fatalf("the retried row: state %s, Native writes %d", got, f.native.sent())
	}
}

// A failure that lasts does not retry forever: the row stops, still unsent.
func TestSendFailureThatLastsStopsTheRow(t *testing.T) {
	f := newQueueFixture(t)
	if _, err := f.db.Exec("CREATE TRIGGER receipt_busy BEFORE INSERT ON prompt_receipts BEGIN SELECT RAISE(ABORT,'busy'); END"); err != nil {
		t.Fatal(err)
	}
	shortQueueGrace(t)
	f.insert(t, queueID(0), "waiting")
	for range 3 {
		f.drain(t, queueID(0))
	}
	if got := f.state(t, queueID(0)); got != "blocked" || f.native.sent() != 0 {
		t.Fatalf("state %s, Native writes %d", got, f.native.sent())
	}
	if code := f.act(t, queueID(0), "remove"); code != http.StatusNoContent {
		t.Fatalf("removing the stopped row returned %d", code)
	}
}

// A prompt sent directly while the drain waits for the project lock makes
// the session busy; the idle state read before the lock is stale by then.
func TestQueueRechecksIdleAfterTheProjectLock(t *testing.T) {
	f := newQueueFixture(t)
	f.insert(t, queueID(0), "waiting")
	q, _ := f.item(t, queueID(0))
	lock := f.s.projectLock("proj")
	lock.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.s.drainQueueItem(t.Context(), f.db, q)
	}()
	time.Sleep(150 * time.Millisecond) // the drain has read "idle" and waits for the lock
	f.s.mu.Lock()
	f.s.submitting[f.row.Key] = true
	f.s.mu.Unlock()
	lock.Unlock()
	<-done
	if got := f.state(t, queueID(0)); got != "waiting" || f.native.sent() != 0 {
		t.Fatalf("the queue sent into a busy session: state %s, Native writes %d", got, f.native.sent())
	}
}

// A delivery whose answer was lost is recovered from Native, also after the
// workspace binding changed: the row used to loop in "sending" on a conflict.
func TestDeliveredPromptIsRecognisedAfterTheBindingChanged(t *testing.T) {
	f := newQueueFixture(t)
	f.native.status = http.StatusBadGateway
	f.insert(t, queueID(0), "waiting")
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "sending" || f.native.sent() != 1 {
		t.Fatalf("state %s, Native writes %d", got, f.native.sent())
	}
	// The directory is replaced by another one at the same path.
	if err := os.Rename(f.dir, f.dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.dir, 0700); err != nil {
		t.Fatal(err)
	}
	f.drain(t, queueID(0))
	if got := f.state(t, queueID(0)); got != "gone" {
		t.Fatalf("a delivered prompt stayed in the queue as %s", got)
	}
	if f.native.sent() != 1 {
		t.Fatalf("Native writes %d", f.native.sent())
	}
}

// A send nobody can confirm is not "blocked": that state offers the text
// for editing and sending again, and the first copy may have arrived. It
// keeps being checked, and the user can remove it.
func TestUnconfirmedPromptKeepsCheckingAndCanBeRemoved(t *testing.T) {
	f := newQueueFixture(t)
	f.native.status = http.StatusGatewayTimeout // nothing stored, nothing confirmed
	f.insert(t, queueID(0), "waiting")
	f.drain(t, queueID(0))
	if err := os.Remove(f.dir); err != nil {
		t.Fatal(err)
	}
	shortQueueGrace(t)
	for range 3 {
		f.drain(t, queueID(0))
	}
	if got := f.state(t, queueID(0)); got != "checking" {
		t.Fatalf("an unconfirmed send must stay under observation, got %s", got)
	}
	if f.native.sent() != 1 {
		t.Fatalf("Native writes %d", f.native.sent())
	}
	if code := f.act(t, queueID(0), "edit"); code != http.StatusConflict {
		t.Fatalf("editing an unconfirmed send returned %d", code)
	}
	if code := f.act(t, queueID(0), "remove"); code != http.StatusNoContent {
		t.Fatalf("removing an unconfirmed send returned %d", code)
	}
}

// A request ID fenced or used for another message was never sent as this
// row; that is definite, so the row stops instead of looping.
func TestClaimedRowWithAForeignReceiptStops(t *testing.T) {
	f := newQueueFixture(t)
	for n, hash := range []string{abandonedBodyHash, handoffDigest("다른 메시지")} {
		id := queueID(n)
		f.insert(t, id, "sending")
		if _, err := f.db.Exec("INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'rejected')", id, "other", hash, "msg_"+id); err != nil {
			t.Fatal(err)
		}
		f.drain(t, id)
		if got := f.state(t, id); got != "blocked" {
			t.Fatalf("receipt %q left the row %s", hash, got)
		}
		if code := f.act(t, id, "remove"); code != http.StatusNoContent {
			t.Fatalf("remove returned %d", code)
		}
	}
	if f.native.sent() != 0 {
		t.Fatalf("Native writes %d", f.native.sent())
	}
}

func readinessBlockers(t *testing.T, s *State) []string {
	t.Helper()
	w := httptest.NewRecorder()
	s.updateReadiness(w, httptest.NewRequest(http.MethodGet, "/ipc/update-readiness", nil))
	var out struct {
		Ready    bool
		Blockers []string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Blockers
}

func queueBlockerLines(blockers []string) []string {
	var lines []string
	for _, line := range blockers {
		if strings.Contains(line, "프롬프트") {
			lines = append(lines, line)
		}
	}
	return lines
}

// The update check and the unregister name the session whose queue holds
// them back, so the user knows where to look.
func TestQueueBlockersNameTheSession(t *testing.T) {
	f := newQueueFixture(t)
	f.insert(t, queueID(0), "waiting")
	f.insert(t, queueID(1), "blocked")
	lines := queueBlockerLines(readinessBlockers(t, f.s))
	if len(lines) != 1 || !strings.Contains(lines[0], "결제 리팩터링") || !strings.Contains(lines[0], "2개") {
		t.Fatalf("the update check must name the session and its rows: %v", lines)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/projects/{project}", f.s.unregister)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/projects/proj", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "프롬프트 대기열") || !strings.Contains(w.Body.String(), "결제 리팩터링") {
		t.Fatalf("the unregister must name the session: %d %s", w.Code, w.Body)
	}
	if f.state(t, queueID(0)) != "waiting" || f.state(t, queueID(1)) != "blocked" {
		t.Fatal("a live session's rows were touched")
	}
}

// Rows whose owner is provably gone hold nothing back: their workspace is
// no longer registered, their Provider is no longer configured, or Native
// says the session does not exist. A session that is merely not loaded is
// not proof, and its rows stay, named by the session ID.
func TestQueueRowsOfAGoneSessionDoNotBlockForever(t *testing.T) {
	f := newQueueFixture(t)
	f.native.sessions["kept"] = true
	f.insertFor(t, queueID(0), "waiting", "native~s1", "proj", "reclaimed-ws")
	f.insertFor(t, queueID(1), "sending", "removed~s9", "proj", "ws")
	f.insertFor(t, queueID(2), "blocked", "native~deleted", "proj", "ws")
	f.insertFor(t, queueID(3), "waiting", "native~kept", "proj", "ws")

	lines := queueBlockerLines(readinessBlockers(t, f.s))
	if len(lines) != 1 || !strings.Contains(lines[0], "native~kept") {
		t.Fatalf("only the unloaded session may block, by its ID: %v", lines)
	}
	for n, want := range []string{"gone", "gone", "gone", "waiting"} {
		if got := f.state(t, queueID(n)); got != want {
			t.Fatalf("row %d is %s, want %s", n, got, want)
		}
	}

	// A workspace State does not hold but the registry still lists is not
	// proof either: the registry decides.
	if _, err := f.db.Exec("INSERT INTO workspaces(id,project,directory,git_common) VALUES('unloaded-ws','proj','/elsewhere','')"); err != nil {
		t.Fatal(err)
	}
	f.insertFor(t, queueID(5), "waiting", "native~s1", "proj", "unloaded-ws")
	readinessBlockers(t, f.s)
	if got := f.state(t, queueID(5)); got != "waiting" {
		t.Fatalf("rows of a workspace the registry lists were removed: %s", got)
	}
	if _, err := f.db.Exec("DELETE FROM prompt_queue WHERE id=?", queueID(5)); err != nil {
		t.Fatal(err)
	}

	// While Native cannot be asked, nothing is proven and nothing is removed.
	f.insertFor(t, queueID(4), "waiting", "native~deleted", "proj", "ws")
	f.s.mu.Lock()
	f.s.health[f.p.ID] = Health{}
	f.s.mu.Unlock()
	lines = queueBlockerLines(readinessBlockers(t, f.s))
	if len(lines) != 2 || f.state(t, queueID(4)) != "waiting" {
		t.Fatalf("an unreachable Provider proved a deletion: %v", lines)
	}
}

// One session whose Native does not answer must not hold back another
// session's queued prompt, and while its own send is in flight no later pass
// may claim, observe or send that session's row a second time.
func TestHungSessionDoesNotDelayAnotherSessionsQueue(t *testing.T) {
	f := newQueueFixture(t)
	f.native.sessions["s2"] = true
	other := f.row
	other.Key, other.Native, other.Title = "native~s2", "s2", "다른 세션"
	f.s.sessions[other.Key] = other

	var hungWrites atomic.Int32
	hung, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/session/s1/") {
			if hungWrites.Add(1) == 1 {
				close(hung)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		f.native.serve(w, r)
	}))
	defer srv.Close()
	f.p.address, f.p.client = srv.URL, srv.Client()

	f.insert(t, queueID(0), "waiting")
	f.insertFor(t, queueID(1), "waiting", other.Key, "proj", "ws")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.s.drainQueue(ctx) }()
	defer func() { cancel(); <-done; close(release) }()

	waitForRefresh(t, hung)
	deadline := time.Now().Add(3 * time.Second)
	for f.state(t, queueID(1)) != "gone" {
		if time.Now().After(deadline) {
			t.Fatalf("a hung session held back another session's prompt: %s", f.state(t, queueID(1)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Later passes see the hung row as "sending"; they must leave it alone.
	for range 5 {
		f.s.notifyQueue()
		time.Sleep(20 * time.Millisecond)
	}
	if got := f.state(t, queueID(0)); got != "sending" || hungWrites.Load() != 1 {
		t.Fatalf("the row in flight was touched again: state %s, Native writes %d", got, hungWrites.Load())
	}
}

// Skipping a session whose row is in flight must not turn into a busy loop:
// another session's row that makes no progress is looked at again on its
// own schedule, not every time a pass ends.
func TestRowInFlightDoesNotSpinTheQueue(t *testing.T) {
	f := newQueueFixture(t)
	f.native.sessions["s2"] = true
	f.native.status = http.StatusGatewayTimeout // s2's send is never confirmed
	other := f.row
	other.Key, other.Native = "native~s2", "s2"
	f.s.sessions[other.Key] = other

	var checks atomic.Int32
	hung, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/session/s1/"):
			close(hung)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/session/s2/message/"):
			checks.Add(1)
		}
		f.native.serve(w, r)
	}))
	defer srv.Close()
	f.p.address, f.p.client = srv.URL, srv.Client()

	f.insert(t, queueID(0), "waiting")
	f.insertFor(t, queueID(1), "waiting", other.Key, "proj", "ws")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.s.drainQueue(ctx) }()
	defer func() { cancel(); <-done; close(release) }()

	waitForRefresh(t, hung)
	deadline := time.Now().Add(3 * time.Second)
	for f.state(t, queueID(1)) != "checking" {
		if time.Now().After(deadline) {
			t.Fatalf("s2's row: %s", f.state(t, queueID(1)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	before := checks.Load()
	f.s.notifyQueue()
	time.Sleep(300 * time.Millisecond)
	if n := checks.Load() - before; n > 2 {
		t.Fatalf("one wake checked s2's row %d times", n)
	}
}

// Two sessions whose rows stay unconfirmed are each looked at on their own
// schedule. A row that returns must not start the other one again, or the
// two would keep each other running.
func TestUnconfirmedRowsOfTwoSessionsDoNotWakeEachOther(t *testing.T) {
	f := newQueueFixture(t)
	f.native.sessions["s2"] = true
	f.native.status = http.StatusGatewayTimeout
	other := f.row
	other.Key, other.Native = "native~s2", "s2"
	f.s.sessions[other.Key] = other

	var checks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/message/") {
			checks.Add(1)
			time.Sleep(3 * time.Millisecond) // longer than a pass takes to read the queue
		}
		f.native.serve(w, r)
	}))
	defer srv.Close()
	f.p.address, f.p.client = srv.URL, srv.Client()

	f.insert(t, queueID(0), "waiting")
	f.insertFor(t, queueID(1), "waiting", other.Key, "proj", "ws")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.s.drainQueue(ctx) }()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(3 * time.Second)
	for f.state(t, queueID(0)) != "checking" || f.state(t, queueID(1)) != "checking" {
		if time.Now().After(deadline) {
			t.Fatalf("rows: %s, %s", f.state(t, queueID(0)), f.state(t, queueID(1)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	before := checks.Load()
	for range 10 {
		f.s.notifyQueue()
		time.Sleep(time.Millisecond)
	}
	time.Sleep(time.Second)
	// Ten wakes are at most ten looks at each row, and one more owed to
	// each; the rows' own retries come every two seconds.
	if n := checks.Load() - before; n > 30 {
		t.Fatalf("ten wakes looked at two unconfirmed rows %d times", n)
	}
}

// A session that found every slot taken gets the first one that frees, even
// when the session that freed it has an older row waiting.
func TestSessionWithoutASlotGoesFirstWhenOneFrees(t *testing.T) {
	f := newQueueFixture(t)
	release := map[string]chan struct{}{}
	var started sync.WaitGroup
	var once sync.Map
	for i := 2; i <= queueDrainLimit+1; i++ {
		native := "s" + strconv.Itoa(i)
		f.native.sessions[native] = true
		row := f.row
		row.Key, row.Native = "native~"+native, native
		f.s.sessions[row.Key] = row
	}
	for i := 1; i <= queueDrainLimit; i++ {
		release["s"+strconv.Itoa(i)] = make(chan struct{})
	}
	started.Add(queueDrainLimit)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
		if gate := release[parts[0]]; r.Method == http.MethodPost && gate != nil {
			if _, again := once.LoadOrStore(parts[0], true); !again {
				started.Done()
			}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		f.native.serve(w, r)
	}))
	defer srv.Close()
	f.p.address, f.p.client = srv.URL, srv.Client()

	// The first sessions fill the slots and hang; s1 has a second row, older
	// than the row of the session that finds no slot.
	for i := 1; i <= queueDrainLimit; i++ {
		f.insertFor(t, queueID(i), "waiting", "native~s"+strconv.Itoa(i), "proj", "ws")
	}
	f.insertFor(t, queueID(10), "waiting", "native~s1", "proj", "ws")
	last := "native~s" + strconv.Itoa(queueDrainLimit+1)
	f.insertFor(t, queueID(11), "waiting", last, "proj", "ws")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.s.drainQueue(ctx) }()
	defer func() {
		cancel()
		<-done
	}()
	started.Wait()
	if got := f.state(t, queueID(11)); got != "waiting" {
		t.Fatalf("the session without a slot: %s", got)
	}
	// s1's send ends as unconfirmed, so its first row stays and keeps
	// coming back for a look.
	f.native.mu.Lock()
	f.native.status = http.StatusGatewayTimeout
	f.native.mu.Unlock()
	close(release["s1"])
	deadline := time.Now().Add(3 * time.Second)
	for f.state(t, queueID(11)) == "waiting" {
		if time.Now().After(deadline) {
			t.Fatal("the session that had no slot was not sent when one freed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for i := 2; i <= queueDrainLimit; i++ {
		close(release["s"+strconv.Itoa(i)])
	}
}

func flightSessions(rows []queueItem) string {
	var names []string
	for _, q := range rows {
		names = append(names, q.Session)
	}
	return strings.Join(names, " ")
}

func TestQueueFlights(t *testing.T) {
	heads := func(sessions ...string) []queueItem {
		var rows []queueItem
		for _, session := range sessions {
			rows = append(rows, queueItem{ID: "row-" + session, Session: session})
		}
		return rows
	}
	fresh := func() *queueFlights { return &queueFlights{flight: map[string]bool{}, owed: map[string]bool{}} }
	expect := func(t *testing.T, what string, got []queueItem, want string) {
		t.Helper()
		if flightSessions(got) != want {
			t.Fatalf("%s: started %q, want %q", what, flightSessions(got), want)
		}
	}

	t.Run("news that arrives while a row is in flight is looked at when it returns", func(t *testing.T) {
		f := fresh()
		expect(t, "first pass", f.start(heads("a", "b"), true), "a b")
		expect(t, "news, both in flight", f.start(heads("a", "b"), true), "")
		if !f.done("a") {
			t.Fatal("the session that missed the news is not owed a look")
		}
		// Only a: b is still in flight, and its own return brings its look.
		expect(t, "after a returned", f.start(heads("a", "b"), false), "a")
		if !f.done("b") {
			t.Fatal("b missed the same news")
		}
		expect(t, "after b returned", f.start(heads("a", "b"), false), "b")
		// Both have had their look; their returns start nothing more.
		if f.done("a") || f.done("b") {
			t.Fatal("rows that make no progress keep each other running")
		}
	})

	t.Run("a row that returns without news starts nothing", func(t *testing.T) {
		f := fresh()
		expect(t, "first pass", f.start(heads("a", "b"), true), "a b")
		if f.done("a") || f.done("b") {
			t.Fatal("a look was owed although no news arrived")
		}
	})

	t.Run("a session without a slot goes first and the others are not started again", func(t *testing.T) {
		f := fresh()
		var hung []string
		for i := range queueDrainLimit - 1 {
			hung = append(hung, "hung"+strconv.Itoa(i))
		}
		all := heads(append(slices.Clone(hung), "x", "y")...)
		expect(t, "first pass", f.start(all, true), strings.Join(hung, " ")+" x")
		if !f.done("x") {
			t.Fatal("y found no slot and is not owed a look")
		}
		expect(t, "a slot freed", f.start(all, false), "y")
		// x had its look; if y's return started it again, x and y would
		// take turns for as long as the others hang.
		if f.done("y") {
			t.Fatal("two rows that return at once keep starting each other")
		}
		// The next news looks at everything again, the waiting one first.
		expect(t, "news", f.start(all, true), "x")
		if !f.done("x") {
			t.Fatal("y found no slot again and is not owed a look")
		}
		expect(t, "a slot freed again", f.start(all, false), "y")
	})

	t.Run("news starts the session that waits for a slot before an older one", func(t *testing.T) {
		f := fresh()
		var hung []string
		for i := range queueDrainLimit - 1 {
			hung = append(hung, "hung"+strconv.Itoa(i))
		}
		all := heads(append(slices.Clone(hung), "x", "y")...)
		expect(t, "first pass", f.start(all, true), strings.Join(hung, " ")+" x")
		f.done("x")
		expect(t, "news with one slot free", f.start(all, true), "y")
	})

	t.Run("a session whose rows are gone is no longer owed a look", func(t *testing.T) {
		f := fresh()
		expect(t, "first pass", f.start(heads("a"), true), "a")
		expect(t, "news", f.start(heads("a"), true), "")
		if !f.done("a") {
			t.Fatal("a missed the news")
		}
		expect(t, "a has no rows left", f.start(heads("b"), false), "")
		expect(t, "a queues again later", f.start(heads("a", "b"), false), "")
	})
}
