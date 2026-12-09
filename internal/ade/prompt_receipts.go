package ade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Each accepted client operation is attempted at most once. Its row must commit
// before the Native write. Even an unobserved row must survive restarts because
// an absent Native message does not prove that a previous POST was never read.
type promptReceipt struct {
	ID       string `json:"requestID"`
	Message  string `json:"messageID"`
	Status   string `json:"status"`
	binding  string
	bodyHash string
}

var errSteerIdle = errors.New("실행이 끝났습니다. 일반 메시지로 보내세요.")
var errPromptConflict = errors.New("다른 세션 또는 메시지에 사용된 전송 ID입니다.")
var (
	errHandoffScope     = errors.New("Native scope could not be verified")
	errHandoffRejected  = errors.New("Native rejected the request")
	errHandoffUncertain = errors.New("Native receipt could not be confirmed")
)

func handoffDigest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (p *Provider) handoffBinding() (string, error) {
	if p.ID == "" || p.workspaceID == "" || p.projectID == "" || p.epoch == "" ||
		!filepath.IsAbs(p.workspace) || !filepath.IsAbs(p.Profile) || p.Protocol != "v2" {
		return "", errHandoffScope
	}
	identity := []string{p.ID, p.Protocol, p.projectID, p.workspaceID}
	for _, path := range []string{p.workspace, p.Profile} {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return "", errHandoffScope
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			return "", errHandoffScope
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return "", errHandoffScope
		}
		identity = append(identity, path, fmt.Sprintf("%d:%d", stat.Dev, stat.Ino))
	}
	return handoffDigest(identity), nil
}

func handoffWriteError(err error) error {
	switch nativeStatus(err) {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return errHandoffRejected
	default:
		return errHandoffUncertain
	}
}

func initPromptReceipts(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS prompt_receipts(
		request_id TEXT PRIMARY KEY, binding TEXT NOT NULL, body_hash TEXT NOT NULL,
		message_id TEXT NOT NULL UNIQUE, status TEXT NOT NULL CHECK(status IN ('uncertain','accepted','rejected')));
		CREATE INDEX IF NOT EXISTS idx_prompt_receipts_binding_status ON prompt_receipts(binding, status)`)
	return err
}

func validPromptID(id string) bool {
	if len(id) != 32 || id != strings.ToLower(id) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func promptBinding(p *Provider, session string) (string, error) {
	scope, err := p.handoffBinding()
	if err != nil {
		return "", err
	}
	return handoffDigest([]string{scope, session}), nil
}

// A fence row reserves a request ID that the client gave up on. Its body hash
// matches no prompt, so a late original POST with that ID takes the conflict
// path and never reaches Native. It reads as "abandoned" without a message.
const abandonedBodyHash = "abandoned"

func findPromptReceipt(ctx context.Context, db *sql.DB, id, binding string) (promptReceipt, error) {
	rec := promptReceipt{ID: id}
	err := db.QueryRowContext(ctx, `SELECT binding,body_hash,message_id,status FROM prompt_receipts WHERE request_id=?`, id).
		Scan(&rec.binding, &rec.bodyHash, &rec.Message, &rec.Status)
	if err == nil && rec.binding != binding {
		return rec, errPromptConflict
	}
	if err == nil && rec.bodyHash == abandonedBodyHash {
		rec.Status, rec.Message = "abandoned", ""
	}
	return rec, err
}

// abandonPromptReceipt fences a request ID before the client sends its prompt
// under a new ID or queues it. The reservation uses the same atomic INSERT as
// submitNativePrompt, so exactly one of them owns the ID: either the fence
// ("abandoned") or the original prompt, whose receipt is returned unchanged.
func (s *State) abandonPromptReceipt(ctx context.Context, p *Provider, row Session, id string) (promptReceipt, error) {
	db := s.registry.db
	binding, err := promptBinding(p, row.Native)
	if err != nil {
		return promptReceipt{}, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'rejected') ON CONFLICT(request_id) DO NOTHING`,
		id, binding, abandonedBodyHash, "abandoned_"+id); err != nil {
		return promptReceipt{}, err
	}
	rec, err := findPromptReceipt(ctx, db, id, binding)
	if err != nil {
		return rec, err
	}
	err = rec.observe(ctx, db, p, row.Native)
	return rec, err
}

// abandonPromptReceiptRoute serves POST …/prompt-receipts/{id}/abandon with
// the same session and binding checks as the receipt read.
func (s *State) abandonPromptReceiptRoute(lookup func(http.ResponseWriter, *http.Request) (Session, *Provider)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id := r.PathValue("id")
		if !validPromptID(id) {
			http.Error(w, "전송 ID를 확인하세요.", 400)
			return
		}
		row, p := lookup(w, r)
		if p == nil {
			return
		}
		rec, err := s.abandonPromptReceipt(r.Context(), p, row, id)
		if errors.Is(err, errPromptConflict) || errors.Is(err, errHandoffScope) {
			http.Error(w, "전송 ID 또는 작업 경로를 확인할 수 없습니다.", 409)
			return
		}
		if err != nil {
			http.Error(w, "전송 상태를 저장할 수 없습니다.", 503)
			return
		}
		writeJSON(w, rec)
	}
}

