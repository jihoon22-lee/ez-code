package ade

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"ez-code/internal/acp"
)

// A plain agent is a CLI ez-code knows only by what it says over ACP. It keeps
// its settings, its sign-in and its sessions where the user's own use of it
// does, and ez-code reads none of that. Its process runs in an empty folder of
// the Provider's profile, so that no Project is the one it was started for.
const (
	protocolAntigravity = "antigravity-acp"
	protocolACP         = "acp" // any CLI the user names with its arguments
)

func plainACP(protocol string) bool {
	return protocol == protocolAntigravity || protocol == protocolACP
}

// verifiedCLIs are the versions of the user's own CLIs whose real output the
// adapter was checked against.
var verifiedCLIs = map[string][]string{protocolAntigravity: {"1.6.3"}, protocolACP: nil, protocolClaude: {claudeVerified}, protocolCodex: {codexVerified}}

var acpCLIs = map[string]*acpCLI{
	protocolOMPACP:      ompCLI,
	protocolAntigravity: {name: "antigravity", vendor: "antigravity", args: []string{"acp"}, todo: true, history: newACPTranscripts, update: antigravityUpdate, usage: antigravityUsage},
	protocolACP:         {name: "agent", history: newACPTranscripts},
}

const maxACPArgs, maxACPArg = 32, 1024

// validateACPConfig checks what only a plain agent's registration has, or must
// not have. The arguments are the user's and go to the program as they are.
func validateACPConfig(c Config) error {
	if c.Protocol != protocolACP && len(c.Args) > 0 {
		return errors.New("실행 인자는 acp 프로토콜에만 지정할 수 있습니다.")
	}
	if len(c.Args) > maxACPArgs {
		return fmt.Errorf("실행 인자는 %d개까지 지정할 수 있습니다.", maxACPArgs)
	}
	for _, arg := range c.Args {
		if len(arg) > maxACPArg || strings.ContainsAny(arg, "\x00\r\n") {
			return fmt.Errorf("실행 인자는 줄바꿈 없이 %d바이트까지 입력하세요.", maxACPArg)
		}
	}
	if plainACP(c.Protocol) && c.Management != "external" {
		return errors.New("이 CLI는 사용자의 로그인을 쓰므로 external로만 등록할 수 있습니다.")
	}
	return nil
}

// sameACPAgent tells whether two registrations are one agent of the user, whose
// sessions both would list.
func sameACPAgent(a, b Config) bool {
	if a.Protocol == protocolAntigravity && b.Protocol == protocolAntigravity {
		return true
	}
	command := func(c Config) []string {
		return append([]string{resolveExistingPath(c.Executable)}, append(slices.Clone(acpCLIs[c.Protocol].args), c.Args...)...)
	}
	return plainACP(a.Protocol) && plainACP(b.Protocol) && slices.Equal(command(a), command(b))
}

var plainVersion = regexp.MustCompile(`\d+\.\d+\.\d+[0-9A-Za-z.+-]*`)

// acpCatalog is what the agent last offered: its choices, and whether it has a
// command to compact a conversation. It names its commands only some time after
// a session has opened.
type acpCatalog struct {
	Session  acp.Session `json:"session"`
	Compacts bool        `json:"compacts,omitempty"`
}

func (a *acpAdapter) catalogFile() string { return filepath.Join(a.cfg.Profile, "catalog.json") }

// keepCatalog stores what the probe session offered. When there was none for
// another reason than the sign-in, the last known one stands in for it.
func (a *acpAdapter) keepCatalog(probe acp.Session, failure error) (acp.Session, error) {
	var known acpCatalog
	raw, err := os.ReadFile(a.catalogFile())
	stored := err == nil && json.Unmarshal(raw, &known) == nil
	if failure != nil {
		if err := a.signInProblem(failure); err != failure {
			return probe, err
		}
		words := agentWords(failure)
		a.log("session/new failed: " + words)
		if !stored {
			return probe, errors.New(a.cli.name + " acp session/new: " + words)
		}
		a.log("using the last known models")
	} else {
		probe.SessionID = ""
		known.Session = probe
	}
	a.mu.Lock()
	known.Compacts = known.Compacts || a.catalog.Compacts // the probe session may have said it
	a.catalog = known
	a.mu.Unlock()
	if failure == nil {
		a.saveCatalog(known)
	}
	return known.Session, nil
}

func (a *acpAdapter) saveCatalog(c acpCatalog) {
	raw, err := json.Marshal(c)
	if err == nil {
		err = writeAtomicPrivateFile(a.catalogFile(), raw)
	}
	if err != nil {
		a.log("could not save the catalog: " + err.Error())
	}
}

