package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A preset is a choice of Provider, model and agent under a name the user gave
// it, with what an agent of that role is told. The web fills in the choice,
// where the user sees and changes it; the Daemon adds the instructions. A
// session keeps those it was opened with: a preset that changes later says
// nothing to sessions under way.

const (
	presetLimit        = 50
	presetNameRunes    = 60
	presetInstructions = 8 << 10 // bytes
	presetChoiceBytes  = 512
)

type agentPreset struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Variant      string `json:"variant,omitempty"`
	Agent        string `json:"agent"`
	Instructions string `json:"instructions,omitempty"`
	// Revision is that of the preset a change was made to: one that another
	// browser changed meanwhile is not overwritten.
	Revision int64 `json:"revision"`
	Updated  int64 `json:"updated"`
}

// role is what a session is told of the preset it was opened with.
type role struct{ name, text string }

var errPresetGone = refuse(http.StatusConflict, "역할 프리셋이 삭제되었습니다. 다시 고르세요.")

const presetColumns = "id,name,provider,model,variant,agent,instructions,revision,updated"

func scanPreset(scan func(...any) error) (p agentPreset, err error) {
	return p, scan(&p.ID, &p.Name, &p.Provider, &p.Model, &p.Variant, &p.Agent, &p.Instructions, &p.Revision, &p.Updated)
}

func (s *State) preset(ctx context.Context, id string) (agentPreset, error) {
	return scanPreset(s.registry.db.QueryRowContext(ctx, "SELECT "+presetColumns+" FROM agent_presets WHERE id=?", id).Scan)
}

// presetRole is the role of the preset a session is about to be opened with;
// nil without one, or when it has no instructions.
func (s *State) presetRole(ctx context.Context, id string) (*role, error) {
	if id == "" {
		return nil, nil
	}
	p, err := s.preset(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, errPresetGone
	case err != nil:
		return nil, refuse(http.StatusInternalServerError, "역할 프리셋을 읽지 못했습니다.")
	case p.Instructions == "":
		return nil, nil
	}
	return &role{p.Name, p.Instructions}, nil
}

// check puts a preset into the form it is stored in, or says what is wrong.
func (p *agentPreset) check() *requestError {
	p.Name = strings.TrimSpace(p.Name)
	p.Instructions = strings.TrimSpace(strings.ReplaceAll(p.Instructions, "\r\n", "\n"))
	switch {
	case p.Name == "" || utf8.RuneCountInString(p.Name) > presetNameRunes || strings.ContainsFunc(p.Name, unicode.IsControl):
		return refuse(http.StatusBadRequest, fmt.Sprintf("프리셋 이름은 한 줄, %d자까지 쓸 수 있습니다.", presetNameRunes))
	case len(p.Instructions) > presetInstructions:
		return refuse(http.StatusBadRequest, "지침은 8KB까지 쓸 수 있습니다.")
	case !utf8.ValidString(p.Instructions) || strings.ContainsRune(p.Instructions, 0):
		return refuse(http.StatusBadRequest, "지침에 쓸 수 없는 문자가 있습니다.")
	case p.Provider == "":
		return refuse(http.StatusBadRequest, "프리셋에서 쓸 Provider를 고르세요.")
	case slices.ContainsFunc([]string{p.Provider, p.Model, p.Variant, p.Agent}, func(v string) bool {
		return len(v) > presetChoiceBytes || strings.ContainsFunc(v, unicode.IsControl)
	}):
		return refuse(http.StatusBadRequest, "프리셋의 모델과 Agent 모드를 다시 고르세요.")
	}
	return nil
}

func (s *State) presetRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/presets", s.listPresets)
	mux.HandleFunc("POST /api/presets", func(w http.ResponseWriter, r *http.Request) { s.savePreset(w, r, "") })
	mux.HandleFunc("PUT /api/presets/{id}", func(w http.ResponseWriter, r *http.Request) { s.savePreset(w, r, r.PathValue("id")) })
	mux.HandleFunc("DELETE /api/presets/{id}", s.deletePreset)
}

