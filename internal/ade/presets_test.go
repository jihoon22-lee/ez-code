package ade

import (
	"net/http"
	"strings"
	"testing"

	"ez-code/internal/tasks"
)

func (f *assignFixture) savePreset(t *testing.T, in obj) agentPreset {
	t.Helper()
	return decoded[agentPreset](t, f.call(t, "POST", "/api/presets", in), http.StatusOK)
}

func reviewerPreset(extra obj) obj {
	in := obj{"name": "검토자", "provider": "native", "model": "demo/demo", "agent": "build", "instructions": "고치지 말고 의견만 쓴다."}
	for k, v := range extra {
		in[k] = v
	}
	return in
}

func TestPresetsAreKept(t *testing.T) {
	f := newAssignFixture(t)
	f.s.presetRoutes(f.mux)
	one := f.savePreset(t, reviewerPreset(obj{"name": "  검토자 ", "instructions": "\r\n고치지 말고\r\n의견만 쓴다.\n"}))
	if one.Name != "검토자" || one.Instructions != "고치지 말고\n의견만 쓴다." || one.Revision != 1 || one.ID == "" {
		t.Fatal(one)
	}
	for want, in := range map[string]obj{
		"같은 이름의 프리셋":   reviewerPreset(nil),
		"60자까지":        reviewerPreset(obj{"name": strings.Repeat("가", 61)}),
		"한 줄":          reviewerPreset(obj{"name": "두\n줄"}),
		"8KB까지":        reviewerPreset(obj{"name": "긴 것", "instructions": strings.Repeat("a", presetInstructions+1)}),
		"쓸 수 없는 문자":    reviewerPreset(obj{"name": "빈 글자", "instructions": "a\x00b"}),
		"Provider를 고르": reviewerPreset(obj{"name": "없음", "provider": ""}),
		"모델과 Agent":    reviewerPreset(obj{"name": "모델", "model": "a\nb"}),
	} {
		w := f.call(t, "POST", "/api/presets", in)
		if w.Code < 400 || w.Code >= 500 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%d %s, want %s", w.Code, w.Body, want)
		}
	}
	path := "/api/presets/" + one.ID
	two := decoded[agentPreset](t, f.call(t, "PUT", path, reviewerPreset(obj{"name": "검토", "revision": 1})), http.StatusOK)
	if two.ID != one.ID || two.Revision != 2 || two.Name != "검토" {
		t.Error(two)
	}
	refusedSaying(t, f.call(t, "PUT", path, reviewerPreset(obj{"revision": 1})), http.StatusConflict, "다른 화면에서")
	refusedSaying(t, f.call(t, "PUT", "/api/presets/pre_none", reviewerPreset(nil)), http.StatusNotFound, "찾을 수 없습니다")
	f.savePreset(t, reviewerPreset(obj{"name": "개발자"}))
	if list := decoded[[]agentPreset](t, f.call(t, "GET", "/api/presets", nil), http.StatusOK); len(list) != 2 || list[0].Name != "개발자" || list[1] != two {
		t.Error(list)
	}
	if w := f.call(t, "DELETE", path, nil); w.Code != http.StatusNoContent {
		t.Error(w.Code, w.Body)
	}
	refusedSaying(t, f.call(t, "DELETE", path, nil), http.StatusNotFound, "찾을 수 없습니다")
}

