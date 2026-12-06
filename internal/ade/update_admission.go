package ade

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"sync"
)

const releaseHoldEnv = "EZ_CODE_RELEASE_HOLD"

type releaseAdmission struct {
	gate   sync.RWMutex
	holder string
	db     *sql.DB
}

func openReleaseAdmission(db *sql.DB) (*releaseAdmission, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS release_activity(id INTEGER PRIMARY KEY CHECK(id=1), watermark INTEGER NOT NULL);
 INSERT OR IGNORE INTO release_activity(id,watermark) VALUES(1,0)`)
	if err != nil {
		return nil, err
	}
	holder := os.Getenv(releaseHoldEnv)
	if holder != "" && !validReleaseToken(holder) {
		return nil, os.ErrInvalid
	}
	return &releaseAdmission{db: db, holder: holder}, nil
}

func validReleaseToken(token string) bool {
	return len(token) == 64 && strings.Trim(token, "0123456789abcdef") == ""
}

// Fence public mutations before checking work. Record a durable intent before
// any handler can change state, including when a handler loses a Native reply.
func (a *releaseAdmission) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" || r.URL.Path == "/ipc/update/admission" || releaseReadOnlyLookup(r) {
			next.ServeHTTP(w, r)
			return
		}
		if !a.gate.TryRLock() {
			http.Error(w, "Daemon 업데이트 중입니다.", http.StatusServiceUnavailable)
			return
		}
		defer a.gate.RUnlock()
		if a.holder != "" {
			http.Error(w, "Daemon 업데이트 중입니다.", http.StatusServiceUnavailable)
			return
		}
		// Volatile workflow previews and high-frequency terminal I/O do not mutate
		// SQLite state; keep the admission fence without a per-keystroke DB write.
		if !volatileWorkflowOffer(next, r) && !volatileTerminalIO(next, r) {
			if _, err := a.db.ExecContext(r.Context(), `UPDATE release_activity SET watermark=watermark+1 WHERE id=1`); err != nil {
				http.Error(w, "Daemon 작업 요청을 저장하지 못했습니다.", http.StatusServiceUnavailable)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
func (a *releaseAdmission) status(w http.ResponseWriter, r *http.Request) {
	a.gate.RLock()
	defer a.gate.RUnlock()
	var watermark int64
	if err := a.db.QueryRowContext(r.Context(), `SELECT watermark FROM release_activity WHERE id=1`).Scan(&watermark); err != nil {
		http.Error(w, "Daemon 업데이트 상태를 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, obj{"frozen": a.holder != "", "watermark": watermark})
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
	defer a.gate.Unlock()
	if a.holder != "" && !equal(a.holder, in.Token) || a.holder == "" && in.Action == "thaw" {
		http.Error(w, "Daemon 업데이트 소유권을 확인하세요.", http.StatusConflict)
		return
	}
	if in.Action == "freeze" {
		a.holder = in.Token
	} else {
		a.holder = ""
	}
	w.WriteHeader(http.StatusNoContent)
}

func releaseReadOnlyLookup(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if r.URL.Path == "/api/github/repositories" {
		return true
	}
	parts := strings.Split(r.URL.EscapedPath(), "/")
	return len(parts) == 6 && parts[1] == "api" && parts[2] == "workspaces" && parts[3] != "" && parts[4] == "github" && (parts[5] == "issues" || parts[5] == "pulls")
}

func volatileWorkflowOffer(next http.Handler, r *http.Request) bool {
	mux, ok := next.(*http.ServeMux)
	if !ok {
		return false
	}
	_, pattern := mux.Handler(r)
	switch pattern {
	case "POST /api/workflows/preview", "DELETE /api/workflows/previews/{preview}",
		"POST /api/workflows/{workflow}/tasks/{task}/return-preview",
		"POST /api/workflows/{workflow}/proposals/{proposal}/preview":
		return true
	}
	return false
}

func volatileTerminalIO(next http.Handler, r *http.Request) bool {
	mux, ok := next.(*http.ServeMux)
	if !ok {
		return false
	}
	_, pattern := mux.Handler(r)
	switch pattern {
	case "POST /api/workspaces/{workspace}/terminals/{terminal}/input",
		"POST /api/workspaces/{workspace}/terminals/{terminal}/resize":
		return true
	}
	return false
}