// keepCommands remembers what can be typed behind a slash in the folder of a
// session, for one that nobody has here in any.
func (a *acpAdapter) keepCommands(s *acpSession, commands []acp.Command) {
	compacts := slices.ContainsFunc(commands, func(c acp.Command) bool { return c.Name == "compact" })
	dir := ""
	if s != nil {
		dir = s.Directory
	}
	a.mu.Lock()
	if a.commands == nil {
		a.commands = map[string][]acp.Command{}
	}
	a.commands[dir] = commands
	if !a.plain() {
		a.mu.Unlock()
		return
	}
	changed := compacts != a.catalog.Compacts
	a.catalog.Compacts = compacts
	catalog, started := a.catalog, a.models != nil
	a.mu.Unlock()
	if !changed || !started {
		return
	}
	a.saveCatalog(catalog)
	if s := a.store.state; s != nil {
		go func() { // the reader of the agent's output must not wait for the Daemon
			s.mu.Lock()
			defer s.mu.Unlock()
			s.emit("", "providers", s.providerViews())
		}()
	}
}

// sessionAbilities are what the user can do with a Provider's sessions beside
// talking in them.
type sessionAbilities struct{ model, mode, thinking, fork, remove, compact bool }

func (p *Provider) sessionAbilities() sessionAbilities {
	if !plainACP(p.Protocol) {
		on := p.manageSessions
		return sessionAbilities{on, on, on, on, on && p.Protocol != protocolClaude, p.supportsSessionControls()}
	}
	if p.acp == nil { // it is not running, so nothing is known
		return sessionAbilities{}
	}
	a := p.acp
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.choices(a.catalog.Session)
	return sessionAbilities{
		model: c["model"].offered(), mode: c["mode"].offered(), thinking: c["thinking"].offered(),
		fork: a.can.Session.Fork != nil, remove: a.can.Session.Delete != nil,
		compact: a.catalog.Compacts,
	}
}

// signInError says that the user has to sign in, which only the CLI itself can do.
type signInError struct{ command string }

func (e *signInError) Error() string {
	return "이 CLI에 로그인되어 있지 않습니다. 터미널에서 " + e.command + "을(를) 실행해 로그인한 뒤 Provider를 다시 시작하세요."
}

// What a CLI says when it has nobody signed in. Tools, files and MCP servers have
// to do with logins and authorization as well, so the words alone tell nothing.
var signInWords = regexp.MustCompile(`(?i)\b(not|no longer) (currently )?((logged|signed)[ -]?in|authenticated)\b|` +
	`\b(please|must|need to|have to) (re-?)?(log|sign)[ -]?in\b|\b(log|sign)[ -]?in (is )?required\b|` +
	`\bauthentication (is )?required\b|\brequires? (authentication|(you )?to (log|sign) in)\b|\bunauthenticated\b`)

var mcpWord = regexp.MustCompile(`(?i)\bmcp\b`)

// signInProblem turns the agent's refusal to work without an account into a
// signInError. ACP has a code for it, which not every agent uses.
func (a *acpAdapter) signInProblem(err error) error {
	const authRequired = -32000
	var refused *acp.Error
	if !a.plain() || !errors.As(err, &refused) {
		return err
	}
	words := agentWords(err)
	if refused.Code != authRequired && (!signInWords.MatchString(words) || mcpWord.MatchString(words)) {
		return err
	}
	a.log("the CLI has nobody signed in: " + words)
	return &signInError{command: filepath.Base(a.cfg.Executable)}
}

// antigravityUpdate reads the plan, which Antigravity sends as the arguments of
// a tool call of its own.
func antigravityUpdate(a *acpAdapter, s *acpSession, u *acp.Update) bool {
	if u.Kind != acp.ToolStart && u.Kind != acp.ToolUpdate {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if u.Name != "update_steps" {
		return u.ID == "" || u.ID != s.planCall
	}
	s.planCall = u.ID
	var steps struct {
		Steps []struct{ Title, Status string }
	}
	raw, _ := json.Marshal(u.RawInput)
	if !s.Active || acp.Decode(raw, &steps) != nil || steps.Steps == nil {
		return false
	}
	var plan []acp.PlanEntry
	for _, step := range steps.Steps {
		if step.Status == "done" { // its word for what ACP calls completed
			step.Status = "completed"
		}
		plan = append(plan, acp.PlanEntry{Content: step.Title, Status: step.Status})
	}
	if slices.Equal(plan, s.plan) {
		return false
	}
	s.plan = plan
	*u = acp.Update{Kind: acp.PlanUpdate, Entries: plan}
	return true
}

func antigravityUsage(meta map[string]any) (acpUsage, bool) {
	raw, _ := json.Marshal(object(meta["antigravity"])["turnUsage"])
	var used *struct{ InputTokens, OutputTokens, CachedReadTokens, CachedWriteTokens, ThoughtTokens int64 }
	if acp.Decode(raw, &used) != nil || used == nil {
		return acpUsage{}, false
	}
	// Antigravity counts its thoughts into the output, the Daemon apart from it.
	return acpUsage{Input: used.InputTokens, Output: max(0, used.OutputTokens-used.ThoughtTokens), Reasoning: used.ThoughtTokens, CacheRead: used.CachedReadTokens, CacheWrite: used.CachedWriteTokens}, true
}
