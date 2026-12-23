package ade

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ez-code/internal/tasks"
)

// taskToolFixture is the scoped fixture with both Projects registered, the
// task service, and an agent child that ses_owner sent out.
type taskToolFixture struct {
	scopedFixture
	*toolBridge
	t *testing.T
}

func newTaskToolFixture(t *testing.T) taskToolFixture {
	t.Helper()
	f := taskToolFixture{scopedFixture: createScopedFixture(t), t: t}
	db := f.s.registry.db
	if _, err := db.Exec(`INSERT INTO projects(id,name,directory,repository) VALUES('far','Far',?,'');
		INSERT INTO workspaces(id,project,directory,git_common) VALUES('workspace-far','far',?,'')`, f.farMain.Directory, f.farMain.Directory); err != nil {
		t.Fatal(err)
	}
	admission, err := openReleaseAdmission(db)
	if err != nil {
		t.Fatal(err)
	}
	f.s.tasks = newTaskService(f.s, db, admission)
	child := f.s.sessions["provider~ses_side"]
	child.ParentNative, child.Title = "ses_owner", "An agent"
	f.s.sessions[child.Key] = child
	if f.toolBridge, err = f.b.startMCPBridge(t.Context(), f.p); err != nil {
		t.Fatal(err)
	}
	return f
}

// call runs a tool with the key of a session, and says what the agent reads
// and whether it is a failure.
func (f taskToolFixture) call(key, tool, args string) (text string, failed bool) {
	f.t.Helper()
	bridge := bridgeFixture{surfaceFixture: f.surfaceFixture, toolBridge: f.toolBridge}
	bridge.secret = key
	code, raw := bridge.send(f.t.Context(), "POST", bridgeCall(tool, args, ""))
	var answer struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if err := json.Unmarshal([]byte(raw), &answer); code != http.StatusOK || err != nil || len(answer.Result.Content) != 1 {
		f.t.Fatalf("%s: %d %s", tool, code, raw)
	}
	return answer.Result.Content[0].Text, answer.Result.IsError
}

func (f taskToolFixture) list(project string) tasks.List {
	f.t.Helper()
	place, err := f.s.tasks.place(f.t.Context(), project)
	if err != nil {
		f.t.Fatal(err)
	}
	list, err := f.s.tasks.store.List(f.t.Context(), place)
	if err != nil {
		f.t.Fatal(err)
	}
	return list
}

