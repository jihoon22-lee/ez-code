package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A promptSnippet is a reusable text template the user triggers via "/" in the
// Composer (e.g. "/review" expands into a multi-line checklist). Stored in the
// app registry DB (prompt_snippets) so snippets stay available across Projects.

const (
	snippetLimit         = 100
	snippetShortcutRunes = 40
	snippetTitleRunes    = 80
	snippetBodyBytes     = 16 << 10
)

type promptSnippet struct {
	ID       string `json:"id"`
	Shortcut string `json:"shortcut"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Revision int64  `json:"revision"`
	Updated  int64  `json:"updated"`
}

const snippetColumns = "id,shortcut,title,body,revision,updated"

func scanSnippet(scan func(...any) error) (p promptSnippet, err error) {
	return p, scan(&p.ID, &p.Shortcut, &p.Title, &p.Body, &p.Revision, &p.Updated)
}

func validSnippetShortcut(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > snippetShortcutRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' || r == '\\' || r == '@' {
			return false
		}
	}
	return true
}

func (p *promptSnippet) check() *requestError {
	p.Shortcut = strings.TrimPrefix(strings.TrimSpace(p.Shortcut), "/")
	p.Title = strings.TrimSpace(p.Title)
	p.Body = strings.TrimSpace(strings.ReplaceAll(p.Body, "\r\n", "\n"))
	switch {
	case !validSnippetShortcut(p.Shortcut):
		return refuse(http.StatusBadRequest, fmt.Sprintf("단축 이름은 공백·'/' 없이 %d자까지 입력할 수 있습니다.", snippetShortcutRunes))
	case p.Title == "" || utf8.RuneCountInString(p.Title) > snippetTitleRunes || strings.ContainsFunc(p.Title, unicode.IsControl):
		return refuse(http.StatusBadRequest, fmt.Sprintf("스니펫 제목은 한 줄, %d자까지 쓸 수 있습니다.", snippetTitleRunes))
	case p.Body == "":
		return refuse(http.StatusBadRequest, "스니펫 본문을 입력하세요.")
	case len(p.Body) > snippetBodyBytes:
		return refuse(http.StatusBadRequest, "스니펫 본문은 16KB까지 쓸 수 있습니다.")
	case !utf8.ValidString(p.Body) || strings.ContainsRune(p.Body, 0):
		return refuse(http.StatusBadRequest, "스니펫 본문에 쓸 수 없는 문자가 있습니다.")
	}
	return nil
}

func (s *State) snippetRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/snippets", s.listSnippets)
	mux.HandleFunc("POST /api/snippets", func(w http.ResponseWriter, r *http.Request) { s.saveSnippet(w, r, "") })
	mux.HandleFunc("PUT /api/snippets/{id}", func(w http.ResponseWriter, r *http.Request) { s.saveSnippet(w, r, r.PathValue("id")) })
	mux.HandleFunc("DELETE /api/snippets/{id}", s.deleteSnippet)
}

func (s *State) listSnippets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.registry.db.QueryContext(r.Context(), "SELECT "+snippetColumns+" FROM prompt_snippets ORDER BY shortcut COLLATE NOCASE,id")
	out := []promptSnippet{}
	if err == nil {
		defer rows.Close()
		for rows.Next() && err == nil {
			var item promptSnippet
			item, err = scanSnippet(rows.Scan)
			out = append(out, item)
		}
		err = errors.Join(err, rows.Err())
	}
	if err != nil {
		http.Error(w, "프롬프트 스니펫을 읽지 못했습니다.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func (s *State) saveSnippet(w http.ResponseWriter, r *http.Request, id string) {
	var in promptSnippet
	if !inputLimit(w, r, &in, 32<<10) {
		return
	}
	if refusal := in.check(); refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	in.Updated = time.Now().UnixMilli()
	refusal, err := s.storeSnippet(r.Context(), &in, id)
	switch {
	case refusal != nil:
		http.Error(w, refusal.message, refusal.status)
	case err != nil:
		http.Error(w, "프롬프트 스니펫을 저장하지 못했습니다.", http.StatusInternalServerError)
	default:
		s.snippetsChanged()
		writeJSON(w, in)
	}
}

func (s *State) storeSnippet(ctx context.Context, p *promptSnippet, id string) (*requestError, error) {
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var count, same int
	if err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(shortcut=? COLLATE NOCASE AND id<>?),0) FROM prompt_snippets", p.Shortcut, id).Scan(&count, &same); err != nil {
		return nil, err
	}
	if same > 0 {
		return refuse(http.StatusConflict, "같은 단축 이름의 스니펫이 이미 있습니다."), nil
	}
	if id == "" {
		if count >= snippetLimit {
			return refuse(http.StatusConflict, fmt.Sprintf("프롬프트 스니펫은 %d개까지 만들 수 있습니다.", snippetLimit)), nil
		}
		p.ID, p.Revision = "snp_"+token()[:16], 1
		_, err = tx.ExecContext(ctx, "INSERT INTO prompt_snippets("+snippetColumns+") VALUES(?,?,?,?,?,?)",
			p.ID, p.Shortcut, p.Title, p.Body, p.Revision, p.Updated)
	} else {
		var now int64
		err = tx.QueryRowContext(ctx, "SELECT revision FROM prompt_snippets WHERE id=?", id).Scan(&now)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return refuse(http.StatusNotFound, "프롬프트 스니펫을 찾을 수 없습니다."), nil
		case err != nil:
			return nil, err
		case now != p.Revision:
			return refuse(http.StatusConflict, "다른 화면에서 이 스니펫을 수정했습니다. 새로고침한 뒤 다시 저장하세요."), nil
		}
		p.ID, p.Revision = id, now+1
		_, err = tx.ExecContext(ctx, "UPDATE prompt_snippets SET shortcut=?,title=?,body=?,revision=?,updated=? WHERE id=?",
			p.Shortcut, p.Title, p.Body, p.Revision, p.Updated, id)
	}
	if err != nil {
		return nil, err
	}
	return nil, tx.Commit()
}

func (s *State) deleteSnippet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.registry.db.ExecContext(r.Context(), "DELETE FROM prompt_snippets WHERE id=?", id)
	var gone int64
	if err == nil {
		gone, err = res.RowsAffected()
	}
	switch {
	case err != nil:
		http.Error(w, "프롬프트 스니펫을 삭제하지 못했습니다.", http.StatusInternalServerError)
	case gone == 0:
		http.Error(w, "프롬프트 스니펫을 찾을 수 없습니다.", http.StatusNotFound)
	default:
		s.snippetsChanged()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *State) snippetsChanged() {
	s.mu.Lock()
	s.emit("", "snippets", obj{})
	s.mu.Unlock()
}
