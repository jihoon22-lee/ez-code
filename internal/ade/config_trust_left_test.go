package ade

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// withoutPlain leaves the fixture with the Provider that reads project
// config only.
func withoutPlain(f *trustFixture) {
	f.s.mu.Lock()
	delete(f.s.providers, "plain")
	delete(f.s.controls, "plain")
	f.s.mu.Unlock()
}

// A folder that leaves the registry is dropped from a Provider only after the
// requests about it that were let through while it was registered have their
// answer: Native reads the folder again for one still on its way.
func TestALeftFolderIsDroppedAfterTheRequestsLetThroughBefore(t *testing.T) {
	f := newTrustFixture(t)
	withoutPlain(f)
	root := t.TempDir()
	project := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	dir := project.Directory
	var mu sync.Mutex
	var heard []string
	note := func(event string) {
		mu.Lock()
		heard = append(heard, event)
		mu.Unlock()
	}
	// The request below is held until answered; any other passes.
	arrived, answer := make(chan struct{}), make(chan struct{})
	var answered sync.Once
	release := func() { answered.Do(func() { close(answer) }) }
	t.Cleanup(release)
	f.native.mu.Lock()
	f.native.own, f.native.loaded = filepath.Join(root, "home"), []string{filepath.Join(root, "home"), dir}
	f.native.on = func(r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/skill" && r.URL.Query().Get("held") == "yes":
			close(arrived)
			<-answer
			note("answered")
		case r.Method == http.MethodDelete && r.URL.Path == "/api/debug/location":
			note("dropped " + r.URL.Query().Get("location[directory]"))
		}
	}
	f.native.mu.Unlock()
	asked := make(chan error, 1)
	go func() {
		_, err := f.reads.inWorkspace(project.ID, project.Workspaces[0]).call(context.Background(), http.MethodGet,
			"/api/skill?held=yes&location%5Bdirectory%5D="+url.QueryEscape(dir), nil)
		asked <- err
	}()
	<-arrived
	left := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		f.mux.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/projects/"+project.ID, nil))
		left <- rec
	}()
	// The Project leaves the registry while the request waits for Native.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		f.s.mu.Lock()
		_, registered := f.s.projects[project.ID]
		f.s.mu.Unlock()
		if !registered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Project did not leave the registry")
		}
	}
	time.Sleep(200 * time.Millisecond)
	release()
	if err := <-asked; err != nil {
		t.Fatalf("the request let through before the Project left: %v", err)
	}
	if rec := <-left; rec.Code != http.StatusNoContent {
		t.Fatalf("unregistering: %d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(heard, []string{"answered", "dropped " + dir}) {
		t.Fatalf("what Native heard, in order: %q", heard)
	}
}

// A Provider started in a folder of its own (as a Daemon of the test model
// starts them) keeps requests about that folder open, such as its event
// stream. That folder is never dropped, and they do not hold back the drop of
// a folder that left.
func TestARequestThatStaysOpenAboutTheStartFolderDoesNotHoldBackADrop(t *testing.T) {
	f := newTrustFixture(t)
	withoutPlain(f)
	root := t.TempDir()
	project := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "mine")), "trust": true}))
	dir, home := project.Directory, filepath.Join(root, "home")
	f.reads.workspace, f.reads.startDirectory = home, home
	var mu sync.Mutex
	var dropped []string
	arrived, done := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(done) })
	f.native.mu.Lock()
	f.native.own, f.native.loaded = home, []string{home, dir}
	f.native.on = func(r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/event":
			close(arrived)
			<-done
		case r.Method == http.MethodDelete && r.URL.Path == "/api/debug/location":
			mu.Lock()
			dropped = append(dropped, r.URL.Query().Get("location[directory]"))
			mu.Unlock()
		}
	}
	f.native.mu.Unlock()
	stream, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go func() { _, _ = f.reads.call(stream, http.MethodGet, "/api/event", nil) }()
	<-arrived
	started := time.Now()
	if rec := f.do("DELETE", "/api/projects/"+project.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("unregistering: %d %s", rec.Code, rec.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(dropped, []string{dir}) || time.Since(started) > 4*time.Second {
		t.Fatalf("dropped %q in %v while the Provider's event stream was open", dropped, time.Since(started).Round(time.Millisecond))
	}
}

// A request about a folder that left the registry, or a folder below it, is
// not sent until the folder is registered again: it was looked up while the
// folder was registered, and the drop of the folder may have gone first.
func TestARequestAboutAFolderThatLeftIsNotSent(t *testing.T) {
	f := newTrustFixture(t)
	withoutPlain(f)
	ctx := context.Background()
	root := t.TempDir()
	dir := lifecycleDirectory(t, filepath.Join(root, "mine"))
	project := f.register(t, jsonText(obj{"directory": dir, "trust": true}))
	if rec := f.do("DELETE", "/api/projects/"+project.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("unregistering: %d %s", rec.Code, rec.Body)
	}
	for _, named := range []string{dir, filepath.Join(dir, "pkg")} {
		f.native.forget()
		_, err := f.reads.call(ctx, http.MethodGet, "/api/skill?location%5Bdirectory%5D="+url.QueryEscape(named), nil)
		if !errors.Is(err, errConfigUntrusted) || len(f.native.about(named)) != 0 {
			t.Fatalf("a request about %s after it left: %v, sent %q", named, err, f.native.about(named))
		}
	}
	f.register(t, jsonText(obj{"directory": dir, "trust": true}))
	f.native.forget()
	if _, err := f.reads.call(ctx, http.MethodGet, "/api/skill?location%5Bdirectory%5D="+url.QueryEscape(dir), nil); err != nil || len(f.native.about(dir)) == 0 {
		t.Fatalf("a request about the folder registered again with the answer: %v", err)
	}
}
