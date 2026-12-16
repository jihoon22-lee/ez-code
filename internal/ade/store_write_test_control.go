package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Refusing the registry's writes is only available with the test model. The
// integration harness turns it on to see, against the real binaries and the
// real screen, what a user meets while the store takes no writes: the
// activity watermark fails, the change is refused, the stop requests still go
// through and the diagnostics screen shows the refused write. An operating
// instance never sets the control, so no route is mounted.
//
// It tells every pooled connection of the registry to accept queries only
// (PRAGMA query_only), so a write fails in SQLite itself with
// SQLITE_READONLY. A page cap (PRAGMA max_page_count) does not do this: the
// watermark is an in-place UPDATE that allocates no page, so it goes on being
// written under a cap and the store never reports a refused write.
type storeWriteTestControl struct {
	db *sql.DB
	mu sync.Mutex
}

const storeWriteTestPath = "/ipc/test-model/store-writes"

// refuse sets query_only on every connection the pool can hold. The pragma
// is per connection; holding the pool's limit at once reaches each of them,
// and as many may stay idle as may be open, so none is closed and replaced by
// one without the pragma.
func (c *storeWriteTestControl) refuse(ctx context.Context, on bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	limit := c.db.Stats().MaxOpenConnections
	if limit <= 0 {
		return errors.New("the registry's pool has no limit to hold")
	}
	conns := make([]*sql.Conn, 0, limit)
	defer func() {
		for _, conn := range conns {
			conn.Close()
		}
	}()
	for range limit {
		conn, err := c.db.Conn(ctx)
		if err != nil {
			return err
		}
		conns = append(conns, conn)
	}
	value := "OFF"
	if on {
		value = "ON"
	}
	for _, conn := range conns {
		if _, err := conn.ExecContext(ctx, "PRAGMA query_only="+value); err != nil {
			return err
		}
	}
	return nil
}

// outside serves the control's route ahead of release admission, which would
// otherwise refuse the request that lets writes through again: it is a change
// and its watermark write is refused too. With no control, next is returned
// as it is.
func (c *storeWriteTestControl) outside(next http.Handler) http.Handler {
	if c == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != storeWriteTestPath {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			Refuse bool `json:"refuse"`
		}
		if !input(w, r, &in) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if err := c.refuse(ctx, in.Refuse); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
