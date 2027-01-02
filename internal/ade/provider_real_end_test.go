package ade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A Project can be unregistered while its Provider is off. Nobody can be asked
// then what still works in it, so the processes are looked at (see
// removalLook.leftBy). These tests check with the official CLIs that the look
// sees all they start, and that an ordinary stop leaves nothing to see.

// workingAgent is a CLI that runs commands in a folder.
type workingAgent struct {
	profile, work string
	stop          func() // as the Daemon stops it
	ended         func() // waits for its end after its process was killed
}

// inFolder lists the processes that work in the folder, whoever started them.
func (a workingAgent) inFolder(t *testing.T) (pids []int, lines string) {
	t.Helper()
	all, err := processIDs()
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, pid := range all {
		of := filepath.Join(procRoot, strconv.Itoa(pid))
		if directory, err := os.Readlink(filepath.Join(of, "cwd")); err != nil || !insideWorkspaces(directory, a.workspaces()) {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join(of, "cmdline"))
		if len(raw) == 0 {
			continue // It is gone by now.
		}
		pids = append(pids, pid)
		shown = append(shown, clippedText(strings.ReplaceAll(string(raw), "\x00", " "), 90))
	}
	return pids, strings.Join(shown, "\n")
}

func (a workingAgent) workspaces() []Workspace { return []Workspace{{Directory: a.work}} }

// unseen lists the processes of the folder that the look does not speak for.
func (a workingAgent) unseen(t *testing.T) []int {
	t.Helper()
	pids, _ := a.inFolder(t)
	carriers, err := profileCarriers(a.profile)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, command := range commandsAmong(carriers, a.workspaces()) {
		group, _, _ := procStat(command.pid)
		seen[group] = true
	}
	return slices.DeleteFunc(pids, func(pid int) bool {
		group, _, runs := procStat(pid)
		return !runs || seen[group]
	})
}

// kill ends the processes the Daemon started, as a crash would.
func (a workingAgent) kill(t *testing.T) {
	t.Helper()
	carriers, err := profileCarriers(a.profile)
	if err != nil {
		t.Fatal(err)
	}
	killed := 0
	for _, pid := range carriers {
		raw, _ := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
		_, rest, _ := strings.Cut(string(raw), ") ")
		if fields := strings.Fields(rest); len(fields) > 1 && fields[1] == strconv.Itoa(os.Getpid()) {
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			killed++
		}
	}
	if killed == 0 {
		t.Fatal("no process of the agent was found")
	}
}

func checkAgentEnds(t *testing.T, begin func(t *testing.T) workingAgent) {
	for _, how := range []string{"stopped", "killed"} {
		t.Run(how, func(t *testing.T) {
			a := begin(t)
			t.Cleanup(func() {
				left, _ := a.inFolder(t)
				for _, pid := range left {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})
			at := ""
			waitUntil(t, 30*time.Second, func() bool {
				_, at = a.inFolder(t)
				return strings.Contains(at, "sleep 301") && strings.Contains(at, "sleep 302")
			}, func() string { return "the commands do not run:\n" + at })
			var unseen []int
			waitUntil(t, 5*time.Second, func() bool { unseen = a.unseen(t); return len(unseen) == 0 }, func() string {
				return fmt.Sprintf("the look does not see the processes %v of:\n%s", unseen, at)
			})
			if how == "stopped" {
				a.stop()
				waitUntil(t, 5*time.Second, func() bool { _, at = a.inFolder(t); return at == "" }, func() string { return "left after an ordinary stop:\n" + at })
				return
			}
			a.kill(t)
			a.ended()
			time.Sleep(500 * time.Millisecond) // What ends with it is gone by then.
			_, at = a.inFolder(t)
			t.Logf("left:\n%s", at)
			if unseen := a.unseen(t); len(unseen) != 0 {
				t.Errorf("the look does not see the processes %v", unseen)
			}
		})
	}
}

func waitUntil(t *testing.T, limit time.Duration, done func() bool, otherwise func() string) {
	t.Helper()
	for deadline := time.Now().Add(limit); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(otherwise())
		}
	}
}