// A session is told the role it was opened with, whatever becomes of the preset.
func TestARoleGoesWithTheFirstMessage(t *testing.T) {
	f := newAssignFixture(t)
	f.s.presetRoutes(f.mux)
	preset := f.savePreset(t, reviewerPreset(nil))
	open := func(id string) (Session, error) {
		key, _, err := f.s.createSessionInStore(t.Context(), nil, sessionRequest{Provider: "native", Agent: "build", Model: "demo/demo", Project: "home", Workspace: f.home.Workspaces[0].ID, Preset: id})
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		row := f.s.sessions[key]
		row.Attention.Known = true
		return row, err
	}
	row, err := open(preset.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = open("pre_none"); err != errPresetGone {
		t.Errorf("with a preset nobody has: %v", err)
	}
	decoded[agentPreset](t, f.call(t, "PUT", "/api/presets/"+preset.ID, reviewerPreset(obj{"instructions": "이제 고친다.", "revision": 1})), http.StatusOK)
	place, err := f.s.tasks.place(t.Context(), "home")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.tasks.store.CreateNote(t.Context(), place, "home", tasks.Actor{Kind: tasks.User}, tasks.NoteDraft{Title: "말투", Body: "존댓말로 쓴다.", Pinned: true}); err != nil {
		t.Fatal(err)
	}
	got := f.briefed(t, row)
	if text := got[roleFile]; !strings.Contains(text, "# 이 세션의 역할: 검토자\n") || !strings.Contains(text, "고치지 말고 의견만 쓴다.") || !strings.Contains(got[pinnedNotesFile], "존댓말로") {
		t.Errorf("the first message has %q", got)
	}
	if got = f.briefed(t, row); len(got) != 0 {
		t.Errorf("told twice: %q", got)
	}
	if got = f.briefed(t, f.chat); got[roleFile] != "" {
		t.Errorf("a session without a role is told %q", got)
	}

	// After a compaction it is told once more.
	f.chat = row
	f.compacts()
	if got = f.briefed(t, row); !strings.Contains(got[roleFile], "의견만") || len(got) != 2 {
		t.Errorf("after a compaction: %q", got)
	}
	if got = f.briefed(t, row); len(got) != 0 {
		t.Errorf("told twice after a compaction: %q", got)
	}
}

// Assignments and schedules open their sessions with a preset too.
func TestPresetsInAssignmentsAndSchedules(t *testing.T) {
	f := newAssignFixture(t)
	f.s.presetRoutes(f.mux)
	preset := f.savePreset(t, reviewerPreset(nil))
	role := func(key string) (name string) {
		t.Helper()
		_ = f.db.QueryRow("SELECT name FROM session_roles WHERE session=?", f.p.storedKey(key)).Scan(&name)
		return name
	}
	task := f.task(t, tasks.Draft{Title: "검토하기"})
	given := decoded[assignedTask](t, f.assign(t, task, newSession(managedRequestID(1), obj{"preset": preset.ID})), http.StatusOK)
	if role(given.Session) != "검토자" {
		t.Errorf("the assigned session has the role %q", role(given.Session))
	}
	refusedSaying(t, f.assign(t, task, newSession(managedRequestID(2), obj{"preset": "pre_none"})), http.StatusConflict, "프리셋이 삭제")

	sc := f.planned(t, obj{"preset": preset.ID})
	var next, due int64
	if err := f.db.QueryRow("SELECT next,due FROM prompt_schedules WHERE id=?", sc.ID).Scan(&next, &due); err != nil || next != 0 || due == 0 {
		t.Errorf("v0.11.0 would run it without the role: next %d, due %d, %v", next, due, err)
	}
	if ran := f.due(t, sc.ID); ran.LastStatus != runQueued || role(ran.LastSession) != "검토자" {
		t.Errorf("the run: %+v, role %q", ran, role(ran.LastSession))
	}
	refusedSaying(t, f.call(t, "DELETE", "/api/presets/"+preset.ID, nil), http.StatusConflict, "예약에서 쓰는")
	refusedSaying(t, f.call(t, "POST", "/api/schedules", plan(obj{"workspace": f.home.Workspaces[0].ID, "preset": "pre_none"})), http.StatusConflict, "프리셋이 삭제")
	refusedSaying(t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"session": f.chat.Key, "provider": "", "agent": "", "model": ""}), http.StatusBadRequest, "함께 지정할 수 없습니다")
	decoded[schedule](t, f.call(t, "PATCH", "/api/schedules/"+sc.ID, obj{"preset": ""}), http.StatusOK)
	if w := f.call(t, "DELETE", "/api/presets/"+preset.ID, nil); w.Code != http.StatusNoContent {
		t.Error(w.Code, w.Body)
	}
}
