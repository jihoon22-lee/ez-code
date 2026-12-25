package ade

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"ez-code/internal/acp"
)

// The process can take most of the initialization budget before the
// first session starts. Only the session tells us what OMP offers.
func TestOMPCatalogStartup(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		init, probe, parent, elapsed time.Duration
		success                      bool
	}{
		{"slow launch and first session", 11, 11, 60, 22, true},
		{"initialization stalled", 21, 0, 60, 20, false},
		{"session stalled", 11, 21, 60, 31, false},
		{"earlier parent deadline", 11, 11, 15, 15, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tc.parent*time.Second)
				defer cancel()
				a := newACPAdapter(ompCLI, Config{ID: "client", Protocol: protocolOMPACP, Env: map[string]string{agentHome: home}})
				a.logs = newNativeLogBuffer()
				requests, send := io.Pipe()
				replies, reply := io.Pipe()
				defer send.Close()
				defer replies.Close()
				a.conn = acp.Connect(ctx, replies, send, a, a.log)
				defer a.conn.Close()
				go func() {
					defer requests.Close()
					defer reply.Close()
					in, out := json.NewDecoder(requests), json.NewEncoder(reply)
					for {
						var msg obj
						if in.Decode(&msg) != nil {
							return
						}
						var result any
						var delay time.Duration
						switch msg["method"] {
						case "initialize":
							delay = tc.init
							result = obj{"protocolVersion": 1}
						case "session/new":
							delay = tc.probe
							result = obj{"sessionId": "probe", "configOptions": (&ompRecorder{}).configOptions()}
						case "session/close":
							result = obj{}
						default:
							t.Errorf("unexpected %v", msg["method"])
							return
						}
						select {
						case <-ctx.Done():
							return
						case <-time.After(delay * time.Second):
						}
						if out.Encode(obj{"jsonrpc": "2.0", "id": msg["id"], "result": result}) != nil {
							return
						}
					}
				}()
				start := time.Now()
				err := a.initialize(ctx)
				if elapsed := time.Since(start); elapsed != tc.elapsed*time.Second {
					t.Errorf("elapsed %s, want %s", elapsed, tc.elapsed*time.Second)
				}
				if !tc.success {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("startup error = %v", err)
					}
					return
				}
				if err != nil || len(a.models) == 0 || len(a.agents) == 0 {
					t.Fatalf("models=%v agents=%v error=%v", a.models, a.agents, err)
				}
			})
		})
	}
}