func TestRealClaudeEnds(t *testing.T) {
	checkAgentEnds(t, func(t *testing.T) workingAgent {
		model := newClaudeFixture(t, func(_ string, step int) []obj {
			switch step {
			case 0:
				return []obj{claudeCalls("Bash", obj{"command": "sleep 301", "description": "Wait behind", "run_in_background": true})}
			case 1:
				return []obj{claudeCalls("Bash", obj{"command": "sleep 302", "description": "Wait"})}
			}
			return []obj{claudeSays("Done.")}
		})
		c := startRealClaude(t, model, `{"permissions":{"allow":["Bash(sleep *)"]}}`)
		c.send(c.create(claudeDefault, "anthropic/haiku"), "msg_0000000000000000000000000a", "RUN wait")
		// Each conversation has a process of its own: the Provider outlives it.
		return workingAgent{profile: c.config.Profile, work: c.work, stop: c.stop, ended: c.stop}
	})
}

func TestRealCodexEnds(t *testing.T) {
	for _, tc := range []struct{ name, mode, settings string }{
		{"sandbox", codexWorkspace, ""},
		{"full access", codexDefault, "sandbox_mode = \"danger-full-access\"\napproval_policy = \"never\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkAgentEnds(t, func(t *testing.T) workingAgent {
				model := newCodexFixture(t, func(_ string, step int) []obj {
					switch step {
					case 0:
						return []obj{codexCalls("exec_command", obj{"cmd": "sleep 301", "yield_time_ms": 500})}
					case 1:
						return []obj{codexCalls("exec_command", obj{"cmd": "sleep 302", "yield_time_ms": 30000})}
					}
					return []obj{codexSays("Done.")}
				})
				c := startRealCodex(t, model, "model = \"gpt-5.5\"\n"+tc.settings)
				c.send(c.create(tc.mode, "gpt-5.5"), "msg_wait", "RUN wait")
				p := c.p
				return workingAgent{profile: c.config.Profile, work: c.work, stop: c.stop, ended: func() { <-p.exited }}
			})
		})
	}
}

func checkScriptedAgentEnds(t *testing.T, real func(*testing.T, *State) realCLI, each bool) {
	checkAgentEnds(t, func(t *testing.T) workingAgent {
		model := newScriptedModel(t, func(_ string, results int) scriptedReply {
			if results == 0 {
				// By its path: OMP has a sleep and a shell of its own.
				return scriptedReply{calls: []scriptedCall{{"bash", obj{"command": "/usr/bin/sleep 301 & /usr/bin/sleep 302"}}}}
			}
			return scriptedReply{text: "Done."}
		})
		s, _ := storeFixture(t)
		cli := real(t, s)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		p, err := cli.start(ctx, model)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %s", p.Name, p.Version)
		client := realSignalClient(t, p, cli.work)
		if _, err := client.p.sendPrompt(ctx, client.create(cli.agent, ""), "Wait", cli.agent, "mock/mock-llm", "msg_wait"); err != nil {
			t.Fatal(err)
		}
		go client.allow(ctx)
		a := workingAgent{profile: p.Profile, work: cli.work, stop: func() { cancel(); <-p.exited }, ended: func() { <-p.exited }}
		if each { // has a process for each session, so the Provider outlives it
			a.ended = a.stop
		}
		return a
	})
}

// allow answers what the CLI asks until ctx ends.
func (c *scriptedClient) allow(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.stream:
			if e["type"] != "permission.asked" {
				continue
			}
			requests, _ := c.p.attentionRequests(ctx)
			for _, request := range requests {
				_ = c.p.replyAttention(ctx, request, AttentionReply{Action: "once"})
			}
		}
	}
}

func TestRealOMPEnds(t *testing.T) { checkScriptedAgentEnds(t, realOMP, false) }

func TestRealPiEnds(t *testing.T) { checkScriptedAgentEnds(t, realPi, true) }
