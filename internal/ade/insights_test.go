package ade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSessionInsightsScopedNativeTodosAndPlanConflicts(t *testing.T) {
	state, mux := historyTestState(t, "v1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/session/ses_one/todo" || r.Header.Get("x-opencode-directory") != "%2Ftmp%2Fone" {
			t.Errorf("unexpected Native todo scope %s", r.URL)
		}
		writeJSON(w, []obj{{"content": "Fixture task", "status": "pending", "priority": "medium"}})
	})
	root := t.TempDir()
	registry, _, err := openProjects(root, lifecycleDirectory(t, filepath.Join(root, "demo")))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	state.registry = registry
	state.insightRoutes(mux)
	call := func(method, key, route, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/sessions/provider~ses_"+key+route, strings.NewReader(body)))
		return w
	}
	todo := call("GET", "one", "/insights/todo", "")
	if todo.Code != 200 || !strings.Contains(todo.Body.String(), "Fixture task") {
		t.Fatal(todo.Code, todo.Body.String())
	}
	delta := call("GET", "one", "/insights/todo?delta=1", "")
	if delta.Code != 200 || strings.Contains(delta.Body.String(), "updateComponents") || !strings.Contains(delta.Body.String(), "/table/rows") {
		t.Fatal(delta.Code, delta.Body.String())
	}
	if call("GET", "gone", "/insights/tools", "").Code != 404 {
		t.Fatal("unregistered session")
	}
	update := `{"revision":0,"items":[{"text":"review changes","done":false}]}`
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Go(func() { codes <- call("PUT", "one", "/plan", update).Code })
	}
	wg.Wait()
	close(codes)
	outcomes := map[int]int{}
	for code := range codes {
		outcomes[code]++
	}
	if outcomes[200] != 1 || outcomes[409] != 1 {
		t.Fatal(outcomes)
	}
	var saved struct{ Plan sessionPlan }
	value := call("GET", "one", "/insights/plan", "")
	if json.Unmarshal(value.Body.Bytes(), &saved) != nil || saved.Plan.Revision != 1 || len(saved.Plan.Items) != 1 {
		t.Fatal(value.Body.String())
	}
	if strings.Contains(call("GET", "other", "/insights/plan", "").Body.String(), "review changes") {
		t.Fatal("plan leaked into another workspace")
	}
	if call("PUT", "one", "/plan", `{"revision":1,"items":[{"text":" "}]}`).Code != 400 {
		t.Fatal("accepted empty item")
	}
	if state.requests.Load() != 0 {
		t.Fatal("deterministic UI called model")
	}
}
