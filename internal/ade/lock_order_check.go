//go:build lockcheck

package ade

import (
	"bytes"
	"fmt"
	"runtime"
	"strconv"
	"sync"
)

// The lockcheck build keeps, for each goroutine, the ordered locks it holds
// or waits for, and panics when one is waited for out of order. It is for
// test runs: it reads the goroutine's ID out of a stack trace on every
// acquisition.

type heldLock struct {
	rank lockRank
	lock any
}

var lockOrder = struct {
	sync.Mutex
	held map[int64][]heldLock
}{held: map[int64][]heldLock{}}

func goroutineID() int64 {
	var buf [64]byte
	// "goroutine 123 [running]:"
	line := buf[:runtime.Stack(buf[:], false)]
	line = bytes.TrimPrefix(line, []byte("goroutine "))
	if i := bytes.IndexByte(line, ' '); i > 0 {
		if id, err := strconv.ParseInt(string(line[:i]), 10, 64); err == nil {
			return id
		}
	}
	panic("lock order: no goroutine ID in the stack header")
}

func lockOrderWait[P lockPlace](lock any) {
	var place P
	rank, id := place.rank(), goroutineID()
	lockOrder.Lock()
	for _, held := range lockOrder.held[id] {
		if held.rank >= rank {
			lockOrder.Unlock()
			panic(fmt.Sprintf("lock order: waiting for the %s lock while holding the %s lock", rank, held.rank))
		}
	}
	lockOrder.held[id] = append(lockOrder.held[id], heldLock{rank, lock})
	lockOrder.Unlock()
}

func lockOrderTook[P lockPlace](lock any) {
	var place P
	id := goroutineID()
	lockOrder.Lock()
	lockOrder.held[id] = append(lockOrder.held[id], heldLock{place.rank(), lock})
	lockOrder.Unlock()
}

// lockOrderLeft forgets the calling goroutine's hold of the lock.
func lockOrderLeft[P lockPlace](lock any) {
	lockOrderLeftBy[P](lock, lockOrderHolder())
}

// lockOrderHolder names the calling goroutine for a release handed on to
// another one.
func lockOrderHolder() lockHolder { return lockHolder(goroutineID()) }

// lockOrderLeftBy forgets the hold of the lock that holder's goroutine took.
// A release nobody recorded a hold for (one called from another goroutine
// than the one that took the lock, without Unlocker or RUnlocker) stops the
// process: forgetting some other goroutine's hold instead would leave the
// check blind to what that goroutine waits for next.
func lockOrderLeftBy[P lockPlace](lock any, holder lockHolder) {
	lockOrder.Lock()
	defer lockOrder.Unlock()
	if lockOrderForget(int64(holder), lock) {
		return
	}
	var place P
	panic(fmt.Sprintf("lock order: the %s lock was released by a goroutine with no recorded hold of it", place.rank()))
}

func lockOrderForget(id int64, lock any) bool {
	held := lockOrder.held[id]
	for i := len(held) - 1; i >= 0; i-- {
		if held[i].lock == lock {
			held = append(held[:i], held[i+1:]...)
			if len(held) == 0 {
				delete(lockOrder.held, id)
			} else {
				lockOrder.held[id] = held
			}
			return true
		}
	}
	return false
}
