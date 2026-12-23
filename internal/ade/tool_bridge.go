package ade

import (
	"crypto/sha256"
	"net/http"
	"strings"
	"sync"
)

// toolBridge is where the CLI of one Provider reaches ez-code's tools for
// agents (surface_mcp_bridge.go). Each session is opened with a key of its own,
// and the key says for which session and in which folder a call acts: one
// process may work for many sessions, and what a model writes about itself
// proves nothing.
type toolBridge struct {
	url string

	mu   sync.Mutex
	keys map[[sha256.Size]byte]toolBinding
}

type toolBinding struct{ session, dir string }

// key is a new key for a session in dir. A CLI that says which ID a new session
// got only once it is open is given a key without one, and bind adds it. Until
// then the key shows which tools there are and runs none.
func (t *toolBridge) key(session, dir string) string {
	key := token()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.keys[sha256.Sum256([]byte(key))] = toolBinding{session, dir}
	return key
}

// bind says whose key it is, once.
func (t *toolBridge) bind(key, session string) {
	if t == nil || key == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	id := sha256.Sum256([]byte(key))
	if held, ok := t.keys[id]; ok && held.session == "" {
		held.session = session
		t.keys[id] = held
	}
}

// forget ends a key, as its session is closed or opened with another.
func (t *toolBridge) forget(key string) {
	if t == nil || key == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.keys, sha256.Sum256([]byte(key)))
}

func (t *toolBridge) holder(r *http.Request) (toolBinding, bool) {
	if len(r.Header.Values("Authorization")) != 1 {
		return toolBinding{}, false
	}
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return toolBinding{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	held, ok := t.keys[sha256.Sum256([]byte(key))]
	return held, ok
}
