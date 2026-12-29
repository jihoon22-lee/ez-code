package ade

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestSessionCreationReceiptReusesOnlyTheOriginalOpening(t *testing.T) {
	f := newAssignFixture(t)
	route := f.s.createSessionRoute(t.Context())
	ask := func(id, title string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(obj{"title": title, "provider": "native", "model": "demo/demo", "agent": "build",
			"project": "home", "requestId": id, "workspace": f.chat.Workspace})
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/sessions", bytes.NewReader(raw))
		req.Header.Set("X-Ez-Session-Store", "v1:"+f.p.storageScope)
		route(w, req)
		return w
	}
	if w := ask("not-an-id", "검토"); w.Code != 400 {
		t.Fatalf("invalid id %d", w.Code)
	}
	id := managedRequestID(404)
	first := decoded[obj](t, ask(id, "검토"), 200)
	second := decoded[obj](t, ask(id, "검토"), 200)
	if first["key"] == nil || first["key"] != second["key"] {
		t.Fatalf("replay: %v %v", first, second)
	}
	if w := ask(id, "다른 제목"); w.Code != 409 {
		t.Fatalf("different input: %d", w.Code)
	}
	delete(f.s.sessions, str(first["key"]))
	if w := ask(id, "검토"); w.Code != 409 {
		t.Fatalf("removed session: %d", w.Code)
	}
	if want := 1; len(f.opened()) != want {
		t.Fatalf("%d Native sessions, want %d", len(f.opened()), want)
	}
}

func TestSessionCreationHoldsUnfinishedRequests(t *testing.T) {
	f := newAssignFixture(t)
	in := sessionRequest{RequestID: managedRequestID(441), Provider: "native", Project: "home", Workspace: f.chat.Workspace, Model: "demo/demo", Agent: "build", Title: "미정"}
	replies := make(chan error, 2)
	for range 2 {
		go func() { _, _, err := f.s.claimOpening(t.Context(), f.p, in); replies <- err }()
	}
	a, b := <-replies, <-replies
	if (a == nil) == (b == nil) {
		t.Fatalf("reservation %v, %v", a, b)
	}
	if _, _, err := f.s.createSessionInStore(t.Context(), nil, in); err == nil || len(f.opened()) != 0 {
		t.Fatalf("Native request repeated: %v", err)
	}
}
