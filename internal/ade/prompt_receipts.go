package ade

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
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

func initPromptReceipts(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS prompt_receipts(
		request_id TEXT PRIMARY KEY, binding TEXT NOT NULL, body_hash TEXT NOT NULL,
		message_id TEXT NOT NULL UNIQUE, status TEXT NOT NULL CHECK(status IN ('uncertain','accepted','rejected')))`)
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

func findPromptReceipt(ctx context.Context, db *sql.DB, id, binding string) (promptReceipt, error) {
	rec := promptReceipt{ID: id}
	err := db.QueryRowContext(ctx, `SELECT binding,body_hash,message_id,status FROM prompt_receipts WHERE request_id=?`, id).
		Scan(&rec.binding, &rec.bodyHash, &rec.Message, &rec.Status)
	if err == nil && rec.binding != binding {
		return rec, errPromptConflict
	}
	return rec, err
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
	} else if p.v2() && nativeStatus(err) == http.StatusNotFound {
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
	} else if p.v2() && command == "" && !rec.inboxMatch(row.Native, object(p.unwrap(value))) {
		return rec, nil
	}
	err = rec.settle(ctx, db, status)
	return rec, err
}
