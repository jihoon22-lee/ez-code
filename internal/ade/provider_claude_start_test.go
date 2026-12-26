package ade

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ez-code/internal/compat"
)

// claudeScript is a program in place of Claude Code. It answers what the files
// in NOTES say, and notes there how it was started.
const claudeScript = `#!/bin/sh
printf '%s\t%s\n' "$PWD" "$*" >> 'NOTES/started'
env > 'NOTES/environment'
case "$1" in
auth) cat 'NOTES/account'; exit "$(cat 'NOTES/auth-exit')" ;;
agents) echo '[]'; exit ;;
esac
if [ -s 'NOTES/last-words' ]; then cat 'NOTES/last-words' >&2; exit 1; fi
unknown=$(cat 'NOTES/unknown')
while IFS= read -r line; do
	id=${line#*'"request_id":"'}
	id=${id%%\"*}
	case "$line" in
	*"\"subtype\":\"$unknown\""*)
		printf '{"type":"control_response","response":{"subtype":"error","request_id":"%s","error":"Unsupported control request subtype: %s"}}\n' "$id" "$unknown"
		continue ;;
	*'"type":"user"'*) cat 'NOTES/turn'; continue ;;
	*'"subtype":"initialize"'*) answer=$(cat 'NOTES/hello') ;;
	*'"subtype":"get_context_usage"'*) answer='{"model":"claude-opus-5-6","maxTokens":200000}' ;;
	*) answer='{}' ;;
	esac
	if [ -s 'NOTES/deaf' ] && [ "${line#*apply_flag_settings}" != "$line" ]; then # it never reads the message
		printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{}}}\n' "$id"
		exec sleep 60
	fi
	printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":%s}}\n' "$id" "$answer"
done
`

// claudeScripted is the adapter with that program.
type claudeScripted struct {
	*claudeRig
	notes string
}

// The account Claude Code would name.
var claudeSecrets = obj{"email": "somebody@example.com", "organization": "A secret name", "subscriptionType": "a-secret-plan"}

func newScriptedClaude(t *testing.T) *claudeScripted {
	t.Helper()
	c := &claudeScripted{newClaudeRig(t, "{}"), t.TempDir()}
	if err := os.WriteFile(c.config.Executable, []byte(strings.ReplaceAll(claudeScript, "NOTES", c.notes)), 0o700); err != nil {
		t.Fatal(err)
	}
	c.launch = func(ctx context.Context) (*Provider, error) {
		return startClaudeProvider(ctx, c.config, c.state.surfaces, nil)
	}
	c.note("account", agentLine(claudeSecrets))
	c.note("auth-exit", "0")
	c.note("hello", agentLine(claudeScriptedHello()))
	c.note("unknown", "none")
	c.note("turn", claudeScriptedTurn(obj{"type": "result", "subtype": "success", "terminal_reason": "completed"}, claudeAnswers("msg_1", claudeSays("Done."))))
	return c
}

func claudeScriptedHello() obj {
	hello := claudeUsualAnswer(obj{"subtype": "initialize"})
	hello["account"] = claudeSecrets
	return hello
}

// claudeScriptedTurn is what a process says about a message. This one does not
// tell when it takes one up, as older versions.
func claudeScriptedTurn(result obj, answers ...obj) string {
	lines := []string{agentLine(obj{"type": "system", "subtype": "session_state_changed", "state": "running"}),
		agentLine(obj{"type": "system", "subtype": "init", "permissionMode": "default"})}
	for _, answer := range answers {
		answer["uuid"] = claudeNewID()
		lines = append(lines, agentLine(answer))
	}
	return strings.Join(append(lines, agentLine(result), agentLine(obj{"type": "system", "subtype": "session_state_changed", "state": "idle"})), "\n") + "\n"
}

func (c *claudeScripted) note(name, text string) {
	c.t.Helper()
	makeGitFile(c.t, c.notes, name, text)
}

