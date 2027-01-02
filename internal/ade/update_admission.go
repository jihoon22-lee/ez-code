package ade

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
)

const releaseHoldEnv = "EZ_CODE_RELEASE_HOLD"

type releaseAdmission struct {
	gate       orderedRWMutex[updateGateLock]
	holder     string
	draining   bool
	paused     bool // user pause to restore when the controller cancels
	drainToken string
	changed    func() // broadcast an invalidation after releasing the gate, never the owner token
	db         *sql.DB
	watermark  atomic.Int64
	flushMu    orderedMutex[watermarkLock]
	persisted  int64
	// refused is told of every watermark write the store did not take, and
	// unsaved of each request that was let through all the same.
	refused func(error)
	unsaved func(error)
}

func openReleaseAdmission(db *sql.DB) (*releaseAdmission, error) {
	_, err := db.Exec(`INSERT OR IGNORE INTO release_activity(id,watermark) VALUES(1,0)`)
	if err != nil {
		return nil, err
	}
	var current int64
	if err = db.QueryRow(`SELECT watermark FROM release_activity WHERE id=1`).Scan(&current); err != nil {
		return nil, err
	}
	holder := os.Getenv(releaseHoldEnv)
	if holder != "" && !validReleaseToken(holder) {
		return nil, os.ErrInvalid
	}
	a := &releaseAdmission{db: db, holder: holder, persisted: current}
	a.watermark.Store(current)
	return a, nil
}

// flushWatermark coalesces concurrent watermark increments into a single SQLite write
// while preserving crash-durability before any handler mutates state.
func (a *releaseAdmission) flushWatermark(ctx context.Context) error {
	target := a.watermark.Load()
	a.flushMu.Lock()
	defer a.flushMu.Unlock()
	if target <= a.persisted {
		return nil
	}
	// Re-read the latest counter so any increments that arrived while waiting for flushMu coalesce.
	latest := a.watermark.Load()
	if _, err := a.db.ExecContext(ctx, `UPDATE release_activity SET watermark=? WHERE id=1 AND watermark<?`, latest, latest); err != nil {
		return err
	}
	a.persisted = latest
	return nil
}

func validReleaseToken(token string) bool {
	return len(token) == 64 && strings.Trim(token, "0123456789abcdef") == ""
}

