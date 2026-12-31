package ade

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// boundaryPluginHost stands in for OpenCode: it loads the plugin the way the
// pinned versions do, calls the two hooks with the events they were seen to
// send (docs/roadmap/v0.15.0-plan.md) and prints what became of each question.
const boundaryPluginHost = `
const plugin = (await import(process.argv[1])).default;
const steps = JSON.parse(process.argv[2]);
const hooks = {};
const register = (name) => (event, handler) => { hooks[name + "." + event] = handler; };
await plugin.setup({
  location: { directory: "/work/a" },
  tool: { hook: register("tool") },
  permission: { hook: register("permission") },
});
const seen = [];
for (const { hook, event, times } of steps) {
  for (let n = 0; n < (times ?? 1); n++) {
    const one = structuredClone(event);
    if (times) one.id += n;
    await hooks[hook](one);
    if (hook === "permission.evaluate") seen.push([one.effect, one.message ?? ""]);
  }
}
console.log(JSON.stringify({ id: plugin.id, hooks: Object.keys(hooks).sort(), seen }));
`

type pluginStep struct {
	Hook  string `json:"hook"`
	Event obj    `json:"event"`
	Times int    `json:"times,omitempty"`
}

// runBoundaryPlugin runs the shipped plugin with a broker that answers with
// answer, and returns the requests the broker got and the outcome of each
// question.
func runBoundaryPlugin(t *testing.T, answer func(obj) (int, string), steps ...pluginStep) (requests []obj, seen [][2]string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is needed to test the plugin")
		}
		t.Skip("node is not installed")
	}
	// A socket path has to be short, which a test's own folder may not be.
	dir, err := os.MkdirTemp("", "ez-plugin-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	for name, content := range map[string]string{"package.json": boundaryManifest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"boundary.mjs", "transport.mjs"} {
		content, err := nativeSurfaceAssets.ReadFile("native_surface/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body obj
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost ||
			r.URL.Path != "/native/project-scope" || r.Header.Get("Authorization") != "Bearer word" {
			t.Errorf("odd request %s %s: %v", r.Method, r.URL.Path, err)
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		status, text := answer(body)
		if status != http.StatusOK {
			http.Error(w, text, status)
			return
		}
		writeJSON(w, obj{"text": text})
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	encoded, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", boundaryPluginHost, filepath.Join(dir, "boundary.mjs"), string(encoded))
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "EZ_NATIVE_TOOL_SOCKET=" + filepath.Join(dir, "s"), "EZ_NATIVE_TOOL_SECRET=word"}
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if exit, ok := err.(*exec.ExitError); ok {
			stderr = string(exit.Stderr)
		}
		t.Fatalf("%v\n%s", err, stderr)
	}
	var result struct {
		ID    string
		Hooks []string
		Seen  [][2]string
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if result.ID != "ez-code-project-scope" || !reflect.DeepEqual(result.Hooks, []string{"permission.evaluate", "tool.execute.before"}) {
		t.Fatalf("the plugin registered %+v", result)
	}
	mu.Lock()
	defer mu.Unlock()
	return requests, result.Seen
}

func toolStep(call string, input obj) pluginStep {
	return pluginStep{Hook: "tool.execute.before", Event: obj{"tool": "shell", "sessionID": "ses_1", "agent": "build", "messageID": "msg_1", "id": call, "input": input}}
}

func questionStep(call, action, effect string, resources ...string) pluginStep {
	return pluginStep{Hook: "permission.evaluate", Event: obj{"sessionID": "ses_1", "agent": "build", "action": action, "effect": effect, "resources": resources,
		"source": obj{"type": "tool", "messageID": "msg_1", "id": call}}}
}

func answers(text string) func(obj) (int, string) {
	return func(obj) (int, string) { return http.StatusOK, text }
}

func TestThePluginSendsTheWholeCommandWithItsQuestion(t *testing.T) {
	whole := "cd ../b && cat notes.txt"
	requests, seen := runBoundaryPlugin(t, answers("ask"),
		toolStep("call_1", obj{"command": whole, "workdir": "/work/a/sub"}),
		questionStep("call_1", "external_directory", "allow", "/work/a/sub/*"),
		questionStep("call_1", "shell", "allow", "cat notes.txt"),
		// Another call, one without a folder of its own, and one of another tool.
		toolStep("call_2", obj{"command": "ls"}),
		questionStep("call_2", "shell", "allow", "ls"),
		toolStep("call_3", obj{"filePath": "/work/b/x"}),
		questionStep("call_3", "read", "allow", "../b/x"),
	)
	base := obj{"directory": "/work/a", "session": "ses_1", "message": "msg_1"}
	with := func(more obj) obj {
		all := obj{}
		for _, part := range []obj{base, more} {
			for key, value := range part {
				all[key] = value
			}
		}
		return all
	}
	want := []obj{
		with(obj{"call": "call_1", "action": "external_directory", "resources": []any{"/work/a/sub/*"}, "command": whole, "workdir": "/work/a/sub"}),
		with(obj{"call": "call_1", "action": "shell", "resources": []any{"cat notes.txt"}, "command": whole, "workdir": "/work/a/sub"}),
		with(obj{"call": "call_2", "action": "shell", "resources": []any{"ls"}, "command": "ls"}),
		with(obj{"call": "call_3", "action": "read", "resources": []any{"../b/x"}}),
	}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("sent\n%v\nwant\n%v", requests, want)
	}
	for _, got := range seen {
		if got != [2]string{"ask", scopeAsked} {
			t.Fatalf("the question became %v", got)
		}
	}
}

