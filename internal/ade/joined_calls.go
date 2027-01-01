package ade

import (
	"context"
	"errors"
	"sync"
)

// joinedCalls joins simultaneous calls of one request: the later ones get what
// the first one comes to. Only what is on its way lives here; the database
// answers for what is done, even after a restart.
type joinedCalls[T any] struct {
	mu    sync.Mutex
	calls map[string]*joinedCall[T] // by request ID
}

type joinedCall[T any] struct {
	binding string
	done    chan struct{}
	out     T
	err     error
}

// do has work done for a request, or waits for the call that is at it already.
// asked ends when the one who asks no longer waits for an answer.
func (j *joinedCalls[T]) do(asked context.Context, r workRequest, work func() (T, error)) (out T, err error) {
	j.mu.Lock()
	if call := j.calls[r.id]; call != nil {
		j.mu.Unlock()
		if call.binding != r.binding {
			return out, errWorkRequestConflict
		}
		select {
		case <-call.done:
			return call.out, call.err
		case <-asked.Done():
			return out, asked.Err()
		}
	}
	if j.calls == nil {
		j.calls = make(map[string]*joinedCall[T])
	}
	// The error is what those who wait get of a call that ended in a panic.
	call := &joinedCall[T]{binding: r.binding, done: make(chan struct{}), err: errors.New("the request did not come to an end")}
	j.calls[r.id] = call
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		delete(j.calls, r.id)
		j.mu.Unlock()
		close(call.done)
	}()
	call.out, call.err = work()
	return call.out, call.err
}
