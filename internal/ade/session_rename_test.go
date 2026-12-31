package ade

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func (f *scopeFixture) manage(action, title string) int {
	return f.post("/api/sessions/"+f.row.Key+"/manage", obj{"project": "a", "workspace": "w1", "epoch": f.p.epoch, "generation": f.s.generation, "action": action, "title": title}).Code
}

// A name takes nothing from a run or from a request that waits, so it can be
// given at any time. What the other changes would take away still waits for rest.
func TestASessionIsRenamedWhateverItIsAt(t *testing.T) {
	const patch, asks = "PATCH /api/session/ses_1", "/api/permission/request"
	for _, tt := range []struct {
		name string
		busy func(f *scopeFixture)
	}{
		{"it runs", func(f *scopeFixture) { f.row.Status = "running" }},
		{"a prompt is on its way", func(f *scopeFixture) { f.s.markSubmittingLocked(f.row.Key) }},
		{"a permission waits", func(f *scopeFixture) {
			f.row.Status, f.row.Attention.Permissions = "running", 1
			f.native.requests = []obj{{"id": "per_1", "sessionID": "ses_1", "action": "shell", "resources": []string{"make"}}}
		}},
		{"nobody knows what it asks", func(f *scopeFixture) { f.row.Attention.Known = false }},
		{"a form waits", func(f *scopeFixture) {
			f.s.surfaces.pending["form"] = &pendingSurface{owner: surfaceOwner{Project: "a", Workspace: "w1", Session: f.row.Key}}
		}},
		{"a prompt is queued", func(f *scopeFixture) {
			if _, err := f.s.registry.db.Exec("INSERT INTO prompt_queue("+queueColumns+",position) VALUES('q1',?,'a','w1','first',?,'다음 일','waiting',1,1)", f.row.Key, f.s.generation); err != nil {
				f.t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newScopeFixture(t)
			f.s.mu.Lock()
			tt.busy(f)
			f.s.sessions[f.row.Key] = f.row
			f.s.mu.Unlock()

			rest := map[string]string{"fork": "", "archive": "", "delete": f.row.Title}
			if tt.name == "nobody knows what it asks" {
				// The Provider is asked again, and says that nothing waits.
				rest = nil
			}
			for action, title := range rest {
				if code := f.manage(action, title); code != http.StatusConflict {
					t.Errorf("%s was answered with %d", action, code)
				}
			}
			if code := f.manage("rename", "  새 이름 "); code != http.StatusNoContent && code != http.StatusOK {
				t.Fatalf("the name was answered with %d", code)
			}
			f.s.mu.Lock()
			got := f.s.sessions[f.row.Key]
			f.s.mu.Unlock()
			if got.Title != "새 이름" || got.Status != f.row.Status || got.Attention != f.row.Attention {
				t.Errorf("the session is now %+v", got)
			}
			if f.native.session("ses_1")["title"] != "새 이름" || f.native.count(patch) != 1 {
				t.Errorf("OpenCode was asked %d times and has %v", f.native.count(patch), f.native.session("ses_1")["title"])
			}
			if asked := f.native.count("GET " + asks); rest == nil && asked != 0 {
				t.Errorf("the requests were read %d times for a name", asked)
			}
		})
	}
	f := newScopeFixture(t)
	for _, title := range []string{"", " \n", strings.Repeat("가", 5000)} {
		if code := f.manage("rename", title); code != http.StatusBadRequest {
			t.Errorf("%.12q was answered with %d", title, code)
		}
	}
	if f.native.count(patch) != 0 {
		t.Error("OpenCode was sent a name that is none")
	}
}

// The first prompt names a session that has no name yet: it reads the title
// and writes it. A name the user gives in between is the one that stays.
func TestTheUsersNameStaysWhenTheFirstPromptNamesTheSession(t *testing.T) {
	const patch = "PATCH /api/session/ses_1"
	for _, way := range []string{"sent", "queued"} {
		t.Run(way, func(t *testing.T) {
			f := newScopeFixture(t)
			f.row.Title = defaultSessionTitle
			f.s.sessions[f.row.Key] = f.row
			unnamed := f.native.session("ses_1")
			unnamed["title"] = defaultSessionTitle
			f.native.put("ses_1", unnamed)
			f.native.messages = map[string][]obj{}

			renamed := make(chan int, 1)
			writes := 0 // of the title, not of the rules of the session
			f.native.before = func(line string) {
				if line != patch || f.native.count("POST /api/session/ses_1/prompt") == 0 {
					return
				}
				if writes++; writes > 1 {
					return
				}
				// The prompt's own name is about to be written.
				go func() { renamed <- f.manage("rename", "내가 붙인 이름") }()
				select {
				case code := <-renamed:
					t.Errorf("the user's name went first, with %d", code)
				case <-time.After(150 * time.Millisecond):
				}
			}
			if way == "sent" {
				if w := f.prompt(obj{"text": "첫 메시지", "requestId": token()[:32]}); w.Code != http.StatusAccepted {
					t.Fatal(w.Code, w.Body)
				}
			} else {
				(&titleFixture{t: t, s: f.s, row: f.row}).queue(token()[:32], "첫 메시지")
			}
			if code := <-renamed; code != http.StatusNoContent && code != http.StatusOK {
				t.Fatalf("the user's name was answered with %d", code)
			}
			f.s.mu.Lock()
			title := f.s.sessions[f.row.Key].Title
			f.s.mu.Unlock()
			if native := f.native.session("ses_1")["title"]; native != "내가 붙인 이름" || title != "내가 붙인 이름" || writes != 2 {
				t.Fatalf("OpenCode has %v, the list %q after %d names", native, title, writes)
			}
		})
	}
}

// A name asks for the Project while the Daemon sends an answer for the user.
// Neither waits for the other for ever, and both get through.
func TestASessionIsRenamedWhileTheDaemonAnswersForTheUser(t *testing.T) {
	f := newAutoFixture(t, true, "b c")
	f.rules(asksFolders)
	f.waits(obj{"id": "per_1", "action": "external_directory", "resources": []string{f.b1 + "/*"}}, "")
	renamed := make(chan int, 1)
	f.native.before = func(line string) {
		if line != "POST /api/session/ses_1/permission/per_1/reply" {
			return
		}
		go func() { renamed <- f.manage("rename", "바꾼 이름") }()
		select {
		case code := <-renamed:
			t.Errorf("the name did not wait for the answer: %d", code)
		case <-time.After(150 * time.Millisecond):
		}
	}
	f.refresh()
	select {
	case code := <-renamed:
		if code != http.StatusNoContent && code != http.StatusOK {
			t.Fatalf("the name was answered with %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the name waits for ever")
	}
	if !slices.Equal(f.replies(), []string{"per_1 once"}) || f.native.session("ses_1")["title"] != "바꾼 이름" {
		t.Fatalf("answers %q, name %v", f.replies(), f.native.session("ses_1")["title"])
	}
}
