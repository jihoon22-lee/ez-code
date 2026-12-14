package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNativeEventControlCancelsOnlyCurrentEventRequest(t *testing.T) {
	s := newState()
	s.nativeEventTest = &nativeEventTestControl{providers: map[string]*nativeEventTestProbe{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	newMonitor := func(id string) (*Provider, <-chan struct{}) {
		ended := make(chan struct{})
		native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/event" {
				t.Errorf("unexpected Native request %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, ": fixture\n\n")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(ended)
		}))
		t.Cleanup(native.Close)
		p := &Provider{Config: Config{ID: id, Protocol: "v2"}, address: native.URL, epoch: id + "-epoch", client: native.Client(), exited: make(chan struct{})}
		s.mu.Lock()
		s.providers[id] = p
		s.mu.Unlock()
		ready := make(chan struct{})
		go func() {
			_ = s.nativeEventTest.subscribe(ctx, p, func() { close(ready) }, func(obj) {}, nil)
		}()
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Fatal("Native event monitor did not connect")
		}
		return p, ended
	}
	first, firstEnded := newMonitor("first")
	second, secondEnded := newMonitor("second")

	control := func(method, id, epoch string) *httptest.ResponseRecorder {
		result := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/ipc/test-model/native-events?provider="+id+"&epoch="+epoch, nil)
		s.nativeEventTestStatus(result, req)
		return result
	}
	if code := control(http.MethodPost, first.ID, second.epoch).Code; code != http.StatusConflict {
		t.Fatalf("wrong generation status = %d", code)
	}
	s.nativeEventTest.reconciled(first)
	var view struct {
		Connected              bool
		Opens, Reconciliations int
	}
	if result := control(http.MethodGet, first.ID, first.epoch); result.Code != http.StatusOK ||
		json.Unmarshal(result.Body.Bytes(), &view) != nil || !view.Connected || view.Opens != 1 || view.Reconciliations != 1 {
		t.Fatalf("monitor state = %+v", view)
	}
	if code := control(http.MethodPost, first.ID, first.epoch).Code; code != http.StatusNoContent {
		t.Fatalf("disconnect status = %d", code)
	}
	select {
	case <-firstEnded:
	case <-time.After(3 * time.Second):
		t.Fatal("current Native event request was not canceled")
	}
	select {
	case <-secondEnded:
		t.Fatal("unrelated Provider event request was canceled")
	case <-first.exited:
		t.Fatal("the Provider itself was stopped")
	default:
	}
	if code := control(http.MethodPost, first.ID, first.epoch).Code; code != http.StatusConflict {
		t.Fatalf("duplicate disconnect status = %d", code)
	}
}
