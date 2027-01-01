// Package commands runs the commands a user has registered for a Project: one
// that prepares a new Worktree, and checks. Only what was registered in ez-code
// runs. No file of a repository and no agent can add, change or start one.
package commands

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a command is for.
const (
	Prepare = "prepare" // makes a new Worktree ready before a session works in it
	Check   = "check"   // says whether the work in a Workspace is good
)

// Where a run stands. Of the states of a run that has ended, the gate of a
// Worktree opens at passed and skipped (Gate).
const (
	Waiting     = "waiting"
	Running     = "running"
	Passed      = "passed"
	Failed      = "failed"
	TimedOut    = "timeout"
	Cancelled   = "cancelled"   // the user stopped it
	Interrupted = "interrupted" // it ended with the Daemon
	Skipped     = "skipped"     // a preparation the user goes without
)

const (
	maxChecks  = 8
	maxName    = 60 // characters
	maxScript  = 4000
	maxMinutes = 60
	// Parallel is how many runs have a process at one time.
	Parallel = 3
)

// Command is one registered command of a Project.
type Command struct {
	ID      string `json:"id"`
	Kind    string `json:"kind" ts:"'prepare' | 'check'"`
	Name    string `json:"name"`
	Script  string `json:"script"`
	Minutes int    `json:"minutes"` // after which it is stopped
}

// Run is one execution of a command. It keeps the name the command had.
type Run struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Command   string `json:"command"`
	Kind      string `json:"kind" ts:"'prepare' | 'check'"`
	Name      string `json:"name"`
	State     string `json:"state" ts:"'waiting' | 'running' | 'passed' | 'failed' | 'timeout' | 'cancelled' | 'interrupted' | 'skipped'"`
	Exit      int    `json:"exit,omitempty"`
	Reason    string `json:"reason,omitempty"` // why it did not run to its end, in Korean
	// Head and Tree are the commit and the files it ran on.
	Head    string `json:"head,omitempty"`
	Tree    string `json:"tree,omitempty"`
	Created int64  `json:"created"`
	Started int64  `json:"started,omitempty"`
	Ended   int64  `json:"ended,omitempty"`
}

// Active reports a run that has not ended.
func (r Run) Active() bool { return r.State == Waiting || r.State == Running }

// Failure reports a run that says the work is not good. One that could not be
// started says nothing about it.
func (r Run) Failure() bool { return r.State == TimedOut || r.State == Failed && r.Exit != 0 }

// Gate is why the prompts for a Workspace wait: its preparation is under way,
// or it did not work out and the user has to decide.
type Gate struct {
	Run    Run // the last try
	Failed bool
	Since  int64
}

// Process is a started command.
type Process interface {
	io.Reader // what it prints, until all it started has ended
	// Stop ends it and all it started. It returns at once.
	Stop()
	// Wait returns how it ended, after the output has.
	Wait() (exit int, err error)
}

// Host is where commands run.
type Host interface {
	// Begin says which commit and which files a run is about.
	Begin(ctx context.Context, run Run) (head, tree string, err error)
	Start(ctx context.Context, run Run, script string) (Process, error)
	// Changed is told of every change of a run, with no lock held.
	Changed(run Run)
	// Enter admits a write that no request asks for. release ends it.
	Enter(ctx context.Context) (release func(), err error)
}

var ErrNotFound = errors.New("there is no such command or run")

// ErrConflict says that the commands are no longer the ones a change was made
// from.
var ErrConflict = errors.New("the commands have changed in the meantime")

// Refusal is why something was not done, in one Korean sentence.
type Refusal struct{ Text string }

func (r *Refusal) Error() string { return r.Text }

func refuse(format string, args ...any) error { return &Refusal{fmt.Sprintf(format, args...)} }

// Version names a list of commands, for a change that is to be made from it.
func Version(list []Command) string {
	raw, _ := json.Marshal(list) // strings and numbers
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// clean checks a list the user wants to register and gives new commands an ID.
// known are the IDs of the commands there are.
func clean(list []Command, known map[string]bool) ([]Command, error) {
	out := make([]Command, 0, len(list))
	prepares, checks := 0, 0
	names, ids := map[string]bool{}, map[string]bool{}
	for _, c := range list {
		c.Name = strings.Join(strings.FieldsFunc(c.Name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
		c.Script = strings.TrimRight(strings.ReplaceAll(c.Script, "\r\n", "\n"), " \t\n")
		switch c.Kind {
		case Prepare:
			if prepares++; c.Name == "" {
				c.Name = "준비"
			}
		case Check:
			checks++
		default:
			return nil, refuse("명령의 종류를 확인하세요.")
		}
		switch {
		case c.Name == "":
			return nil, refuse("검사의 이름을 적으세요.")
		case utf8.RuneCountInString(c.Name) > maxName:
			return nil, refuse("이름은 %d자까지 쓸 수 있습니다.", maxName)
		case strings.TrimSpace(c.Script) == "":
			return nil, refuse("%s의 명령을 적으세요.", c.Name)
		case len(c.Script) > maxScript:
			return nil, refuse("명령은 %d바이트까지 쓸 수 있습니다. 긴 명령은 저장소의 스크립트로 옮기고 그 스크립트를 실행하세요.", maxScript)
		case !utf8.ValidString(c.Script) || strings.ContainsRune(c.Script, 0):
			return nil, refuse("명령에 쓸 수 없는 문자가 있습니다.")
		case c.Minutes < 1 || c.Minutes > maxMinutes:
			return nil, refuse("제한 시간은 1분부터 %d분까지 정할 수 있습니다.", maxMinutes)
		case names[c.Name]:
			return nil, refuse("이름이 같은 명령이 있습니다. 다른 이름을 적으세요.")
		}
		names[c.Name] = true
		if !known[c.ID] || ids[c.ID] {
			c.ID = newID("cmd")
		}
		ids[c.ID] = true
		out = append(out, c)
	}
	if prepares > 1 {
		return nil, refuse("준비 명령은 하나만 둘 수 있습니다.")
	}
	if checks > maxChecks {
		return nil, refuse("검사는 %d개까지 둘 수 있습니다.", maxChecks)
	}
	return out, nil
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // never fails
	return prefix + "_" + hex.EncodeToString(b[:])
}