func (f taskToolFixture) watermark() (n int64) {
	f.t.Helper()
	if err := f.s.registry.db.QueryRow("SELECT watermark FROM release_activity").Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestAgentsWorkWithTheTasksOfTheirProject(t *testing.T) {
	f := newTaskToolFixture(t)
	owner, far := f.key("ses_owner", ""), f.key("ses_far", "")
	if text, failed := f.call(far, "ez_task_propose", `{"title":"Fix the far build"}`); failed {
		t.Fatal(text)
	}
	if text, failed := f.call(owner, "ez_tasks", `{}`); failed || strings.Contains(text, "far build") {
		t.Fatalf("another Project's task: %s", text)
	}
	if text, failed := f.call(far, "ez_tasks", `{}`); failed || !strings.Contains(text, "Fix the far build") {
		t.Fatalf("its own task: %s", text)
	}
	if n := len(f.list("demo").Tasks); n != 0 {
		t.Fatalf("demo has %d tasks", n)
	}
	// The one the key is for counts, whatever the model says.
	if text, failed := f.call(owner, "ez_tasks", `{"session_id":"ses_far"}`); !failed {
		t.Fatalf("an unknown argument was taken: %s", text)
	}
	for name, key := range map[string]string{"no session": f.key("", ""), "another folder": f.key("ses_owner", "/elsewhere"), "unknown session": f.key("ses_none", "")} {
		for _, tool := range []string{"ez_tasks", "ez_task_propose"} {
			if text, failed := f.call(key, tool, `{"title":"x"}`); !failed || strings.Contains(text, "unknown field") {
				t.Errorf("%s with the key of %s: %s", tool, name, text)
			}
		}
	}
}

func TestAnAgentSpeaksForTheSessionTheUserKnows(t *testing.T) {
	f := newTaskToolFixture(t)
	if text, failed := f.call(f.key("ses_side", ""), "ez_task_propose", `{"title":"Found by an agent"}`); failed {
		t.Fatal(text)
	}
	row := f.list("demo").Tasks[0]
	if row.Status != tasks.Proposed || row.Author != tasks.Agent || len(row.Links) != 1 || row.Links[0].Target != "provider~ses_owner" || row.Links[0].Label != "Session ses_owner" {
		t.Fatalf("proposed task = %+v", row)
	}
}

func TestAReviewSessionChangesNoTask(t *testing.T) {
	f := newTaskToolFixture(t)
	if text, failed := f.call(f.key("ses_owner", ""), "ez_note_write", `{"title":"Port","text":"The server is on 5173"}`); failed {
		t.Fatal(text)
	}
	review := f.key("ses_review", "")
	if text, failed := f.call(review, "ez_notes", `{}`); failed || !strings.Contains(text, "Port") {
		t.Fatalf("a review reads: %s", text)
	}
	if text, failed := f.call(review, "ez_task_propose", `{"title":"x"}`); !failed || text != errTasksReadOnly.Error() {
		t.Fatalf("a review proposes: %s", text)
	}
	sent := f.s.sessions["provider~ses_side"]
	sent.ParentNative = "ses_review"
	f.s.sessions[sent.Key] = sent
	if text, failed := f.call(f.key("ses_side", ""), "ez_task_propose", `{"title":"x"}`); !failed || text != errTasksReadOnly.Error() {
		t.Fatalf("an agent of a review proposes: %s", text)
	}
	if n := len(f.list("demo").Tasks); n != 0 {
		t.Fatalf("demo has %d tasks", n)
	}
}

// A rollback puts the registry of before the update back only when nothing
// happened since: what an agent writes counts, what it reads does not. While
// an update holds the Daemon nothing is written.
func TestWhatAgentsWriteIsActivity(t *testing.T) {
	f := newTaskToolFixture(t)
	key := f.key("ses_owner", "")
	before := f.watermark()
	f.call(key, "ez_tasks", `{}`)
	if f.watermark() != before {
		t.Fatal("reading counts as activity")
	}
	if text, failed := f.call(key, "ez_task_propose", `{"title":"x"}`); failed || f.watermark() != before+1 {
		t.Fatalf("watermark %d after %d: %s", f.watermark(), before, text)
	}
	f.s.tasks.admission.holder = "an update"
	if text, failed := f.call(key, "ez_task_propose", `{"title":"y"}`); !failed || text != errTasksUnavailable.Error() {
		t.Fatalf("during an update: %s", text)
	}
	if text, failed := f.call(key, "ez_tasks", `{}`); failed {
		t.Fatalf("reading during an update: %s", text)
	}
	if n := len(f.list("demo").Tasks); n != 1 {
		t.Fatalf("demo has %d tasks", n)
	}
}

func TestThePluginRunsTheTaskTools(t *testing.T) {
	f := newTaskToolFixture(t)
	ask := func(call, tool, input string) (int, string) {
		t.Helper()
		out := f.post(t.Context(), "/native/tools", surfaceJSON(obj{"session": "ses_owner", "message": "msg_" + call, "call": call,
			"directory": f.main.Directory, "tool": tool, "input": json.RawMessage(input)}))
		if out.err != nil {
			t.Fatal(out.err)
		}
		var answer struct{ Text string }
		if json.Unmarshal(out.body, &answer) == nil {
			return out.code, answer.Text
		}
		return out.code, string(out.body)
	}
	if code, text := ask("ez_task_propose-1", "ez_task_propose", `{"title":"From OpenCode"}`); code != 200 || !strings.Contains(text, "1") {
		t.Fatalf("propose: %d %s", code, text)
	}
	if code, text := ask("ez_tasks-1", "ez_tasks", `{"task":1}`); code != 200 || !strings.Contains(text, "From OpenCode") {
		t.Fatalf("read: %d %s", code, text)
	}
	// A refusal is an answer, too: it says what the agent can do instead.
	if code, text := ask("ez_tasks-2", "ez_tasks", `{"task":99}`); code != 200 || !strings.Contains(text, "no task #99") {
		t.Fatalf("unknown task: %d %s", code, text)
	}
	for name, at := range map[string][3]string{
		"a call of another tool": {"ez_tasks-3", "ez_task_propose", `{"title":"x"}`},
		"no such call":           {"other", "ez_tasks", `{}`},
	} {
		if code, text := ask(at[0], at[1], at[2]); code != http.StatusConflict {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	if code, text := ask("ez_surface-1", "ez_surface", `{}`); code != http.StatusBadRequest {
		t.Errorf("a tool that is none of these: %d %s", code, text)
	}
	if n := len(f.list("demo").Tasks); n != 1 {
		t.Fatalf("demo has %d tasks", n)
	}
}

// The three ways to an agent describe the tools with the same words.
func TestTheToolDefinitionsReachThePluginAndPi(t *testing.T) {
	want, _ := json.Marshal(projectToolList())
	profile := t.TempDir()
	if err := os.Mkdir(filepath.Join(profile, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareNativeSurfaceTool(Config{Protocol: "v2", Profile: profile}, "/tmp/private.sock", strings.Repeat("proof", 12)); err != nil {
		t.Fatal(err)
	}
	module, err := os.ReadFile(filepath.Join(profile, "config/ez-code-surface-kit/tools.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	list, ok := strings.CutPrefix(string(module), managedNativeSurface+"export default ")
	if list, ok = strings.CutSuffix(list, ";\n"); !ok || list != string(want) {
		t.Fatalf("tools.mjs = %.300s", module)
	}
	path, err := installPiSurfaceExtension(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	extension, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(extension), "\nconst projectTools = "+string(want)+";\n") {
		t.Fatalf("the Pi extension has other definitions (%v)", err)
	}
	for _, tool := range tasks.Tools() {
		if !strings.HasPrefix(tool.Name, "ez_") || !json.Valid(tool.Input) {
			t.Errorf("tool %s", tool.Name)
		}
	}
}

func TestTasksWithoutTheService(t *testing.T) {
	f := newTaskToolFixture(t)
	f.s.tasks = nil
	if text, failed := f.call(f.key("ses_owner", ""), "ez_tasks", `{}`); !failed || text != errTasksUnavailable.Error() {
		t.Fatalf("without the service: %s", text)
	}
	if err := f.s.purgeSession(context.Background(), f.s.sessions["provider~ses_owner"], ""); err != nil {
		t.Fatal(err)
	}
}