func (c *claudeScripted) noted(name string) []string {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.notes, name))
	if err != nil {
		c.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// fails is why the Provider does not start.
func (c *claudeScripted) fails() string {
	c.t.Helper()
	p, err := c.launch(c.t.Context())
	if err == nil {
		c.t.Fatalf("Claude Code %s was started", p.Version)
	}
	return err.Error()
}

// Claude Code finds the user's sign-in by itself, wherever the Daemon was
// started from.
func TestClaudeIsStartedAsInTheUsersTerminal(t *testing.T) {
	c := newScriptedClaude(t)
	for _, key := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "AWS_PROFILE", "SOMETHING"} {
		t.Setenv(key, "of-the-daemon")
	}
	environment := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, line := range c.noted("environment") {
			name, value, _ := strings.Cut(line, "=")
			out[name] = value
		}
		return out
	}
	c.start()
	got := environment()
	if got["HOME"] != c.home || strings.Contains(strings.Join(c.noted("environment"), "\n"), "of-the-daemon") {
		t.Errorf("the environment is %v", got)
	}
	// The shell of the script adds the last ones.
	known := []string{"HOME", "PATH", "LANG", "TMPDIR", "PWD", "NO_COLOR", "GIT_CONFIG_NOSYSTEM", "EZ_CODE_PROVIDER_PROFILE",
		"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS", "CLAUDE_CODE_ENABLE_TODO_TOOLS", "DISABLE_AUTOUPDATER", "OLDPWD", "SHLVL", "_"}
	for name := range got {
		if !slices.Contains(known, name) {
			t.Errorf("%s was passed on", name)
		}
	}
	for _, line := range c.noted("started") {
		if dir, _, _ := strings.Cut(line, "\t"); dir != filepath.Join(resolveExistingPath(Root()), "profiles", "claude", "claude-start") {
			t.Errorf("started before there was a session: %s", line)
		}
	}

	// The user can keep another folder than the usual one.
	other := filepath.Join(filepath.Dir(c.home), "other")
	t.Setenv(claudeHome, other)
	c.config.Profile = defaultAgentProfile(protocolClaude)
	c.restart()
	if got := environment(); got[claudeHome] != other || got["HOME"] != c.home {
		t.Errorf("with a folder of the user's: %v", got)
	}

	c.config.AllowEnv = []string{"ANTHROPIC_API_KEY"}
	if why := c.fails(); !strings.Contains(why, "ANTHROPIC_API_KEY") {
		t.Errorf("with a key of the Daemon's: %s", why)
	}
}

