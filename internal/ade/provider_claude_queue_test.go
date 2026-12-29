package ade

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A start can take minutes. The request does not wait for it, the messages go
// out in their order, and what the user sets meanwhile counts.
func TestClaudeStartsLongerThanARequest(t *testing.T) {
	c, stage := startStagedClaude(t)
	stage.adapter.patience = 50 * time.Millisecond
	ready, set := make(chan any), make(chan any, 4)
	stage.control = func(_ *claudeActor, request obj) any {
		switch request["subtype"] {
		case "initialize":
			return ready
		case "set_permission_mode":
			set <- request["mode"]
		}
		return nil
	}
	hello := claudeUsualAnswer(obj{"subtype": "initialize"})
	inbox := func(sid string) (texts []string) {
		t.Helper()
		waiting, err := c.call("GET", c.p.sessionPath(sid)+"/inbox", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range rows(c.p.unwrap(waiting)) {
			texts = append(texts, str(object(object(v)["payload"])["text"]))
		}
		return texts
	}

	sid := c.create(claudeManual, "anthropic/haiku")
	c.send(sid, "msg_0000000000000000000000000a", "First")
	if notice := str(c.sees("session.notice")["message"]); !strings.Contains(notice, "시작하는 중") {
		t.Errorf("notice = %q", notice)
	}
	c.send(sid, "msg_0000000000000000000000000b", "Second")
	c.mode(sid, "acceptEdits")
	if got := inbox(sid); !slices.Equal(got, []string{"First", "Second"}) {
		t.Errorf("waiting: %q", got)
	}
	if active, err := c.call("GET", "/api/session/active", nil); err != nil || object(c.p.unwrap(active))[sid] == nil {
		t.Errorf("at work: %v, %v", active, err)
	}
	ready <- hello
	p := stage.of(sid)
	p.begins(t)
	if mode := <-set; mode != "acceptEdits" {
		t.Errorf("the mode is %v", mode)
	}
	if text := agentLine(p.hears(t, "user")); !strings.Contains(text, "Second") {
		t.Errorf("then came %s", text)
	}
	c.soon("one that waits", func() bool { return slices.Equal(inbox(sid), []string{"Second"}) })
	p.ends()
	if how := c.ends(sid); how != "succeeded" || len(eventsOf(c.events, "session.execution.started")) != 1 {
		t.Errorf("the run %s", how)
	}

	// A stop ends the start and what waits for it.
	stopped := c.create(claudeManual, "anthropic/haiku")
	c.send(stopped, "msg_0000000000000000000000000c", "Third")
	c.send(stopped, "msg_0000000000000000000000000d", "Fourth")
	if _, err := c.call("POST", c.p.sessionPath(stopped)+"/interrupt", nil); err != nil {
		t.Fatal(err)
	}
	if how := c.ends(stopped); how != "interrupted" {
		t.Errorf("a start that was stopped %s", how)
	}
	c.soon("the end of the start", func() bool { return stage.of(stopped).gone() && len(inbox(stopped)) == 0 })

	// One that fails late is told in the session, with what was not sent.
	c.send(stopped, "msg_0000000000000000000000000e", "Fifth")
	_, _ = io.WriteString(stage.of(stopped).stderr, "Error: the hook failed\n")
	stage.of(stopped).quit()
	notice := c.until("the reason", func(typ string, data obj) bool { return typ == "session.notice" && data["level"] == "error" })
	if text := str(notice["message"]); !strings.Contains(text, "the hook failed") || !strings.HasSuffix(text, "\nFifth") {
		t.Errorf("notice = %q", text)
	}
	if how := c.ends(stopped); how != "failed" {
		t.Errorf("a start that failed %s", how)
	}
	c.soon("nothing more", func() bool { return len(inbox(stopped)) == 0 })
}

// Claude Code can hang. The user gets rid of it all the same, and the chat goes
// on in another process.
func TestClaudeThatHangsIsEnded(t *testing.T) {
	c, stage := startStagedClaude(t)
	stage.adapter.stopLimit = 50 * time.Millisecond
	stage.control = func(_ *claudeActor, request obj) any {
		if request["subtype"] == "interrupt" {
			return make(chan any)
		}
		return nil
	}
	sid := c.create(claudeManual, "anthropic/haiku")
	p := c.turn(stage, sid, "Go")
	c.saves(sid, p, "Go")
	if _, err := c.call("POST", c.p.sessionPath(sid)+"/interrupt", nil); err != nil || !p.gone() {
		t.Errorf("a stop: %v, the process has ended: %v", err, p.gone())
	}
	if notice := str(c.sees("session.notice")["message"]); !strings.Contains(notice, "프로세스를 종료했습니다") {
		t.Errorf("notice = %q", notice)
	}
	if how := c.ends(sid); how != "interrupted" {
		t.Errorf("the run %s", how)
	}
	if next := c.turn(stage, sid, "Go on"); next == p || !slices.Contains(next.args, "--resume="+sid) {
		t.Errorf("the next message went to a process with %q", next.args)
	}
}

func TestClaudeThatDoesNotReadIsEnded(t *testing.T) {
	c := newScriptedClaude(t)
	c.launch = func(ctx context.Context) (*Provider, error) {
		a, err := installedClaude(ctx, c.config, nil)
		if err != nil {
			return nil, err
		}
		a.writeLimit, a.patience = 200*time.Millisecond, 20*time.Second
		return a.serve(c.state.surfaces)
	}
	c.start()
	c.note("deaf", "yes")
	sid := c.create(claudeManual, "anthropic/haiku")
	_, err := c.call("POST", c.p.sessionPath(sid)+"/prompt", obj{"text": strings.Repeat("0123456789abcdef", 10<<10), "id": "msg_" + token()[:26]})
	if err == nil || !strings.Contains(err.Error(), "입력을 받지 않아") {
		t.Errorf("a message that is not read: %v", err)
	}
	c.note("deaf", "")
	c.soon("the end of the process", func() bool {
		_, err := c.call("POST", c.p.sessionPath(sid)+"/prompt", obj{"text": "Again", "id": "msg_" + token()[:26]})
		return err == nil
	})
	if how := c.ends(sid); how != "succeeded" {
		t.Errorf("the next message %s", how)
	}
}

// A chat somebody opens in a terminal while its process waits here is noticed
// before the next message.
func TestClaudeNoticesATerminalWhileItWaits(t *testing.T) {
	c, stage := startStagedClaude(t)
	sid := c.create(claudeManual, "anthropic/haiku")
	p := c.turn(stage, sid, "Go")
	answer := claudeAnswers("msg_1", claudeSays("Done."))
	p.says(answer)
	c.saves(sid, p, "Go", answer)
	p.ends()
	c.ends(sid)
	stage.sessions = `[{"pid":1,"sessionId":"` + sid + `"}]`
	if why := c.refused(sid); !strings.Contains(why, "다른 Claude Code에서 열려") || p.gone() {
		t.Errorf("a message beside a terminal: %s", why)
	}
	stage.sessions = "[]"
	if c.turn(stage, sid, "Go on") != p {
		t.Error("the process was given up")
	}
}

// The child can exit between queuing a line and learning whether it was
// written. Hold Write until the reader has observed that exit.
type claudeClosingPipe struct {
	started, release chan struct{}
	err              error
}

func (w *claudeClosingPipe) Write(b []byte) (int, error) {
	close(w.started)
	<-w.release
	if w.err != nil {
		return 0, w.err
	}
	return len(b), nil
}

func (w *claudeClosingPipe) Close() error { return nil }

func TestClaudeExitDuringPromptWrite(t *testing.T) {
	for _, tc := range []struct {
		name        string
		err         error
		wantFailure bool
	}{
		{"not delivered", io.ErrClosedPipe, false},
		{"delivered but unanswered", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := &claudeAdapter{ctx: t.Context(), hub: newProviderSSEHub()}
				events, unsubscribe := a.hub.subscribe()
				defer unsubscribe()
				pipe := &claudeClosingPipe{make(chan struct{}), make(chan struct{}), tc.err}
				c := &claudeChat{id: "session", title: "Fixture", log: &claudeLog{}}
				p := &claudeProcess{chat: c, sub: &gatedSubprocess{stdin: pipe}, words: newNativeLogBuffer(), waiting: map[string]chan claudeReply{}}
				c.proc = p
				result := make(chan error, 1)
				go func() { result <- a.send(c, p, &claudeQueued{uuid: "first", text: "fixture"}) }()
				<-pipe.started
				p.mu.Lock()
				p.waiting = nil
				p.mu.Unlock()
				go a.gone(p)
				synctest.Wait()
				close(pipe.release)
				if err := <-result; (err == nil) != (tc.err == nil) {
					t.Fatalf("write returned %v", err)
				}
				synctest.Wait()
				if c.proc != nil || len(c.queue) != 0 || c.run != nil {
					t.Fatal("the closed process kept a message")
				}
				var failures int
				for len(events) > 0 {
					if strings.Contains(string(<-events), "session.execution.failed") {
						failures++
					}
				}
				if (tc.wantFailure && failures != 1) || (!tc.wantFailure && failures != 0) {
					t.Fatalf("%d failures for a write that returned %v", failures, tc.err)
				}
			})
		})
	}
}
