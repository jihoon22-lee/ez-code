package ade

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFixtureModelFailsArmedRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("streams the fixture reply")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	barrier := &modelBarrier{}
	requests := new(atomic.Uint64)
	base, err := demoModel(ctx, requests, barrier)
	if err != nil {
		t.Fatal(err)
	}
	failRoute := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		barrier.failRoute(w, httptest.NewRequest(method, "/ipc/test-model/fail", strings.NewReader(body)))
		return w
	}
	for _, bad := range []string{`{"status":399,"count":1}`, `{"status":600,"count":1}`, `{"status":503,"count":0}`, `{"status":503,"count":21}`, `{"status":503}`, `{"status":503,"count":1,"x":1}`, `nope`} {
		if w := failRoute("POST", bad); w.Code != 400 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	if w := failRoute("POST", `{"status":500,"count":5}`); w.Code != 204 {
		t.Fatal(w.Code)
	}
	// A later arming replaces the remaining count.
	if w := failRoute("POST", `{"status":503,"count":2}`); w.Code != 204 {
		t.Fatal(w.Code)
	}
	post := func() (int, string) {
		t.Helper()
		response, err := http.Post(base+"/chat/completions", "application/json",
			strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	for i := 0; i < 2; i++ {
		status, body := post()
		if status != 503 || !strings.Contains(body, `"message":"Fixture upstream failure"`) || !strings.Contains(body, `"type":"server_error"`) || strings.Contains(body, "data:") {
			t.Fatalf("failure %d: %d %s", i, status, body)
		}
	}
	if status, body := post(); status != 200 || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("recovered: %d %s", status, body)
	}
	if n := requests.Load(); n != 3 {
		t.Fatalf("requests = %d", n)
	}
	var view struct{ Remaining, Failed int }
	if err := json.Unmarshal(failRoute("GET", "").Body.Bytes(), &view); err != nil || view.Remaining != 0 || view.Failed != 2 {
		t.Fatalf("%+v %v", view, err)
	}
}