func TestClaudeSaysHowToSignIn(t *testing.T) {
	c := newScriptedClaude(t)
	c.note("auth-exit", "1")
	c.start()
	state := func() (signedOut bool, problem string) {
		c.state.mu.Lock()
		defer c.state.mu.Unlock()
		view := c.state.providerViews()[0]
		return view.SignInRequired, view.Error
	}
	const how = "터미널에서 claude를 실행해 로그인하세요."
	if signedOut, problem := state(); !signedOut || !strings.Contains(problem, how) {
		t.Errorf("signed out: %v, %q", signedOut, problem)
	}
	sid := c.create(claudeDefault, "anthropic/haiku")
	if why := c.refused(sid); !strings.Contains(why, how) {
		t.Errorf("a message without a sign-in: %s", why)
	}
	if started := strings.Join(c.noted("started"), "\n"); strings.Contains(started, c.work) {
		t.Errorf("started without a sign-in:\n%s", started)
	}

	// The next message finds the sign-in the user has made meanwhile.
	c.note("auth-exit", "0")
	c.run(sid, "msg_"+token()[:26], "Go")
	if signedOut, problem := state(); signedOut || problem != "" {
		t.Errorf("signed in: %v, %q", signedOut, problem)
	}
	c.note("auth-exit", "2")
	turn := func(text string) string {
		t.Helper()
		c.note("turn", claudeScriptedTurn(obj{"type": "result", "subtype": "success", "is_error": true, "result": text},
			obj{"type": "assistant", "error": "authentication_failed", "message": obj{"id": claudeNewID(), "model": claudeProgramID, "content": []any{claudeSays(text)}}}))
		c.send(sid, "msg_"+token()[:26], "Go on")
		if how := c.ends(sid); how != "failed" {
			t.Errorf("a run without a sign-in %s", how)
		}
		return str(object(object(c.events[len(c.events)-1]["data"])["error"])["message"])
	}
	if why := turn("Your session has expired"); !strings.Contains(why, "Your session has expired") || !strings.Contains(why, "다시 로그인하세요") {
		t.Errorf("a run without a sign-in failed because of %q", why)
	}
	c.soon("asked again", func() bool {
		// At the start, for both messages, and after the failure.
		return strings.Count(strings.Join(c.noted("started"), "\n")+"\n", "\tauth status\n") == 4
	})
	time.Sleep(50 * time.Millisecond)
	if signedOut, _ := state(); signedOut {
		t.Error("no answer was taken for a sign-out")
	}
	c.note("auth-exit", "1")
	turn("Your session has expired")
	c.soon("signed out", func() bool { signedOut, _ := state(); return signedOut })

	// Each folder has a sign-in of its own.
	other := filepath.Join(filepath.Dir(c.home), "other")
	for want, change := range map[string]func(*Config){
		"터미널에서 " + claudeHome + "=" + other + " claude를":                         func(c *Config) { c.Profile = other },
		"터미널에서 HOME=" + other + " claude를":                                       func(c *Config) { c.Env = map[string]string{"HOME": other} },
		"터미널에서 " + claudeHome + "=" + filepath.Join(other, "agent") + " claude를": func(c *Config) { c.Management, c.Profile = "managed", other },
	} {
		config := c.config
		change(&config)
		a, err := installedClaude(t.Context(), config, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.signInText(); !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
}

func TestClaudeThatLacksSomethingIsNotStarted(t *testing.T) {
	c := newScriptedClaude(t)
	for _, key := range claudeNeeds {
		hello := claudeScriptedHello()
		delete(hello, key)
		c.note("hello", agentLine(hello))
		if why := c.fails(); !strings.Contains(why, `"`+key+`"`) || !strings.Contains(why, claudeVerified) {
			t.Errorf("without %s: %s", key, why)
		}
	}
	c.note("hello", agentLine(claudeScriptedHello()))
	for _, request := range []string{"initialize", "get_context_usage", "set_model", "set_permission_mode", "apply_flag_settings", "interrupt", "stop_task"} {
		c.note("unknown", request)
		if why := c.fails(); !strings.Contains(why, "지원하지 않습니다") && !strings.Contains(why, "Unsupported control request subtype: "+request) {
			t.Errorf("without the request %s: %s", request, why)
		}
	}
	c.note("unknown", "none")
	c.note("last-words", "a warning\nError: this build is broken\n")
	if why := c.fails(); !strings.HasSuffix(why, "Claude Code: this build is broken") {
		t.Errorf("one that ends at once: %s", why)
	}
	c.note("auth-exit", "1")
	if why := c.fails(); !strings.Contains(why, "로그인하세요") {
		t.Errorf("one that ends at once and is not signed in: %s", why)
	}
	c.note("last-words", "")
	c.note("auth-exit", "0")

	for version, verified := range map[string]bool{claudeVerified: true, "2.1.358": false} {
		hello := claudeScriptedHello()
		hello["claude_code_version"] = version
		c.note("hello", agentLine(hello))
		c.start()
		if got := c.p.nativeCapabilities().VerifiedDistribution; got != verified || c.p.Version != version {
			t.Errorf("%s: verified %v, shown as %s", version, got, c.p.Version)
		}
		c.stop()
		c.stop = nil
	}
}

// Claude Code tells who is signed in. ez-code neither shows nor keeps it.
func TestClaudeAccountIsNotKept(t *testing.T) {
	c := newScriptedClaude(t)
	c.start()
	sid := c.create(claudeDefault, "anthropic/haiku")
	c.run(sid, "msg_"+token()[:26], "Go")
	if _, err := c.call("GET", "/api/command?location%5Bdirectory%5D="+c.work, nil); err != nil {
		t.Fatal(err)
	}
	seen := map[string][]byte{"the log": []byte(c.p.logs.Text()), "an event": []byte(agentLine(obj{"events": c.events})),
		"the session": []byte(agentLine(c.view(sid)) + claudeOutline(c.messages(sid)))}
	c.state.mu.Lock()
	seen["the view"] = []byte(agentLine(obj{"views": c.state.providerViews()}))
	c.state.mu.Unlock()
	c.restart()
	err := filepath.WalkDir(Root(), func(path string, file fs.DirEntry, err error) error {
		if err != nil || !file.Type().IsRegular() {
			return err
		}
		seen[path], err = os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil // a side file of the store
		}
		return err
	})
	if err != nil || len(seen) < 6 {
		t.Fatalf("looked into %v, %v", slices.Sorted(maps.Keys(seen)), err)
	}
	for where, text := range seen {
		for key, secret := range claudeSecrets {
			if bytes.Contains(text, []byte(str(secret))) {
				t.Errorf("%s has the %s", where, key)
			}
		}
	}
}

// A Provider the Daemon starts goes by that answer from its first request on.
func TestClaudeOfTheDaemonWaitsForItsAnswer(t *testing.T) {
	c := newScriptedClaude(t)
	writeProvidersAt(t, Root(), c.config)
	project := c.state.projects["p1"]
	answered := func(claude bool) {
		project.ConfigTrusted, project.ConfigTrustClaude = true, claude
		c.register(project)
	}
	answered(false)
	control := &providerControl{config: c.config}
	c.state.controls = map[string]*providerControl{c.config.ID: control}
	if err := c.state.launch(t.Context(), control, "", ""); err != nil {
		t.Fatal(err)
	}
	p := c.state.onlineProvider(c.config.ID)
	if p == nil || control.lifecycle != "running" {
		t.Fatalf("not running: %s %s", control.lifecycle, control.problem)
	}
	defer c.state.halt(control, p)
	here := p.inWorkspace("p1", Workspace{ID: "w1", Directory: c.work})
	if _, err := here.list(t.Context()); !errors.Is(err, errConfigUntrusted) {
		t.Errorf("before the answer: %v", err)
	}
	answered(true)
	if _, err := here.list(t.Context()); err != nil {
		t.Errorf("after the answer: %v", err)
	}
	for _, line := range c.noted("started") {
		if dir, _, _ := strings.Cut(line, "\t"); dir == c.work {
			t.Errorf("a process was started in the folder: %s", line)
		}
	}
}

func TestClaudeContinuousRangeAndStartupProbes(t *testing.T) {
	cases := []struct {
		version      string
		wantTier     string
		wantUpstream bool
		wantInRange  bool
	}{
		{"2.1.356", compat.TierOutsideRange, false, false},
		{claudeVerified, compat.TierVerifiedAnchor, true, true},
		{"2.1.358", compat.TierCompatibleNewer, false, true},
		{"2.2.0", compat.TierCompatibleNewer, false, true},
		{"3.0.0", compat.TierOutsideRange, false, false},
	}
	for _, tc := range cases {
		t.Run("claude-"+tc.version, func(t *testing.T) {
			c := newScriptedClaude(t)
			hello := claudeScriptedHello()
			hello["claude_code_version"] = tc.version
			c.note("hello", agentLine(hello))
			c.start()

			if c.p.upstream != tc.wantUpstream {
				t.Fatalf("upstream=%v, want %v", c.p.upstream, tc.wantUpstream)
			}
			dist := c.p.distributionView("")
			if !slices.Equal(dist.Pins, []string{claudeVerified}) {
				t.Fatalf("Claude distribution pins = %v, want [%s]", dist.Pins, claudeVerified)
			}
			rep := c.p.compatibilityReport(false, 0, true)
			if rep.Tier != tc.wantTier || rep.InSupportedRange != tc.wantInRange || !rep.CoreOK {
				t.Fatalf("report = %+v", rep)
			}
			for _, id := range []string{"core", "modelSelection", "contextUsage", "commands"} {
				if feat, _ := rep.Feature(id); feat.Source != compat.SourceRPCProbe || feat.State != compat.StateEnabled {
					t.Fatalf("feature %s = %+v, want enabled via rpc_probe", id, feat)
				}
			}
			ps, _ := rep.Feature("projectScope")
			if tc.wantUpstream {
				if ps.State != compat.StateEnabled {
					t.Fatalf("verified anchor projectScope = %+v, want enabled", ps)
				}
			} else if ps.State != compat.StateOptInRequired || !strings.Contains(ps.Reason, claudeVerified) {
				t.Fatalf("non-anchor projectScope = %+v, want opt_in_required naming %s", ps, claudeVerified)
			}
			if quota, _ := rep.Feature("quota"); quota.Source != compat.SourceVersionMetadata || (quota.State == compat.StateEnabled) != tc.wantInRange {
				t.Fatalf("quota = %+v, want enabled=%v", quota, tc.wantInRange)
			}
		})
	}
}
