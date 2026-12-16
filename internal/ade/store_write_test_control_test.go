package ade

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// writesOnEveryConnection tries a write on each connection the registry's
// pool can hold at once and returns how many SQLite took.
func writesOnEveryConnection(t *testing.T, db *sql.DB) (taken, limit int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	limit = db.Stats().MaxOpenConnections
	conns := make([]*sql.Conn, 0, limit)
	defer func() {
		for _, conn := range conns {
			conn.Close()
		}
	}()
	for range limit {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		table := fmt.Sprintf("store_write_probe_%d", i)
		if _, err := conn.ExecContext(ctx, "CREATE TABLE "+table+"(x)"); err != nil {
			if storeFailure(err) != "readonly" {
				t.Fatalf("connection %d refused a write as %q (%v), want readonly", i, storeFailure(err), err)
			}
			continue
		}
		taken++
		if _, err := conn.ExecContext(ctx, "DROP TABLE "+table); err != nil {
			t.Fatal(err)
		}
	}
	return taken, limit
}

// The harness's control refuses the registry's writes on every connection
// of the Daemon's pool, ahead of admission, and lets them through again; in
// between a change is refused, a stop still reaches Native and the store
// reports the refused write.
func TestTheStoreWriteControlRefusesWritesOnEveryPooledConnection(t *testing.T) {
	h := newStopHarnessAt(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	db := h.s.registry.db
	control := &storeWriteTestControl{db: db}
	handler := control.outside(h.handler)
	send := func(path, body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if taken, limit := writesOnEveryConnection(t, db); limit < 2 || taken != limit {
		t.Fatalf("before the control: %d of %d connections took a write", taken, limit)
	}

	if got := send(storeWriteTestPath, `{"refuse":true}`); got != http.StatusNoContent {
		t.Fatalf("refusing writes: %d", got)
	}
	t.Cleanup(func() { _ = control.refuse(context.Background(), false) })
	if taken, limit := writesOnEveryConnection(t, db); taken != 0 {
		t.Fatalf("with writes refused, %d of %d connections took a write", taken, limit)
	}
	if got := send("/api/projects", "{}"); got != http.StatusServiceUnavailable {
		t.Fatalf("a change with writes refused: %d, want 503", got)
	}
	if refused, _ := h.s.storeStatus()["writeRefused"].(obj); refused["kind"] != "readonly" {
		t.Fatalf("writeRefused = %v, want kind readonly", refused)
	}
	if got := send("/api/sessions/p~ses_a/interrupt", ""); got != http.StatusNoContent {
		t.Fatalf("an interrupt with writes refused: %d", got)
	}
	h.sent(t, "POST /api/session/ses_a/interrupt")

	// The request that lets writes through again is itself a change; it is
	// served ahead of admission, whose watermark write would refuse it.
	if got := send(storeWriteTestPath, `{"refuse":false}`); got != http.StatusNoContent {
		t.Fatalf("letting writes through: %d", got)
	}
	if taken, limit := writesOnEveryConnection(t, db); taken != limit {
		t.Fatalf("after the control: %d of %d connections took a write", taken, limit)
	}
	if got := send("/api/projects", "{}"); got != http.StatusNoContent {
		t.Fatalf("a change after writes were let through: %d", got)
	}
}

// Without the test model the Daemon has no control: the route is not
// served and the handler is the Daemon's own.
func TestTheStoreWriteControlIsAbsentWithoutTheTestModel(t *testing.T) {
	var control *storeWriteTestControl
	mux := http.NewServeMux()
	reached := false
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) { reached = true })
	handler := control.outside(mux)
	if handler != http.Handler(mux) {
		t.Fatal("a Daemon without the test model wraps its handler")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", storeWriteTestPath, strings.NewReader(`{"refuse":true}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("%s without the test model: %d, want 404", storeWriteTestPath, rec.Code)
	}
	if reached {
		t.Fatal("the request reached another route")
	}
}