func (rec *promptReceipt) settle(ctx context.Context, db *sql.DB, status string) error {
	return db.QueryRowContext(ctx, `UPDATE prompt_receipts
		SET status=CASE WHEN status='uncertain' THEN ? ELSE status END
		WHERE request_id=? RETURNING status`, status, rec.ID).Scan(&rec.Status)
}

func (rec *promptReceipt) textHash() string { h, _, _ := strings.Cut(rec.bodyHash, ":"); return h }

func (rec *promptReceipt) inboxMatch(session string, item obj) bool {
	return item["id"] == rec.Message && item["sessionID"] == session && item["type"] == "user" &&
		handoffDigest(str(object(item["payload"])["text"])) == rec.textHash()
}

func (rec *promptReceipt) observe(ctx context.Context, db *sql.DB, p *Provider, session string) error {
	if rec.Status != "uncertain" {
		return nil
	}
	item, err := p.nativeMessage(ctx, session, rec.Message)
	if err == nil {
		msg, ok := p.messageProjection(item)
		if ok && msg.Role == "user" && handoffDigest(msg.Text) == rec.textHash() {
			return rec.settle(ctx, db, "accepted")
		}
	} else if nativeStatus(err) == http.StatusNotFound {
		value, err := p.call(ctx, http.MethodGet, p.sessionPath(session)+"/inbox", nil)
		if err == nil {
			for _, item := range rows(p.unwrap(value)) {
				if rec.inboxMatch(session, object(item)) {
					return rec.settle(ctx, db, "accepted")
				}
			}
		}
	}
	// HTTP failures, a missing item, and a queue-to-message transition leave
	// the operation uncertain. A later observation can still settle it.
	return nil
}

func (s *State) submitIdentifiedPrompt(ctx context.Context, p *Provider, row Session, id, text string, files ...promptAttachment) (promptReceipt, error) {
	return s.submitNativePrompt(ctx, p, row, id, text, nativePromptOptions{}, files...)
}
func (s *State) submitNativePrompt(ctx context.Context, p *Provider, row Session, id, text string, opt nativePromptOptions, files ...promptAttachment) (promptReceipt, error) {
	db := s.registry.db
	binding, err := promptBinding(p, row.Native)
	if err != nil {
		return promptReceipt{}, err
	}
	rec := promptReceipt{ID: id, binding: binding, bodyHash: handoffDigest(text), Status: "uncertain"}
	if len(files) > 0 {
		rec.bodyHash += ":" + handoffDigest(files)
	}
	if opt.Delivery != "" || len(opt.References) > 0 {
		rec.bodyHash += ":" + handoffDigest(opt)
	}
	// Observe an earlier operation even if the catalog or file has since changed.
	if existing, err := findPromptReceipt(ctx, db, id, binding); err == nil {
		if existing.bodyHash != rec.bodyHash {
			return existing, errPromptConflict
		}
		err = existing.observe(ctx, db, p, row.Native)
		return existing, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return rec, err
	}
	if opt.Delivery == "steer" && !executing(row.Status) {
		return rec, errSteerIdle
	}
	if row.ReadOnlyReview {
		if len(files) > 0 || len(opt.References) > 0 {
			return rec, errReadOnlyReview
		}
		evidence, err := p.reviewEvidence(ctx, row.Native)
		if err != nil {
			return rec, err
		}
		files = []promptAttachment{evidence}
	}
	body, command, err := p.nativeInput(ctx, opt)
	if err != nil {
		return rec, err
	}
	rec.Message = fmt.Sprintf("msg_%012x%s", (uint64(time.Now().UnixMilli())<<12)&((1<<48)-1), token()[:14])
	insert, err := db.ExecContext(ctx, `INSERT INTO prompt_receipts(request_id,binding,body_hash,message_id,status) VALUES(?,?,?,?,'uncertain') ON CONFLICT(request_id) DO NOTHING`, id, binding, rec.bodyHash, rec.Message)
	if err != nil {
		return rec, err
	}
	n, err := insert.RowsAffected()
	if err != nil {
		return rec, err
	}
	if n == 0 {
		old, err := findPromptReceipt(ctx, db, id, binding)
		if err != nil {
			return old, err
		}
		if old.bodyHash != rec.bodyHash {
			return old, errPromptConflict
		}
		err = old.observe(ctx, db, p, row.Native)
		return old, err
	}
	s.mu.Lock()
	s.submitting[row.Key] = true
	s.mu.Unlock()
	if opt.Delivery != "steer" && !row.ReadOnlyReview {
		s.recordTurnCheckpoint(ctx, row, rec.Message, text)
	}
	value, err := p.dispatchNativeInput(ctx, row.Native, text, row.Agent, row.Model, row.Variant, rec.Message, body, command, files...)
	status := "accepted"
	if err != nil {
		if !errors.Is(handoffWriteError(err), errHandoffRejected) {
			return rec, nil
		}
		s.mu.Lock()
		delete(s.submitting, row.Key)
		s.mu.Unlock()
		status = "rejected"
	} else if command == "" && !rec.inboxMatch(row.Native, object(p.unwrap(value))) {
		return rec, nil
	}
	err = rec.settle(ctx, db, status)
	return rec, err
}
