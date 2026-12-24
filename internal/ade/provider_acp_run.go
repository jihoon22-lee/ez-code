package ade

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"ez-code/internal/acp"
	"ez-code/internal/redact"
)

// An acpRun is what a session is busy with, from the request for it to the
// event that tells of its end. ACP has one turn at a time: a second prompt
// makes agents drop the first, so there is only one run as well.
type acpRun struct {
	stopping bool // the user wants it to end
}

// A CLI that does not end a run this long after the stop is ended itself.
var acpStopLimit = 30 * time.Second

// The stop is repeated once: the first may come before the prompt it is for.
const acpStopAgain = time.Second

// claim makes a session busy, or answers why it cannot be. What claims it has
// to release it or to start its run.
func (a *acpAdapter) claim(w http.ResponseWriter, s *acpSession) (release func(), ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	live := a.sessions[s.ID]
	switch {
	case live == nil || a.gone:
		http.Error(w, "CLI 프로세스가 종료되었습니다.", http.StatusServiceUnavailable)
		return nil, false
	case live.run != nil:
		http.Error(w, errNoSteering.Error(), http.StatusConflict)
		return nil, false
	}
	run := &acpRun{}
	live.run = run
	a.runs.Add(1)
	return func() {
		a.mu.Lock()
		if live.run == run && !live.Active {
			live.run = nil
			a.runs.Done()
		}
		a.mu.Unlock()
	}, true
}

// start runs a prompt in a session that was claimed for it. A compaction is a
// prompt of ez-code's, for which ACP has no request.
func (a *acpAdapter) start(s *acpSession, turn string, prompt []acp.Block, compaction bool) {
	a.mu.Lock()
	live := a.sessions[s.ID]
	run := live.run
	live.Active, live.TurnID = true, turn
	live.beginMessage("")
	live.calls, live.fileSought = nil, false
	live.UpdatedMs = time.Now().UnixMilli()
	stopped := run.stopping
	a.mu.Unlock()
	sid := s.ID
	a.hub.emit("session.execution.started", sid, obj{"sessionID": sid})
	if compaction {
		a.hub.emit("session.compaction.started", sid, obj{"reason": "manual"})
	}
	go func() {
		defer a.runs.Done()
		// The agent answers when the whole run is over, however long that
		// takes. The call also returns when its process ends.
		result, err := acp.PromptResult{StopReason: acp.StopCancelled}, error(nil)
		if !stopped {
			result = acp.PromptResult{}
			err = a.call(context.Background(), "session/prompt", acp.PromptParams{SessionID: s.nativeID(), Prompt: prompt}, &result)
		}
		a.mu.Lock()
		stopped = run.stopping
		live.UpdatedMs = time.Now().UnixMilli()
		a.mu.Unlock()
		failure := a.failureOf(result, err)
		interrupted := result.StopReason == acp.StopCancelled || err != nil && stopped
		if interrupted {
			failure = nil
		}
		a.history.end(s, failure)
		a.remember(live)

		// Who hears of the end may send the next prompt at once, so the session
		// is free before anybody can.
		a.mu.Lock()
		defer a.mu.Unlock()
		live.Active, live.TurnID, live.run = false, "", nil
		if compaction {
			switch {
			case interrupted:
				a.hub.emit("session.compaction.failed", sid, obj{"reason": "manual", "error": obj{"message": "대화 압축이 중단되었습니다."}})
			case failure != nil:
				a.hub.emit("session.compaction.failed", sid, obj{"reason": "manual", "error": failure.obj()})
			default:
				a.hub.emit("session.compaction.ended", sid, obj{"reason": "manual"})
			}
		}
		switch {
		case interrupted:
			a.hub.emit("session.execution.interrupted", sid, obj{"sessionID": sid})
		case failure != nil:
			a.hub.emit("session.execution.failed", sid, obj{"sessionID": sid, "error": failure.obj()})
		default:
			a.hub.emit("session.execution.succeeded", sid, obj{"sessionID": sid})
		}
		a.hub.emit("session.updated", sid, obj{"sessionID": sid})
	}()
}

// stop asks the agent to end the session's run and takes back what it asks of
// the user.
func (a *acpAdapter) stop(s *acpSession) {
	a.mu.Lock()
	var run *acpRun
	if live := a.sessions[s.ID]; live != nil && live.run != nil && !live.run.stopping {
		run = live.run
		run.stopping = true
	}
	a.mu.Unlock()
	a.attn.cancelSession(s.ID)
	cancel := func() {
		ctx, done := context.WithTimeout(context.Background(), acpStopAgain)
		defer done()
		_ = a.conn.Notify(ctx, "session/cancel", acp.SessionID{SessionID: s.nativeID()})
	}
	cancel()
	if run == nil {
		return
	}
	running := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		live := a.sessions[s.ID]
		return live != nil && live.run == run
	}
	limit := acpStopLimit
	time.AfterFunc(min(acpStopAgain, limit/2), func() {
		if running() {
			cancel()
		}
	})
	time.AfterFunc(limit, func() {
		if running() {
			a.end("CLI가 다른 세션의 중단 요청에 응답하지 않아 프로세스를 종료했습니다.")
		}
	})
}

// end ends the process. why is what its runs are told.
func (a *acpAdapter) end(why string) {
	a.mu.Lock()
	a.ended = cmp.Or(a.ended, why)
	a.mu.Unlock()
	a.log("ending the process: " + why)
	a.proc.stop()
}

// An agentFailure is why a run did not end well. finish is how its last message
// ended, in the words of an OpenCode server.
type agentFailure struct{ kind, message, finish string }

func (f *agentFailure) obj() obj { return obj{"type": f.kind, "message": f.message} }

var acpCutOff = map[string]*agentFailure{
	"refusal":           {"refusal", "모델이 요청을 거절하여 답변이 끝났습니다.", "content-filter"},
	"max_tokens":        {"max_tokens", "답변이 최대 길이에 도달하여 중간에 끝났습니다.", "length"},
	"max_turn_requests": {"max_turn_requests", "한 번의 실행에 허용된 모델 요청 횟수를 모두 써서 중간에 끝났습니다.", "length"},
}

func (a *acpAdapter) failureOf(result acp.PromptResult, err error) *agentFailure {
	if err == nil {
		return acpCutOff[result.StopReason]
	}
	if a.conn.Closed() {
		a.mu.Lock()
		defer a.mu.Unlock()
		return &agentFailure{"agent_exited", cmp.Or(a.ended, "CLI 프로세스가 종료되어 실행이 끝났습니다."), "error"}
	}
	if signIn := a.signInProblem(err); signIn != err {
		return &agentFailure{"sign_in_required", signIn.Error(), "error"}
	}
	a.log("session/prompt failed: " + agentWords(err))
	return &agentFailure{"agent_error", agentWords(err), "error"}
}

// agentWords is an error as the CLI put it, without what looks like a secret.
func agentWords(err error) string {
	text := err.Error()
	var refused *acp.Error
	if errors.As(err, &refused) && len(refused.Data) > 0 && string(refused.Data) != "null" {
		var detail string
		if json.Unmarshal(refused.Data, &detail) != nil {
			detail = string(refused.Data)
		}
		text += " (" + detail + ")"
	}
	return clippedText(visibleText(redact.Prose(strings.TrimSpace(text))), 1000)
}
