package ade

import "sync"

// Lock order.
//
// These are the Daemon's locks that a goroutine holds more than one of at a
// time. A goroutine that holds one of them waits only for locks listed after
// it:
//
//	update gate         releaseAdmission.gate      a request against an update's freeze
//	Provider operation  providerControl.op         one start, stop, restart or edit of a Provider
//	Project             State.projectLife[id]      a Project's registration against work inside it
//	Provider admission  providerControl.admission  submissions against a Provider's lifecycle change
//	checkpoints         State.checkpointMu         the checkpoint index
//	cache write         State.cacheWrite           one writer of the Provider cache
//	surface slots       surfaceBroker.slots        one writer of the Workspace and Project panels
//	state               State.mu                   everything the Daemon holds in memory
//	watermark           releaseAdmission.flushMu   one writer of the activity watermark
//
// Two locks of one kind (two Projects, two Providers) are not held together,
// and a read lock is not taken twice: a writer waiting between the two would
// stop both.
//
// TryLock and TryRLock do not wait, so they may be attempted in any order;
// once taken, the lock counts as held for whatever is waited for next.
//
// A lock is released by the goroutine that took it. Where the release is
// handed on as a function (a request's admission, released when the work it
// admitted ends), it comes from Unlocker or RUnlocker, which may be called
// from any goroutine and counts against the one that took the lock. Where
// another goroutine goes on under the lock (a Provider's start at boot), the
// hold itself is passed with handOver.
//
// The other mutexes of this package guard one structure each and are taken
// last, around code that takes no lock from the list above except where their
// own comments say so; they are not checked.
//
// A build with the lockcheck tag checks every acquisition against this order
// and stops the process at the first one out of place (lock_order_check.go).
// CI runs the package's tests that way. Other builds compile the check away.
type lockRank uint8

const (
	rankUpdateGate lockRank = iota + 1
	rankProviderOp
	rankProject
	rankProviderAdmission
	rankCheckpoints
	rankCacheWrite
	rankSurfaceSlots
	rankState
	rankWatermark
)

func (r lockRank) String() string {
	switch r {
	case rankUpdateGate:
		return "update gate"
	case rankProviderOp:
		return "Provider operation"
	case rankProject:
		return "Project"
	case rankProviderAdmission:
		return "Provider admission"
	case rankCheckpoints:
		return "checkpoints"
	case rankCacheWrite:
		return "cache write"
	case rankSurfaceSlots:
		return "surface slots"
	case rankState:
		return "state"
	case rankWatermark:
		return "watermark"
	}
	return "unranked"
}

// lockHolder names the goroutine that took a lock, for a release handed on to
// another one. It is zero in builds that do not check the order.
type lockHolder int64

// lockPlace puts a lock's place in the order into its type, so a zero value
// is already in place.
type lockPlace interface{ rank() lockRank }

type (
	updateGateLock        struct{}
	providerOpLock        struct{}
	projectLifeLock       struct{}
	providerAdmissionLock struct{}
	checkpointsLock       struct{}
	cacheWriteLock        struct{}
	surfaceSlotsLock      struct{}
	stateLock             struct{}
	watermarkLock         struct{}
)

func (updateGateLock) rank() lockRank        { return rankUpdateGate }
func (providerOpLock) rank() lockRank        { return rankProviderOp }
func (projectLifeLock) rank() lockRank       { return rankProject }
func (providerAdmissionLock) rank() lockRank { return rankProviderAdmission }
func (checkpointsLock) rank() lockRank       { return rankCheckpoints }
func (cacheWriteLock) rank() lockRank        { return rankCacheWrite }
func (surfaceSlotsLock) rank() lockRank      { return rankSurfaceSlots }
func (stateLock) rank() lockRank             { return rankState }
func (watermarkLock) rank() lockRank         { return rankWatermark }

// orderedMutex is a sync.Mutex with a place in the lock order. The embedded
// Mutex is what the stall watchdog probes, outside the order.
type orderedMutex[P lockPlace] struct{ sync.Mutex }

func (m *orderedMutex[P]) Lock() {
	lockOrderWait[P](m)
	m.Mutex.Lock()
}

func (m *orderedMutex[P]) TryLock() bool {
	if !m.Mutex.TryLock() {
		return false
	}
	lockOrderTook[P](m)
	return true
}

func (m *orderedMutex[P]) Unlock() {
	m.Mutex.Unlock()
	lockOrderLeft[P](m)
}

// handOver passes the calling goroutine's hold of the lock to the goroutine
// that calls the returned function, which goes on under the lock and releases
// it with Unlock.
func (m *orderedMutex[P]) handOver() (taken func()) {
	lockOrderLeft[P](m)
	return func() { lockOrderTook[P](m) }
}

// orderedRWMutex is a sync.RWMutex with a place in the lock order.
type orderedRWMutex[P lockPlace] struct{ sync.RWMutex }

func (m *orderedRWMutex[P]) Lock() {
	lockOrderWait[P](m)
	m.RWMutex.Lock()
}

func (m *orderedRWMutex[P]) TryLock() bool {
	if !m.RWMutex.TryLock() {
		return false
	}
	lockOrderTook[P](m)
	return true
}

func (m *orderedRWMutex[P]) Unlock() {
	m.RWMutex.Unlock()
	lockOrderLeft[P](m)
}

func (m *orderedRWMutex[P]) RLock() {
	lockOrderWait[P](m)
	m.RWMutex.RLock()
}

func (m *orderedRWMutex[P]) TryRLock() bool {
	if !m.RWMutex.TryRLock() {
		return false
	}
	lockOrderTook[P](m)
	return true
}

func (m *orderedRWMutex[P]) RUnlock() {
	m.RWMutex.RUnlock()
	lockOrderLeft[P](m)
}

// Unlocker returns the release of the write lock the calling goroutine holds,
// for any goroutine to call once.
func (m *orderedRWMutex[P]) Unlocker() func() {
	holder := lockOrderHolder()
	return func() {
		m.RWMutex.Unlock()
		lockOrderLeftBy[P](m, holder)
	}
}

// RUnlocker returns the release of the read lock the calling goroutine holds,
// for any goroutine to call once.
func (m *orderedRWMutex[P]) RUnlocker() func() {
	holder := lockOrderHolder()
	return func() {
		m.RWMutex.RUnlock()
		lockOrderLeftBy[P](m, holder)
	}
}

// RLocker hides sync.RWMutex's own, which would take the read lock outside
// the order; it returns nothing, so a use of it does not compile.
func (m *orderedRWMutex[P]) RLocker() {}
