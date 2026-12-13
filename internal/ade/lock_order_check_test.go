//go:build lockcheck

package ade

import (
	"strings"
	"testing"
)

// outOfOrder runs f on its own goroutine and returns what the check said.
func outOfOrder(f func()) (said string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				said, _ = r.(string)
			}
		}()
		f()
	}()
	<-done
	return said
}

// The check itself: it lets the documented order through, stops a wait that
// goes against it, counts a lock taken with TryLock, and follows a lock that
// another goroutine releases.
func TestTheLockOrderCheckStopsAWaitOutOfOrder(t *testing.T) {
	s := newState()
	s.projects["p"] = Project{ID: "p"}
	project := s.projectLock("p")
	control := &providerControl{}

	if said := outOfOrder(func() {
		control.op.Lock()
		project.RLock()
		control.admission.RLock()
		s.cacheWrite.Lock()
		s.mu.Lock()
		s.mu.Unlock()
		s.cacheWrite.Unlock()
		control.admission.RUnlock()
		project.RUnlock()
		control.op.Unlock()
	}); said != "" {
		t.Fatalf("the documented order was stopped: %s", said)
	}

	if said := outOfOrder(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		project.Lock()
	}); !strings.Contains(said, "waiting for the Project lock while holding the state lock") {
		t.Fatalf("Project after state: %q", said)
	}
	// The wait that was stopped never took the lock.
	if !project.TryLock() {
		t.Fatal("the Project lock is held after a stopped wait")
	}
	project.Unlock()

	if said := outOfOrder(func() {
		if !s.mu.TryLock() {
			panic("state lock busy")
		}
		defer s.mu.Unlock()
		control.admission.RLock()
	}); !strings.Contains(said, "waiting for the Provider admission lock while holding the state lock") {
		t.Fatalf("a lock taken with TryLock was not counted: %q", said)
	}

	if said := outOfOrder(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !control.op.TryLock() { // does not wait
			panic("Provider operation lock busy")
		}
		control.op.Unlock()
	}); said != "" {
		t.Fatalf("a TryLock against the order was stopped: %s", said)
	}

	if said := outOfOrder(func() {
		project.RLock()
		defer project.RUnlock()
		project.RLock()
	}); !strings.Contains(said, "waiting for the Project lock while holding the Project lock") {
		t.Fatalf("a read lock taken twice: %q", said)
	}

	// Taken here, released there with the release RUnlocker gave: the hold is
	// forgotten where it was taken, also while another goroutine reads.
	control.admission.RLock()
	release := control.admission.RUnlocker()
	reading, read := make(chan struct{}), make(chan struct{})
	go func() {
		control.admission.RLock()
		close(reading)
		<-read
		// Still counted as held here: the release above was not taken from it.
		defer func() {
			said, _ := recover().(string)
			control.admission.RUnlock()
			read <- struct{}{}
			if !strings.Contains(said, "waiting for the Provider operation lock while holding the Provider admission lock") {
				t.Errorf("another reader's hold after a handed-over release: %q", said)
			}
		}()
		control.op.Lock()
		control.op.Unlock()
	}()
	<-reading
	if said := outOfOrder(release); said != "" {
		t.Fatalf("a release by another goroutine: %s", said)
	}
	read <- struct{}{}
	<-read
	if said := outOfOrder(func() {
		control.admission.Lock()
		control.admission.Unlock()
	}); said != "" {
		t.Fatalf("after the handed-over release: %s", said)
	}

	// A plain release from a goroutine that did not take the lock is stopped.
	control.admission.RLock()
	if said := outOfOrder(control.admission.RUnlock); !strings.Contains(said, "released by a goroutine with no recorded hold") {
		t.Fatalf("a plain release by another goroutine: %q", said)
	}
	// The read lock itself was let go before the check spoke; only the record
	// of it is left here.
	lockOrderLeft[providerAdmissionLock](&control.admission)
	// A hold passed on: the goroutine that took it is free of it at once, and
	// the one it went to is held to the order by it.
	control.op.Lock()
	taken := control.op.handOver()
	other := &providerControl{}
	other.op.Lock() // not two of a kind: the first is no longer this goroutine's
	other.op.Unlock()
	if said := outOfOrder(func() {
		taken()
		defer control.op.Unlock()
		control.admission.Lock()
		control.admission.Unlock()
	}); said != "" {
		t.Fatalf("under a lock passed on: %s", said)
	}
	s.mu.Lock()
	taken = s.mu.handOver()
	if said := outOfOrder(func() {
		taken()
		defer s.mu.Unlock()
		s.cacheWrite.Lock()
	}); !strings.Contains(said, "waiting for the cache write lock while holding the state lock") {
		t.Fatalf("a wait against the order under a lock passed on: %q", said)
	}

	control.op.Lock() // this goroutine holds nothing later in the order
	control.op.Unlock()

}
