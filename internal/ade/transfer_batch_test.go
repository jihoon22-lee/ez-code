package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"ez-code/internal/progress"
)

func TestTransferBatchIsForOneInputAndOneSnapshot(t *testing.T) {
	f := newScopeFixture(t)
	var refs []obj
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeFile(t, f.b1, name, "original "+name)
		refs = append(refs, obj{"kind": "file", "value": name, "workspace": "b1"})
	}
	request := token()[:32]
	try := func(rid, text string, selected []obj, grants ...string) string {
		w := f.transferPrompt(rid, text, selected, grants...)
		if w.Code != 409 || w.Header().Get("Ez-Approval") == "" {
			t.Fatalf("expected refusal: %d %s", w.Code, w.Body)
		}
		return w.Header().Get("Ez-Approval")
	}
	answer := func(id string, count, status int) {
		t.Helper()
		if w := f.post("/api/sessions/"+f.row.Key+"/boundary/"+id, obj{"action": "once", "count": count}); w.Code != status {
			t.Fatalf("answer %d %s", w.Code, w.Body)
		}
	}
	count := func(want int) {
		t.Helper()
		r := httptest.NewRecorder()
		f.mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/attention", nil))
		var data struct{ Transfers []transferApproval }
		if json.Unmarshal(r.Body.Bytes(), &data) != nil || len(data.Transfers) != want {
			t.Fatalf("attention: %s", r.Body)
		}
		if want > 0 && len(data.Transfers[0].Items) != 3 {
			t.Fatal("not a single batch")
		}
	}
	id := try(request, "message", refs)
	count(1)
	if got := f.s.transfers.pending(f.row.Key)[0]; got.Preview != "message" || got.Items[2].Value != "c.txt" {
		t.Fatalf("batch: %+v", got)
	}
	answer(id, 1, http.StatusConflict)
	writeFile(t, f.b1, "b.txt", "changed")
	answer(id, 3, http.StatusConflict)
	count(0)
	id = try(request, "message", refs)
	answer(id, 3, 200)
	answer(id, 3, 409)
	count(0)
	// No change to the request ID, message or selection can inherit consent.
	try(token()[:32], "message", refs, id)
	try(request, "other", refs, id)
	try(request, "message", refs[:2], id)
	writeFile(t, f.b1, "a.txt", "changed after approval")
	next := try(request, "message", refs, id)
	if next == id || f.receipts() != 0 {
		t.Fatal("changed content reused consent")
	}
	answer(next, 3, 200)
	if w := f.transferPrompt(request, "message", refs, next); w.Code != 202 {
		t.Fatalf("approval: %d %s", w.Code, w.Body)
	}
	if got := f.attached(); len(got) != 3 || got["a.txt"] != "changed after approval" || got["b.txt"] != "changed" {
		t.Fatalf("files %+v", got)
	}
	// A response lost after dispatch is replayed by its receipt even if another file changes.
	writeFile(t, f.b1, "c.txt", "later")
	f.transferPrompt(request, "message", refs, next)
	if n, _ := f.native.sent(); n != 1 || f.receipts() != 1 {
		t.Fatalf("delivered %d times", n)
	}
}

func TestTransferExpiryRefreshesProgressWithoutAnotherRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := progressHarness(t, "2.6.7", "ses_1")
		id, err := h.s.transfers.ask(transferApproval{Session: h.key, Kind: "file", Value: "a.txt"}, h.s.transferChanged)
		if err != nil {
			t.Fatal(err)
		}
		h.s.transferChanged(h.key)
		if got := h.summary(h.key); got.State != progress.Reply || got.Ask.Kind != "transfer" {
			t.Fatalf("before expiry %+v", got)
		}
		time.Sleep(transferLife + time.Millisecond)
		synctest.Wait()
		if _, ok := h.s.transfers.get(h.key, id); ok {
			t.Fatal("approval did not expire")
		}
		if got := states(h.shown(t, h.key)); got != "reply idle" {
			t.Fatalf("shown %s", got)
		}
	})
}
