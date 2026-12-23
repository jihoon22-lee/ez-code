package ade

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These run the official CLIs found on PATH. CI runs them once for each
// supported version.

func makeDirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRealOMPReportsItsProgress(t *testing.T) {
	bin, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("no omp on PATH")
	}
	todo := func(args obj) scriptedCall { return scriptedCall{"todo", args} }
	model := newScriptedModel(t, func(user string, results int) scriptedReply {
		switch {
		case strings.Contains(user, "Look at README"): // the subagent
			if results == 0 {
				return scriptedReply{calls: []scriptedCall{{"read", obj{"path": "README.md"}}}}
			}
			return scriptedReply{text: "README holds a line."}
		case !strings.Contains(user, "Do the steps"): // OMP's note about it
			return scriptedReply{text: "Reader finished."}
		}
		switch results {
		case 0:
			return scriptedReply{think: "Plan first.", text: "Starting.", calls: []scriptedCall{todo(obj{"op": "init", "list": []obj{{"phase": "Work", "items": []string{"Write notes", "Run checks"}}}})}}
		case 1: // messages that only call tools
			return scriptedReply{calls: []scriptedCall{{"bash", obj{"command": "echo hi"}}}}
		case 2:
			return scriptedReply{calls: []scriptedCall{todo(obj{"op": "done", "task": "Write notes"}), {"write", obj{"path": "notes.txt", "content": "hello\n"}}}}
		case 4:
			return scriptedReply{calls: []scriptedCall{{"task", obj{"context": "Scratch repository.", "tasks": []obj{{"task": "Look at README", "solutionSpace": "Read only.", "name": "Reader"}}}}}}
		}
		return scriptedReply{text: "All done."}
	})
	dir := t.TempDir()
	agentDir, work := filepath.Join(dir, "agent"), filepath.Join(dir, "work")
	makeDirs(t, agentDir, work)
	makeGitFile(t, agentDir, "models.yml", fmt.Sprintf("providers:\n  mock:\n    baseUrl: %s/v1\n    api: openai-completions\n    apiKey: test-key\n    models:\n      - id: mock-llm\n        name: Mock LLM\n        reasoning: true\n        contextWindow: 128000\n        maxTokens: 4096\n", model.url))
	makeGitFile(t, work, "README.md", "a line\n")
	fixtureGit(t, work, "init", "-q")
	s, _ := storeFixture(t)
	p, err := startOMPACPProviderWithSurfaces(t.Context(), Config{ID: "omp-real", Name: "OMP", Protocol: protocolOMPACP, PluginPolicy: "disabled",
		Executable: bin, Profile: filepath.Join(dir, "profile"), Management: "managed", Env: map[string]string{agentHome: agentDir}}, work, s.surfaces, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("omp %s", p.Version)
	sid, events := runScriptedTurn(t, p, work, "default", "Do the steps")
	checkLiveMessages(t, p, work, sid, events)

	plans := eventsOf(events, "session.plan.updated")
	if len(plans) != 2 {
		t.Fatalf("plans = %v", plans)
	}
	var plan []string
	for _, entry := range rows(plans[1]["entries"]) {
		plan = append(plan, str(object(entry)["content"])+"="+str(object(entry)["status"]))
	}
	if got := strings.Join(plan, ","); got != "Write notes=completed,Run checks=in_progress" {
		t.Fatalf("plan = %s", got)
	}
	var last obj
	for _, update := range eventsOf(events, "session.subagent.updated") {
		last = object(rows(update["agents"])[0])
	}
	if last["name"] != "Reader" || last["status"] != "succeeded" || last["task"] != "Look at README" || last["toolCount"] != float64(1) {
		t.Fatalf("subagent = %v", last)
	}
	// 19.8.0 gives the model a note about the finished subagent but does not
	// show it to the client.
	if shown := hasNotice(events, "Reader"); shown != (p.Version != "19.8.0") {
		t.Fatalf("note about the finished subagent shown = %v: %v", shown, eventsOf(events, "session.notice"))
	}
}

func TestRealPiReportsItsProgress(t *testing.T) {
	bin, err := exec.LookPath("pi")
	if err != nil {
		t.Skip("no pi on PATH")
	}
	model := newScriptedModel(t, func(_ string, results int) scriptedReply {
		switch results {
		case 0:
			return scriptedReply{text: "Starting.", calls: []scriptedCall{{"bash", obj{"command": "echo hi"}}}}
		case 1:
			return scriptedReply{calls: []scriptedCall{{"read", obj{"path": "README.md"}}, {"write", obj{"path": "notes.txt", "content": "hello\n"}}}}
		}
		return scriptedReply{text: "All done."}
	})
	dir := t.TempDir()
	agentDir, work := filepath.Join(dir, "agent"), filepath.Join(dir, "work")
	makeDirs(t, filepath.Join(agentDir, "extensions"), work, filepath.Join(dir, "home"))
	makeGitFile(t, agentDir, "settings.json", `{"defaultProvider":"mock","defaultModel":"mock-llm"}`)
	makeGitFile(t, agentDir, "models.json", fmt.Sprintf(`{"providers":{"mock":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"test-key","models":[{"id":"mock-llm","name":"Mock LLM","contextWindow":128000,"maxTokens":4096}]}}}`, model.url))
	makeGitFile(t, filepath.Join(agentDir, "extensions"), "progress.ts", `export default function (pi) {
  let turns = 0;
  pi.on("session_start", (_e, ctx) => { ctx.ui.setTitle("pi - work"); ctx.ui.setWidget("steps", ["one", "two"]); });
  pi.on("turn_start", (_e, ctx) => ctx.ui.setStatus("steps", "turn " + ++turns));
  pi.on("tool_call", (e, ctx) => { if (e.toolName === "write") ctx.ui.notify("writing a file", "warning"); });
}
`)
	makeGitFile(t, work, "README.md", "a line\n")
	// The user's own Pi. Its home is a scratch one here.
	t.Setenv("HOME", filepath.Join(dir, "home"))
	s, _ := storeFixture(t)
	s.surfaces.toolDir = filepath.Join(dir, "agent-tools")
	p, err := startPiRPCProviderWithSurfaces(t.Context(), Config{ID: "pi-real", Name: "Pi", Protocol: protocolPiRPC,
		Executable: bin, Profile: agentDir, Management: "external", Env: map[string]string{agentHome: agentDir, piSessions: filepath.Join(dir, "history")}}, work, s.surfaces, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("pi %s", p.Version)
	sid, events := runScriptedTurn(t, p, work, "build", "Do the steps")
	checkLiveMessages(t, p, work, sid, events)

	texts := map[string]string{}
	for _, update := range eventsOf(events, "session.extension.updated") {
		texts[str(update["key"])] = str(update["text"])
	}
	if texts["status:steps"] != "turn 3" {
		t.Fatalf("extension texts = %v", texts)
	}
	if !hasNotice(events, "writing a file") {
		t.Fatalf("notices = %v", eventsOf(events, "session.notice"))
	}
	if !model.offered("ez_surface") {
		t.Fatalf("the user's Pi has no ez-code tools: %v", model.tools)
	}
}