// Fence public mutations before checking work. Record a durable intent before
// any handler can change state, including when a handler loses a Native reply.
func (a *releaseAdmission) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" || r.URL.Path == "/ipc/update/admission" || r.URL.Path == "/ipc/update/drain" || r.URL.Path == "/api/system/updates/drain" || releaseReadOnlyLookup(r) || a2aLookup(next, r) {
			next.ServeHTTP(w, r)
			return
		}
		if !a.gate.TryRLock() {
			refuseWithCode(w, codeUpdateHeld, "Daemon 업데이트 중입니다.", http.StatusServiceUnavailable)
			return
		}
		defer a.gate.RUnlock()
		if a.holder != "" {
			refuseWithCode(w, codeUpdateHeld, "Daemon 업데이트 중입니다.", http.StatusServiceUnavailable)
			return
		}
		if a.draining && isDrainBlockedRequest(next, r) {
			message := "지금은 새 실행을 받지 않습니다. 자동으로 업데이트되지 않습니다. 설정에서 ‘새 실행 받지 않기’를 끄세요."
			if a.drainToken != "" {
				message = "버전을 교체하려고 실행 중인 세션이 끝나기를 기다리고 있습니다. 교체가 끝난 뒤 다시 시도하세요."
			}
			refuseWithCode(w, codeUpdateDraining, message, http.StatusServiceUnavailable)
			return
		}
		// Volatile workflow previews and high-frequency terminal I/O do not mutate
		// SQLite state; keep the admission fence without a per-keystroke DB write.
		// A copy of the store changes nothing in it either, and a draft or a
		// pin is no activity a rollback has to keep (see sharedStateWrite).
		if !volatileTerminalIO(next, r) && !storeCopyRequest(next, r) && !sharedStateWrite(next, r) {
			a.watermark.Add(1)
			if err := a.flushWatermark(r.Context()); err != nil {
				if a.refused != nil {
					a.refused(err)
				}
				// A full or read-only store must not keep a user from
				// stopping work. The request stays counted in memory, which
				// is what an update compares while this Daemon runs, and is
				// written with the next request the store accepts.
				if !stopRequest(next, r) {
					refuseWithCode(w, codeStoreUnavailable, "Daemon 작업 요청을 저장하지 못했습니다.", http.StatusServiceUnavailable)
					return
				}
				if a.unsaved != nil {
					a.unsaved(err)
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// errUpdateHeld is enter's answer while an update holds the Daemon.
var errUpdateHeld = errors.New("Daemon 업데이트 중입니다.")

// enter admits a change the Daemon starts on its own (a schedule firing) the
// way wrap admits a request: not while an update holds the gate or a release
// holds this Daemon, and only once the activity watermark that records it is
// durable, so a rollback does not restore the registry over it. The gate
// stays read-locked until release is called.
func (a *releaseAdmission) enter(ctx context.Context) (release func(), err error) {
	return a.admit(ctx, false)
}

// enterForRun is enter for what a run waits for. An update that lets the runs
// end first (draining) needs it.
func (a *releaseAdmission) enterForRun(ctx context.Context) (release func(), err error) {
	if a == nil { // a State without a store
		return func() {}, nil
	}
	return a.admit(ctx, true)
}

func (a *releaseAdmission) admit(ctx context.Context, forRun bool) (release func(), err error) {
	if !a.gate.TryRLock() {
		return nil, errUpdateHeld
	}
	if a.holder != "" || a.draining && !forRun {
		a.gate.RUnlock()
		return nil, errUpdateHeld
	}
	a.watermark.Add(1)
	if err := a.flushWatermark(ctx); err != nil {
		a.gate.RUnlock()
		return nil, err
	}
	return a.gate.RUnlocker(), nil
}

// held reports whether an update holds the Daemon right now. It changes
// nothing, the watermark included.
func (a *releaseAdmission) held() bool {
	if !a.gate.TryRLock() {
		return true
	}
	defer a.gate.RUnlock()
	return a.holder != ""
}

func (a *releaseAdmission) isDraining() bool {
	if !a.gate.TryRLock() {
		return false
	}
	defer a.gate.RUnlock()
	return a.draining
}

// mode exposes only what a browser needs to decide whether the user can
// resume. The release controller retains ownership from drain through thaw.
func (a *releaseAdmission) mode() string {
	if a == nil {
		return "unavailable"
	}
	a.gate.RLock()
	defer a.gate.RUnlock()
	switch {
	case a.holder != "":
		return "switching"
	case a.drainToken != "":
		return "draining"
	case a.draining:
		return "paused"
	default:
		return "open"
	}
}

func (a *releaseAdmission) notify() {
	if a.changed != nil {
		a.changed()
	}
}

func (a *releaseAdmission) setDrainState(enabled bool) bool {
	if a == nil || !a.gate.TryLock() {
		return false
	}
	if a.holder != "" || a.drainToken != "" {
		a.gate.Unlock()
		return false
	}
	changed := a.draining != enabled
	a.draining, a.paused = enabled, enabled
	a.gate.Unlock()
	if changed {
		a.notify()
	}
	return true
}

func (a *releaseAdmission) status(w http.ResponseWriter, r *http.Request) {
	a.gate.RLock()
	defer a.gate.RUnlock()
	if err := a.flushWatermark(r.Context()); err != nil {
		http.Error(w, "Daemon 업데이트 상태를 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	var watermark int64
	if err := a.db.QueryRowContext(r.Context(), `SELECT watermark FROM release_activity WHERE id=1`).Scan(&watermark); err != nil {
		http.Error(w, "Daemon 업데이트 상태를 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, obj{"frozen": a.holder != "", "draining": a.draining, "watermark": watermark})
}
func (a *releaseAdmission) drainChange(w http.ResponseWriter, r *http.Request) {
	var in struct{ Action, Token string }
	if !input(w, r, &in) {
		return
	}
	if !validReleaseToken(in.Token) || in.Action != "start" && in.Action != "stop" {
		http.Error(w, "Daemon Drain 요청을 확인하세요.", http.StatusBadRequest)
		return
	}
	a.gate.Lock()
	changed := false
	defer func() {
		a.gate.Unlock()
		if changed {
			a.notify()
		}
	}()
	if a.holder != "" && !equal(a.holder, in.Token) {
		http.Error(w, "Daemon 업데이트 소유권을 확인하세요.", http.StatusConflict)
		return
	}
	if a.draining && a.drainToken != "" && !equal(a.drainToken, in.Token) {
		http.Error(w, "다른 업데이트가 Drain을 진행 중입니다.", http.StatusConflict)
		return
	}
	if in.Action == "start" {
		a.draining = true
		a.drainToken = in.Token
	} else {
		a.draining = a.paused
		a.drainToken = ""
	}
	changed = true
	w.WriteHeader(http.StatusNoContent)
}

// isDrainBlockedRequest names what begins a run an update would have to wait
// for. A commit or a push is not among them: one that runs Git hooks holds the
// update up too, but for hookRunLimit at the most.
func isDrainBlockedRequest(next http.Handler, r *http.Request) bool {
	switch routePattern(next, r) {
	case "POST /api/sessions",
		"POST /api/sessions/{key}/prompt",
		"POST /api/sessions/{key}/queue",
		"POST /api/sessions/{key}/fork",
		"POST /api/sessions/{key}/compact",
		"POST /api/projects/{project}/commands/{command}/run",
		"POST /api/workspaces/{workspace}/commands/{command}/run",
		"POST /api/projects/{project}/work-requests":
		return true
	}
	return false
}

func (a *releaseAdmission) change(w http.ResponseWriter, r *http.Request) {
	var in struct{ Action, Token string }
	if !input(w, r, &in) {
		return
	}
	if !validReleaseToken(in.Token) || in.Action != "freeze" && in.Action != "thaw" {
		http.Error(w, "Daemon 업데이트 요청을 확인하세요.", http.StatusBadRequest)
		return
	}
	if !a.gate.TryLock() {
		http.Error(w, "Daemon 요청이 진행 중입니다.", http.StatusConflict)
		return
	}
	changed := false
	defer func() {
		a.gate.Unlock()
		if changed {
			a.notify()
		}
	}()
	if a.holder != "" && !equal(a.holder, in.Token) || a.drainToken != "" && !equal(a.drainToken, in.Token) || a.holder == "" && in.Action == "thaw" {
		http.Error(w, "Daemon 업데이트 소유권을 확인하세요.", http.StatusConflict)
		return
	}
	if in.Action == "freeze" {
		a.holder = in.Token
	} else {
		a.holder = ""
		if a.drainToken == "" || equal(a.drainToken, in.Token) {
			a.draining = a.paused
			a.drainToken = ""
		}
	}
	changed = true
	w.WriteHeader(http.StatusNoContent)
}

func releaseReadOnlyLookup(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if r.URL.Path == "/api/github/repositories" || r.URL.Path == "/api/system/updates/stage" {
		return true
	}
	parts := strings.Split(r.URL.EscapedPath(), "/")
	return len(parts) == 6 && parts[1] == "api" && parts[2] == "workspaces" && parts[3] != "" && parts[4] == "github" && (parts[5] == "issues" || parts[5] == "pulls")
}

// a2aLookup reports a request to the read-only A2A endpoint. It reads the
// session list and writes nothing, so like a GET it is not Daemon activity:
// an A2A client that polls after an update must not stand in the way of a
// rollback.
func a2aLookup(next http.Handler, r *http.Request) bool {
	mux, ok := next.(*http.ServeMux)
	if !ok || r.Method != http.MethodPost {
		return false
	}
	_, pattern := mux.Handler(r)
	return pattern == "POST /a2a/{project}"
}

// routePattern is the pattern the Daemon's routes match this request to.
func routePattern(next http.Handler, r *http.Request) string {
	mux, ok := next.(*http.ServeMux)
	if !ok {
		return ""
	}
	_, pattern := mux.Handler(r)
	return pattern
}

// stopRequest reports the requests that are admitted even when the activity
// watermark cannot be written: interrupting a session, cancelling its Job,
// answering a request a run waits on, stopping a command or a Provider and
// closing a terminal. Starting or restarting a Provider is not one of them.
func stopRequest(next http.Handler, r *http.Request) bool {
	switch routePattern(next, r) {
	case "POST /api/sessions/{key}/interrupt",
		"POST /api/sessions/{key}/jobs/{job}/cancel",
		"POST /api/sessions/{key}/attention/{kind}/{id}",
		"POST /api/command-runs/{run}/stop",
		"POST /api/workspaces/{workspace}/git/hook-runs/{run}/stop",
		"DELETE /api/workspaces/{workspace}/terminals/{terminal}":
		return true
	case "POST /api/providers/{id}/{action}":
		return strings.HasSuffix(r.URL.Path, "/stop")
	}
	return false
}

func volatileTerminalIO(next http.Handler, r *http.Request) bool {
	switch routePattern(next, r) {
	case "POST /api/workspaces/{workspace}/terminals/{terminal}/input",
		"POST /api/workspaces/{workspace}/terminals/{terminal}/resize",
		"PUT /api/events/subscription":
		return true
	}
	return false
}
