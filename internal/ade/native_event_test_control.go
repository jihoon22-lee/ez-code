package ade

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Native event disconnection is only available to the disposable integration
// harness. It cancels the event GET's context and has no mutation API.
type nativeEventTestControl struct {
	mu        sync.Mutex
	providers map[string]*nativeEventTestProbe
}

type nativeEventTestProbe struct {
	provider        *Provider
	cancel          context.CancelFunc
	opens           uint64
	reconciliations uint64
}

func dedicatedNativeEventTestEnabled() bool {
	if os.Getenv("EZ_CODE_TEST_NATIVE_RECONNECT") != "1" {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	cache, err := filepath.EvalSymlinks(filepath.Join(home, ".cache"))
	if err != nil {
		return false
	}
	root, err := filepath.EvalSymlinks(Root())
	if err != nil || filepath.Dir(root) != cache || !strings.HasPrefix(filepath.Base(root), "ez-code-test-") {
		return false
	}
	info, err := os.Stat(root)
	return err == nil && info.IsDir() && info.Mode().Perm() == 0o700
}

func (c *nativeEventTestControl) subscribe(ctx context.Context, p *Provider, connected func(), event func(obj), unparsable func()) error {
	if c == nil {
		return p.subscribe(ctx, connected, event, unparsable)
	}
	stream, cancel := context.WithCancel(ctx)
	defer cancel()
	var probe *nativeEventTestProbe
	defer func() {
		c.mu.Lock()
		if probe != nil {
			probe.cancel = nil
		}
		c.mu.Unlock()
	}()
	return p.subscribe(stream, func() {
		c.mu.Lock()
		probe = c.providers[p.ID]
		if probe == nil || probe.provider != p {
			probe = &nativeEventTestProbe{provider: p}
			c.providers[p.ID] = probe
		}
		probe.opens++
		probe.cancel = cancel
		c.mu.Unlock()
		connected()
	}, event, unparsable)
}

func (c *nativeEventTestControl) reconciled(p *Provider) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if probe := c.providers[p.ID]; probe != nil && probe.provider == p {
		probe.reconciliations++
	}
}

func (s *State) nativeEventTestStatus(w http.ResponseWriter, r *http.Request) {
	c := s.nativeEventTest
	if c == nil {
		http.NotFound(w, r)
		return
	}
	id, epoch := r.URL.Query().Get("provider"), r.URL.Query().Get("epoch")
	s.mu.Lock()
	p := s.providers[id]
	s.mu.Unlock()
	if p == nil || epoch == "" || p.epoch != epoch {
		http.Error(w, "test provider generation changed", http.StatusConflict)
		return
	}
	c.mu.Lock()
	probe := c.providers[id]
	if probe == nil || probe.provider != p || r.Method == http.MethodPost && probe.cancel == nil {
		c.mu.Unlock()
		http.Error(w, "test provider stream is unavailable", http.StatusConflict)
		return
	}
	if r.Method == http.MethodPost {
		cancel := probe.cancel
		probe.cancel = nil
		c.mu.Unlock()
		cancel()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	view := obj{"opens": probe.opens, "reconciliations": probe.reconciliations, "connected": probe.cancel != nil}
	c.mu.Unlock()
	writeJSON(w, view)
}
