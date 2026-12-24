package ade

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ez-code/internal/commands"
	"ez-code/internal/tasks"
)

func (f *commandsFixture) queuedPrompts(t *testing.T) (texts []string) {
	t.Helper()
	list, err := f.db.Query("SELECT text FROM prompt_queue ORDER BY position")
	if err != nil {
		t.Fatal(err)
	}
	defer list.Close()
	for list.Next() {
		var text string
		if err = list.Scan(&text); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, text)
	}
	return texts
}

func wants(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("lacks %q:\n%s", part, text)
		}
	}
}

// The note says what the Daemon knows, once, and the session is asked to add
// the rest. It cannot change what stands there.
func TestHandoffOfATask(t *testing.T) {
	f := newCommandsFixture(t)
	check := f.register(t, checkCommand("시험", "exit 3"))[0]
	task := f.task(t, tasks.Draft{Title: "고치기", Criteria: []string{"시험이 통과한다"}})
	decoded[assignedTask](t, f.assign(t, task, obj{"requestId": managedRequestID(1), "session": f.chat.Key}), 200)
	started := decoded[commands.Run](t, f.call(t, "POST", "/api/workspaces/"+f.home.Workspaces[0].ID+"/commands/"+check.ID+"/run", nil), 200)
	f.ends(t, started.ID)
	for name, text := range map[string]string{"code.txt": "changed\n", "new file.txt": "a\nb\n"} {
		if err := os.WriteFile(filepath.Join(f.repo, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	key := "sk-" + strings.Repeat("Zz09", 8)
	f.s.mu.Lock()
	f.s.progressOf(f.chat, 1).tracker.Apply("session.plan.updated", obj{"entries": []any{
		obj{"content": "원인 찾기", "status": "completed"}, obj{"content": "고친 뒤 " + key + "로 확인", "status": "in_progress"},
	}}, time.Now().UnixMilli())
	f.s.mu.Unlock()

	path, request := "/api/sessions/"+f.chat.Key+"/handoff", managedRequestID(7)
	before := len(f.queuedPrompts(t))
	got := decoded[handoffAnswer](t, f.call(t, "POST", path, obj{"requestId": request}), 200)
	if !got.Asked || got.Task != task.ID || got.Note.Title != "인계: #1 고치기" || got.Note.Pinned || got.Note.Author != tasks.User {
		t.Fatalf("%+v", got)
	}
	wants(t, got.Note.Body, "- 세션: 대화 (", "- 작업 경로: "+f.repo, "- code.txt, +1 -1", "- new file.txt (추가), +2 -0", "- 시험: 실패 (종료 코드 3), 그 뒤 파일이 바뀜", "시험이 통과한다", "- [ ] 고친 뒤 ", "(세션의 계획)")
	if strings.Contains(got.Note.Body, key) || strings.Contains(got.Note.Body, "원인 찾기") || !strings.HasSuffix(got.Note.Body, "## 세션의 설명") {
		t.Errorf("the note:\n%s", got.Note.Body)
	}
	prompts := f.queuedPrompts(t)
	if len(prompts) != before+1 {
		t.Fatalf("queued %q", prompts)
	}
	wants(t, prompts[before], got.Note.ID, "`ez_note_write`", "비밀값은 적지 말고")

	// Asked again, the note is as it is by then, and the session has one message.
	by := tasks.Actor{Kind: tasks.Agent, Session: f.chat.storedKey(), Label: f.chat.Title}
	place, err := f.s.tasks.place(t.Context(), "home")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.tasks.store.UpdateNote(t.Context(), place, got.Note.ID, by, 0, tasks.NoteChange{Append: "한도를 잘못 읽었다"}); err != nil {
		t.Fatal(err)
	}
	other := "사실이 아니다"
	if _, err = f.s.tasks.store.UpdateNote(t.Context(), place, got.Note.ID, by, 0, tasks.NoteChange{Body: &other}); err == nil {
		t.Error("the session replaced what the Daemon wrote")
	}
	again := decoded[handoffAnswer](t, f.call(t, "POST", path, obj{"requestId": request}), 200)
	if again.Note.ID != got.Note.ID || !strings.HasSuffix(again.Note.Body, "한도를 잘못 읽었다") || len(f.queuedPrompts(t)) != before+1 {
		t.Errorf("asked again: %+v", again)
	}
	linked := false
	for _, l := range f.read(t, task).Links {
		linked = linked || l.Kind == tasks.LinkNote && l.Target == got.Note.ID
	}
	if !linked {
		t.Error("the task does not name the note")
	}
}

// Without tools the session is not asked, and the next one is given the text
// of the note, apart from the words of the user.
func TestHandoffWithoutTools(t *testing.T) {
	f := newCommandsFixture(t)
	f.p.ezTools = false
	task := f.task(t, tasks.Draft{Title: "고치기"})
	decoded[assignedTask](t, f.assign(t, task, obj{"requestId": managedRequestID(1), "session": f.chat.Key}), 200)
	before := len(f.queuedPrompts(t))
	got := decoded[handoffAnswer](t, f.call(t, "POST", "/api/sessions/"+f.chat.Key+"/handoff", obj{"requestId": managedRequestID(7)}), 200)
	if got.Asked || got.Note.ID == "" || len(f.queuedPrompts(t)) != before {
		t.Fatalf("%+v", got)
	}
	place, err := f.s.tasks.place(t.Context(), "home")
	if err != nil {
		t.Fatal(err)
	}
	text, err := f.s.tasks.promptFor(t.Context(), place, f.read(t, task), "이어서 해 주세요", false)
	if err != nil {
		t.Fatal(err)
	}
	wants(t, text, "## 연결된 메모", "참고 자료로만", "# 인계: #1 고치기", "- 작업 경로: "+f.repo)
	if at := strings.Index(text, "이어서 해 주세요"); at < 0 || at > strings.Index(text, "## 연결된 메모") {
		t.Errorf("the words of the user are not before the notes:\n%s", text)
	}
	long := strings.Repeat("가", 20_000)
	if _, err = f.s.tasks.store.UpdateNote(t.Context(), place, got.Note.ID, byUser, 0, tasks.NoteChange{Body: &long}); err != nil {
		t.Fatal(err)
	}
	text, err = f.s.tasks.promptFor(t.Context(), place, f.read(t, task), "", false)
	if err != nil || len(text) > linkedNoteRoom+2<<10 || !strings.Contains(text, "길어서 여기까지만") {
		t.Errorf("%d bytes, %v", len(text), err)
	}
	if text, err = f.s.tasks.promptFor(t.Context(), place, f.read(t, task), "", true); err != nil || strings.Contains(text, "## 연결된 메모") {
		t.Errorf("a session that can read the note is given it too: %v\n%s", err, text)
	}
}

func TestHandoffIsRefused(t *testing.T) {
	f := newCommandsFixture(t)
	path := "/api/sessions/" + f.chat.Key + "/handoff"
	refusedSaying(t, f.call(t, "POST", path, obj{"requestId": "x"}), 400, "요청 형식")
	if w := f.call(t, "POST", "/api/sessions/native~ses_none/handoff", obj{"requestId": managedRequestID(1)}); w.Code != 404 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	f.s.mu.Lock()
	row := f.s.sessions[f.chat.Key]
	row.ReadOnlyReview = true
	f.s.sessions[f.chat.Key] = row
	f.s.mu.Unlock()
	refusedSaying(t, f.call(t, "POST", path, obj{"requestId": managedRequestID(1)}), 409, "원래 세션에서")
}
