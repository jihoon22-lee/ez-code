package ade

import (
	"slices"
	"testing"
)

// readinessFixture is a Daemon with one Provider in a chosen lifecycle and
// one session. It has no project registry, so the queue contributes nothing.
func readinessFixture(lifecycle string) (*State, *providerControl) {
	s := newState()
	p := &Provider{Config: Config{ID: "native", Name: "Native", Protocol: "v2"}, epoch: "ep"}
	control := &providerControl{config: p.Config, lifecycle: lifecycle}
	s.providers[p.ID] = p
	s.controls = map[string]*providerControl{p.ID: control}
	s.sessions["native~s1"] = Session{Key: "native~s1", Native: "s1", Title: "결제 리팩터링", Provider: p.ID}
	return s, control
}

func TestUpdateReadinessIgnoresAStoppedProvider(t *testing.T) {
	s, _ := readinessFixture("stopped")
	// Work recorded before the stop belongs to a process that is gone.
	s.executions["native~s1"] = &sessionExecution{tracker: executionTracker{rows: []executionEntry{{ExecutionItem: ExecutionItem{Kind: "job", Status: "running", Epoch: "ep"}}}}}
	if blockers := readinessBlockers(t, s); len(blockers) != 0 {
		t.Fatalf("a stopped Provider blocked the update: %q", blockers)
	}
}

func TestUpdateReadinessNamesAProviderThatIsNotSettled(t *testing.T) {
	for _, lifecycle := range []string{"starting", "stopping", "failed", ""} {
		s, _ := readinessFixture(lifecycle)
		if blockers := readinessBlockers(t, s); !slices.Equal(blockers, []string{"Native 실행 상태 확인 필요"}) {
			t.Errorf("lifecycle %q: %q", lifecycle, blockers)
		}
	}
	// Running without a confirmed API and event stream is not a state the
	// Daemon can read activity from either.
	s, _ := readinessFixture("running")
	if blockers := readinessBlockers(t, s); !slices.Equal(blockers, []string{"Native 실행 상태 확인 필요"}) {
		t.Fatalf("running without health: %q", blockers)
	}
}

func TestUpdateReadinessWaitsForALifecycleChange(t *testing.T) {
	s, control := readinessFixture("stopped")
	control.admission.Lock()
	blockers := readinessBlockers(t, s)
	control.admission.Unlock()
	if !slices.Equal(blockers, []string{"Native 상태 변경 중"}) {
		t.Fatalf("held admission: %q", blockers)
	}
	// The check released what it took: the next lifecycle change is not stuck.
	if blockers := readinessBlockers(t, s); len(blockers) != 0 {
		t.Fatalf("after the change: %q", blockers)
	}
	if !control.admission.TryLock() {
		t.Fatal("readiness kept the admission lock")
	}
	control.admission.Unlock()
}

func TestUpdateReadinessNamesTheSessionWithABackgroundJob(t *testing.T) {
	s, _ := readinessFixture("starting")
	job := func(status, epoch string) *sessionExecution {
		return &sessionExecution{tracker: executionTracker{rows: []executionEntry{{ExecutionItem: ExecutionItem{Kind: "job", Status: status, Epoch: epoch}}}}}
	}
	want := "결제 리팩터링 · 백그라운드 작업 실행 중"
	for _, status := range []string{"running", "queued", "retry"} {
		s.executions["native~s1"] = job(status, "ep")
		if blockers := readinessBlockers(t, s); !slices.Contains(blockers, want) {
			t.Errorf("job %s: %q", status, blockers)
		}
	}
	// A finished job, a job of an earlier Provider process, and a job of a
	// session that is no longer listed do not hold the update.
	for name, set := range map[string]func(){
		"finished":      func() { s.executions["native~s1"] = job("completed", "ep") },
		"earlier epoch": func() { s.executions["native~s1"] = job("running", "old") },
		"unlisted":      func() { delete(s.executions, "native~s1"); s.executions["native~gone"] = job("running", "ep") },
		"run, not a job": func() {
			s.executions = map[string]*sessionExecution{"native~s1": {tracker: executionTracker{rows: []executionEntry{{ExecutionItem: ExecutionItem{Kind: "run", Status: "running", Epoch: "ep"}}}}}}
		},
	} {
		set()
		if blockers := readinessBlockers(t, s); slices.Contains(blockers, want) {
			t.Errorf("%s: %q", name, blockers)
		}
	}
}

func TestUpdateReadinessWaitsForAnOpenForm(t *testing.T) {
	s, _ := readinessFixture("stopped")
	s.surfaces.mu.Lock()
	if s.surfaces.pending == nil {
		s.surfaces.pending = map[string]*pendingSurface{}
	}
	s.surfaces.pending["form"] = &pendingSurface{owner: surfaceOwner{Project: "proj", Workspace: "ws", Session: "native~s1"}}
	s.surfaces.mu.Unlock()
	if blockers := readinessBlockers(t, s); !slices.Equal(blockers, []string{"화면 입력 대기 중"}) {
		t.Fatalf("open form: %q", blockers)
	}
	s.surfaces.mu.Lock()
	delete(s.surfaces.pending, "form")
	s.surfaces.mu.Unlock()
	if blockers := readinessBlockers(t, s); len(blockers) != 0 {
		t.Fatalf("answered form: %q", blockers)
	}
}