func (s *State) listPresets(w http.ResponseWriter, r *http.Request) {
	rows, err := s.registry.db.QueryContext(r.Context(), "SELECT "+presetColumns+" FROM agent_presets ORDER BY name COLLATE NOCASE,id")
	out := []agentPreset{}
	if err == nil {
		defer rows.Close()
		for rows.Next() && err == nil {
			var p agentPreset
			p, err = scanPreset(rows.Scan)
			out = append(out, p)
		}
		err = errors.Join(err, rows.Err())
	}
	if err != nil {
		http.Error(w, "역할 프리셋을 읽지 못했습니다.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// savePreset adds a preset, or changes the one with an ID.
func (s *State) savePreset(w http.ResponseWriter, r *http.Request, id string) {
	var in agentPreset
	if !inputLimit(w, r, &in, 32<<10) {
		return
	}
	if refusal := in.check(); refusal != nil {
		http.Error(w, refusal.message, refusal.status)
		return
	}
	in.Updated = time.Now().UnixMilli()
	refusal, err := s.storePreset(r.Context(), &in, id)
	switch {
	case refusal != nil:
		http.Error(w, refusal.message, refusal.status)
	case err != nil:
		http.Error(w, "역할 프리셋을 저장하지 못했습니다.", http.StatusInternalServerError)
	default:
		s.presetsChanged()
		writeJSON(w, in)
	}
}

func (s *State) storePreset(ctx context.Context, p *agentPreset, id string) (*requestError, error) {
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var count, same int
	if err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(name=? COLLATE NOCASE AND id<>?),0) FROM agent_presets", p.Name, id).Scan(&count, &same); err != nil {
		return nil, err
	}
	if same > 0 {
		return refuse(http.StatusConflict, "같은 이름의 프리셋이 있습니다. 다른 이름을 쓰세요."), nil
	}
	if id == "" {
		if count >= presetLimit {
			return refuse(http.StatusConflict, fmt.Sprintf("프리셋은 %d개까지 만들 수 있습니다.", presetLimit)), nil
		}
		p.ID, p.Revision = "pre_"+token()[:16], 1
		_, err = tx.ExecContext(ctx, "INSERT INTO agent_presets("+presetColumns+") VALUES(?,?,?,?,?,?,?,?,?)",
			p.ID, p.Name, p.Provider, p.Model, p.Variant, p.Agent, p.Instructions, p.Revision, p.Updated)
	} else {
		var now int64
		err = tx.QueryRowContext(ctx, "SELECT revision FROM agent_presets WHERE id=?", id).Scan(&now)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return refuse(http.StatusNotFound, "역할 프리셋을 찾을 수 없습니다."), nil
		case err != nil:
			return nil, err
		case now != p.Revision:
			return refuse(http.StatusConflict, "다른 화면에서 이 프리셋을 바꿨습니다. 새로고침한 뒤 다시 고치세요."), nil
		}
		p.ID, p.Revision = id, now+1
		_, err = tx.ExecContext(ctx, "UPDATE agent_presets SET name=?,provider=?,model=?,variant=?,agent=?,instructions=?,revision=?,updated=? WHERE id=?",
			p.Name, p.Provider, p.Model, p.Variant, p.Agent, p.Instructions, p.Revision, p.Updated, id)
	}
	if err != nil {
		return nil, err
	}
	return nil, tx.Commit()
}

// deletePreset removes a preset no schedule opens its sessions with. Sessions
// keep the role they have.
func (s *State) deletePreset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.registry.db.ExecContext(r.Context(), "DELETE FROM agent_presets WHERE id=?1 AND NOT EXISTS (SELECT 1 FROM prompt_schedules WHERE preset=?1)", id)
	var gone int64
	if err == nil {
		gone, err = res.RowsAffected()
	}
	if err == nil && gone == 0 {
		_, err = s.preset(r.Context(), id)
		if err == nil {
			http.Error(w, "예약에서 쓰는 프리셋입니다. 예약에서 다른 프리셋을 고른 뒤 삭제하세요.", http.StatusConflict)
			return
		}
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "역할 프리셋을 찾을 수 없습니다.", http.StatusNotFound)
	case err != nil:
		http.Error(w, "역할 프리셋을 지우지 못했습니다.", http.StatusInternalServerError)
	default:
		s.presetsChanged()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *State) presetsChanged() {
	s.mu.Lock()
	s.emit("", "presets", obj{})
	s.mu.Unlock()
}

// giveRole stores the role of a session that was just opened.
func (s *State) giveRole(ctx context.Context, session string, r *role) error {
	if r == nil {
		return nil
	}
	_, err := s.registry.db.ExecContext(ctx, "INSERT INTO session_roles(session,name,text,sent) VALUES(?,?,?,0) ON CONFLICT(session) DO UPDATE SET name=excluded.name,text=excluded.text,sent=0", session, r.name, r.text)
	return err
}