func TestThePluginLeavesOtherAnswersAlone(t *testing.T) {
	requests, seen := runBoundaryPlugin(t, answers("pass"),
		questionStep("call_1", "shell", "allow", "ls"),
		questionStep("call_1", "shell", "ask", "ls"),
		questionStep("call_1", "shell", "deny", "ls"),
		questionStep("call_1", "webfetch", "allow", "https://example.com"),
	)
	if want := [][2]string{{"allow", ""}, {"ask", ""}, {"deny", ""}, {"allow", ""}}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("became %v, want %v", seen, want)
	}
	if len(requests) != 1 {
		t.Fatalf("asked the Daemon %d times", len(requests))
	}
	for _, status := range []int{http.StatusConflict, http.StatusTooManyRequests, http.StatusUnauthorized} {
		_, seen = runBoundaryPlugin(t, func(obj) (int, string) { return status, "no" }, questionStep("call_1", "shell", "allow", "ls"))
		if want := [][2]string{{"ask", scopeUnavailable}}; !reflect.DeepEqual(seen, want) {
			t.Fatalf("%d became %v, want %v", status, seen, want)
		}
	}
}

// After a rollback the file of this release is asked by OpenCode until the
// Provider starts again, while the Daemon refuses fields it does not know.
func TestThePluginAsksAnEarlierDaemonTheWayItKnows(t *testing.T) {
	requests, seen := runBoundaryPlugin(t, func(body obj) (int, string) {
		for key := range body {
			if !strings.Contains(" directory session action resources ", " "+key+" ") {
				return http.StatusBadRequest, "요청 형식을 확인하세요."
			}
		}
		return http.StatusOK, "pass"
	}, toolStep("call_1", obj{"command": "ls", "workdir": "/work/a"}), questionStep("call_1", "shell", "allow", "ls"))
	if want := [][2]string{{"allow", ""}}; !reflect.DeepEqual(seen, want) || len(requests) != 2 {
		t.Fatalf("became %v after %d requests", seen, len(requests))
	}
	if want := (obj{"directory": "/work/a", "session": "ses_1", "action": "shell", "resources": []any{"ls"}}); !reflect.DeepEqual(requests[1], want) {
		t.Fatalf("asked again with %v", requests[1])
	}
}

func TestThePluginForgetsOldCommands(t *testing.T) {
	step := toolStep("call_", obj{"command": "ls"})
	step.Times = 129
	requests, _ := runBoundaryPlugin(t, answers("pass"), step,
		questionStep("call_0", "shell", "allow", "ls"),
		questionStep("call_1", "shell", "allow", "ls"),
		questionStep("call_128", "shell", "allow", "ls"),
	)
	if len(requests) != 3 || requests[0]["command"] != nil || requests[1]["command"] != "ls" || requests[2]["command"] != "ls" {
		t.Fatalf("sent %v", requests)
	}
}
