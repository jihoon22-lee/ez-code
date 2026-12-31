package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const attachedText = "이 내용을 참고해"

func fileOf(workspace, name string) obj {
	return obj{"kind": "file", "workspace": workspace, "value": name}
}

// asksToSend is the approval a refused message names.
func asksToSend(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	refusedWith(t, w, http.StatusConflict, errProjectBoundary.Error(), codeProjectBoundary)
	return w.Header().Get("Ez-Approval")
}

// sendAnswered sends a message again with the answer to its approval.
func (f *scopeFixture) sendAnswered(request, consent, approval string, refs ...obj) *httptest.ResponseRecorder {
	f.t.Helper()
	f.s.mu.Lock()
	delete(f.s.submitting, f.row.Key)
	f.s.mu.Unlock()
	return f.prompt(f.answeredBody(request, consent, approval, refs...))
}

func (f *scopeFixture) answeredBody(request, consent, approval string, refs ...obj) obj {
	return obj{"text": attachedText, "requestId": request, "project": "a", "workspace": "w1", "epoch": "first", "generation": f.s.generation,
		"native": obj{"references": refs, "grants": []string{approval}, "consent": consent}}
}

// allowedFrom are the consents of Project A, as "target kind".
func (f *scopeFixture) allowedFrom() string {
	var list []string
	for _, item := range f.access("a").Access {
		list = append(list, item.Target+" "+item.Kind)
	}
	slices.Sort(list)
	return strings.Join(list, ", ")
}

func TestAMessageBringsTheAnswerAboutItsFiles(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	inside := f.nest() // Project C, in a folder of B
	for name, dir := range map[string]string{"api.md": f.b1, "errors.md": f.b1, "notes.md": inside} {
		writeFile(t, dir, name, "of "+name)
	}
	refs := []obj{fileOf("b1", "api.md"), fileOf("c1", "notes.md")}
	sent := func(w *httptest.ResponseRecorder, names ...string) {
		t.Helper()
		if w.Code != http.StatusAccepted {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		got := f.attached()
		for _, name := range names {
			if got[name] != "of "+name {
				t.Errorf("attached %v", got)
			}
		}
		if len(got) != len(names) || len(f.s.transfers.pending("")) != 0 {
			t.Errorf("attached %v, still asking %+v", got, f.s.transfers.pending(""))
		}
	}

	request := token()[:32]
	id := asksToSend(t, f.transferPrompt(request, attachedText, refs))
	sent(f.sendAnswered(request, sendOnce, id, refs...), "api.md", "notes.md")
	if got := f.allowedFrom(); got != "" {
		t.Errorf("once keeps %q", got)
	}

	request = token()[:32]
	id = asksToSend(t, f.transferPrompt(request, attachedText, refs))
	sent(f.sendAnswered(request, sendRemember, id, refs...), "api.md", "notes.md")
	if got := f.allowedFrom(); got != "b send, c send" {
		t.Errorf("kept %q", got)
	}
	sent(f.transferPrompt(token()[:32], attachedText, []obj{fileOf("b1", "errors.md"), fileOf("b1", "vendor/notes.md")}), "errors.md", "notes.md")
	if f.s.projectScope.allowed("a", "b", accessUse) || f.s.projectScope.allowed("b", "a", accessSend) {
		t.Error("it allows more than to send what the user attaches")
	}

	// Taken back, only that Project is asked about.
	if w := f.request(http.MethodDelete, "/api/projects/a/access/send/c"); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	request = token()[:32]
	id = asksToSend(t, f.transferPrompt(request, attachedText, refs))
	if item, _ := f.s.transfers.get(f.row.Key, id); len(item.Items) != 1 || item.Items[0].Target != "c" || item.TargetName != "C" || item.Value != "notes.md" {
		t.Errorf("asked about %+v", item)
	}
	// The user allows it for the agent meanwhile, which is for this as well.
	f.allow("a", accessUse, "c")
	sent(f.sendAnswered(request, sendOnce, id, refs...), "api.md", "notes.md")
	sent(f.transferPrompt(token()[:32], attachedText, refs), "api.md", "notes.md")
}

func TestAnAnswerIsForWhatTheUserSaw(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	writeFile(t, f.b1, "api.md", "first")
	ref := fileOf("b1", "api.md")
	ask := func() (request, id string) {
		t.Helper()
		request = token()[:32]
		return request, asksToSend(t, f.transferPrompt(request, attachedText, []obj{ref}))
	}
	answer := func(id, action string) {
		t.Helper()
		if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+id, obj{"action": action}); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
	}

	request, id := ask()
	writeFile(t, f.b1, "api.md", "second")
	next := asksToSend(t, f.sendAnswered(request, sendOnce, id, ref))
	if next == id || len(f.s.transfers.pending(f.row.Key)) != 1 {
		t.Error("a changed file is sent with the answer to what it was")
	}
	other, another := ask()
	asksToSend(t, f.sendAnswered(other, sendOnce, next, ref))
	asksToSend(t, f.sendAnswered(other, sendRemember, next, ref))
	answer(another, "reject")
	asksToSend(t, f.sendAnswered(other, sendRemember, another, ref))
	if n, _ := f.native.sent(); n != 0 || f.receipts() != 0 || f.allowedFrom() != "" {
		t.Fatalf("sent %d, kept %q", n, f.allowedFrom())
	}
	for _, native := range []obj{
		{"references": []obj{ref}, "consent": sendOnce},
		{"references": []obj{ref}, "consent": "always", "grants": []string{next}},
		{"references": []obj{ref}, "consent": sendRemember, "grants": []string{next, another}},
	} {
		body := f.answeredBody(token()[:32], "", "")
		body["native"] = native
		if w := f.prompt(body); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s", native, w.Code, w.Body)
		}
	}

	// Another device allowed it while this one was about to.
	request, id = ask()
	answer(id, "once")
	if w := f.sendAnswered(request, sendOnce, id, ref); w.Code != http.StatusAccepted {
		t.Errorf("%d %s", w.Code, w.Body)
	}

	// A folder in the Project is registered while the question is on the screen.
	inside := filepath.Join(f.b1, "vendor")
	makeDirs(t, inside)
	writeFile(t, inside, "notes.md", "notes")
	ref = fileOf("b1", "vendor/notes.md")
	request, id = ask()
	f.nest()
	next = asksToSend(t, f.sendAnswered(request, sendRemember, id, ref))
	if item, _ := f.s.transfers.get(f.row.Key, next); f.allowedFrom() != "b send" || item.TargetName != "C" {
		t.Errorf("kept %q, asked about %+v", f.allowedFrom(), item)
	}
	// What a file of an allowed Project holds is no question.
	writeFile(t, inside, "notes.md", "changed")
	if w := f.sendAnswered(request, sendRemember, next, ref); w.Code != http.StatusAccepted || f.attached()["notes.md"] != "changed" {
		t.Errorf("%d %s, attached %v", w.Code, w.Body, f.attached())
	}
	if item, _ := f.s.transfers.get(f.row.Key, next); item.Status != "used" {
		t.Errorf("still asking %+v", item)
	}
}

