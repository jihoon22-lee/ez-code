package ade

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeACP is an ACP CLI whose every line the test decides: the executable only
// carries bytes between its standard streams and a socket held here.
type fakeACP struct {
	t   *testing.T
	exe string

	mu   sync.Mutex
	conn net.Conn
	sent []obj // what the CLI was sent, in order
	// answer replies to a request at once. A request it leaves (false) waits
	// in requests for the test.
	answer   func(method string, params obj) (any, bool)
	requests chan obj
	replies  chan obj // answers to what the CLI asked
}

const fakeACPRelay = `#!/usr/bin/env python3
import os, socket, sys, threading
if "--version" in sys.argv:
    print(%q)
    sys.exit(0)
s = socket.socket(socket.AF_UNIX)
s.connect(%q)
def up():
    while True:
        data = os.read(0, 65536)
        if not data:
            break
        s.sendall(data)
    s.shutdown(socket.SHUT_WR)
threading.Thread(target=up, daemon=True).start()
while True:
    data = s.recv(65536)
    if not data:
        os._exit(0)
    while data:
        data = data[os.write(1, data):]
`

type fakeACPError struct {
	code    int
	message string
}

func newFakeACP(t *testing.T, version string, answer func(method string, params obj) (any, bool)) *fakeACP {
	t.Helper()
	// A socket path has to be short.
	dir, err := os.MkdirTemp("", "acp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeACP{t: t, exe: filepath.Join(dir, "cli"), answer: answer, requests: make(chan obj, 16), replies: make(chan obj, 16)}
	if err := os.WriteFile(f.exe, fmt.Appendf(nil, fakeACPRelay, version, ln.Addr().String()), 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for { // a restarted Provider connects again
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conn = conn
			f.mu.Unlock()
			f.serve(conn)
			conn.Close()
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		f.exit()
		<-done
	})
	return f
}

func (f *fakeACP) serve(conn net.Conn) {
	lines := bufio.NewReader(conn)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return
		}
		var msg obj
		if err := json.Unmarshal(line, &msg); err != nil {
			f.t.Errorf("the CLI was sent %q: %v", line, err)
			return
		}
		f.mu.Lock()
		f.sent = append(f.sent, msg)
		answer := f.answer
		f.mu.Unlock()
		method := str(msg["method"])
		switch {
		case method == "":
			f.hold(f.replies, msg)
		case msg["id"] != nil:
			if result, ok := answer(method, object(msg["params"])); ok {
				f.reply(msg, result)
			} else {
				f.hold(f.requests, msg)
			}
		default:
			f.hold(f.requests, msg) // a notification, such as session/cancel
		}
	}
}

// hold keeps msg for the test, which may have ended by now.
func (f *fakeACP) hold(in chan obj, msg obj) {
	select {
	case in <- msg:
	case <-f.t.Context().Done():
	}
}

func (f *fakeACP) line(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		_, _ = f.conn.Write([]byte(line + "\n"))
	}
}

func (f *fakeACP) send(msg obj) {
	raw, err := json.Marshal(msg)
	if err != nil {
		f.t.Error(err)
	}
	f.line(string(raw))
}

func (f *fakeACP) reply(request obj, result any) {
	msg := obj{"jsonrpc": "2.0", "id": request["id"]}
	if failure, ok := result.(fakeACPError); ok {
		msg["error"] = obj{"code": failure.code, "message": failure.message}
	} else {
		msg["result"] = result
	}
	f.send(msg)
}

func (f *fakeACP) update(sid string, update obj) {
	f.send(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": sid, "update": update}})
}

// ask sends a request of the CLI. The answer comes through awaitReply.
func (f *fakeACP) ask(id any, method string, params obj) {
	f.send(obj{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

func (f *fakeACP) awaitReply() obj {
	f.t.Helper()
	return f.await(f.replies, "an answer")
}

func (f *fakeACP) awaitRequest(method string) obj {
	f.t.Helper()
	msg := f.await(f.requests, method)
	if msg["method"] != method {
		f.t.Fatalf("the CLI was asked %v, want %s", msg["method"], method)
	}
	return msg
}

func (f *fakeACP) await(from chan obj, what string) obj {
	f.t.Helper()
	select {
	case msg := <-from:
		return msg
	case <-time.After(10 * time.Second):
		f.t.Fatalf("the CLI waited in vain for %s", what)
		return nil
	}
}

func (f *fakeACP) takeSent() []obj {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

func (f *fakeACP) exit() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		f.conn.Close()
		f.conn = nil
	}
}

func startOMPACPProvider(ctx context.Context, c Config, workspace string, logs *nativeLogBuffer) (*Provider, error) {
	return startOMPACPProviderWithSurfaces(ctx, c, workspace, nil, logs)
}

func startOMPACPProviderWithSurfaces(ctx context.Context, c Config, workspace string, surfaces *surfaceBroker, logs *nativeLogBuffer) (*Provider, error) {
	return startACPProvider(ctx, ompCLI, c, workspace, surfaces, logs)
}

func startPiRPCProvider(ctx context.Context, c Config, workspace string, logs *nativeLogBuffer) (*Provider, error) {
	return startPiRPCProviderWithSurfaces(ctx, c, workspace, nil, logs)
}