func TestNothingIsSentWhenTheConsentIsNotKept(t *testing.T) {
	f := newScopeFixture(t)
	f.inDatabase()
	writeFile(t, f.b1, "api.md", "text")
	ref, request := fileOf("b1", "api.md"), token()[:32]
	id := asksToSend(t, f.transferPrompt(request, attachedText, []obj{ref}))
	table := func(statement string) {
		t.Helper()
		if _, err := f.s.registry.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	table("ALTER TABLE project_access RENAME TO project_access_away")
	refusedWith(t, f.sendAnswered(request, sendRemember, id, ref), http.StatusConflict, errSendUnsaved.Error(), codeAccessUnsaved)
	if n, _ := f.native.sent(); n != 0 || f.receipts() != 0 || f.s.projectScope.allowed("a", "b", accessSend) || len(f.s.transfers.pending(f.row.Key)) != 1 {
		t.Fatalf("sent %d, still asking %+v", n, f.s.transfers.pending(f.row.Key))
	}
	table("ALTER TABLE project_access_away RENAME TO project_access")
	if w := f.sendAnswered(request, sendRemember, id, ref); w.Code != http.StatusAccepted || f.allowedFrom() != "b send" {
		t.Errorf("%d %s, kept %q", w.Code, w.Body, f.allowedFrom())
	}
}

func TestAnAnsweredMessageIsDeliveredOnce(t *testing.T) {
	for _, consent := range []string{sendOnce, sendRemember} {
		t.Run(consent, func(t *testing.T) {
			f := newScopeFixture(t)
			f.inDatabase()
			writeFile(t, f.b1, "api.md", "text")
			ref, request := fileOf("b1", "api.md"), token()[:32]
			id := asksToSend(t, f.transferPrompt(request, attachedText, []obj{ref}))
			raw, err := json.Marshal(f.answeredBody(request, consent, id, ref))
			if err != nil {
				t.Fatal(err)
			}
			var group sync.WaitGroup
			answers := make([]*httptest.ResponseRecorder, 6)
			for i := range answers {
				group.Go(func() {
					answers[i] = httptest.NewRecorder()
					f.mux.ServeHTTP(answers[i], httptest.NewRequest(http.MethodPost, "/api/sessions/"+f.row.Key+"/prompt", strings.NewReader(string(raw))))
				})
			}
			group.Wait()
			taken := 0
			for _, w := range answers {
				if w.Code == http.StatusAccepted {
					taken++
				}
				if w.Header().Get("Ez-Approval") != "" {
					t.Errorf("asked again: %s", w.Body)
				}
			}
			if n, _ := f.native.sent(); n != 1 || taken == 0 || len(f.s.transfers.pending("")) != 0 {
				t.Errorf("delivered %d times, %d taken, still asking %+v", n, taken, f.s.transfers.pending(""))
			}
		})
	}
}
