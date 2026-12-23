package ade

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hubEvents(t *testing.T, hub *providerSSEHub) func() []obj {
	t.Helper()
	ch, stop := hub.subscribe()
	t.Cleanup(stop)
	return func() (out []obj) {
		t.Helper()
		for {
			select {
			case frame := <-ch:
				var e obj
				if err := json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(string(frame)), "data: ")), &e); err != nil {
					t.Fatal(err)
				}
				out = append(out, e)
			default:
				return out
			}
		}
	}
}

// Pi waits for no answer to these calls, and ez-code used to drop them.
func TestPiExtensionSignalsReachTheStream(t *testing.T) {
	a := &piRPCAdapter{hub: newProviderSSEHub(), sessions: map[string]*piSessionState{}}
	w := &piRPCWorker{sessionID: "ses", adapter: a}
	events := hubEvents(t, a.hub)
	for _, line := range []string{
		`{"type":"extension_ui_request","id":"1","method":"notify","message":"Command blocked","notifyType":"warning"}`,
		`{"type":"extension_ui_request","id":"2","method":"notify","message":"Done"}`,
		`{"type":"extension_ui_request","id":"3","method":"setStatus","statusKey":"plan","statusText":"\u001b[32m2/3\u001b[39m checks"}`,
		`{"type":"extension_ui_request","id":"4","method":"setStatus","statusKey":"plan"}`,
		`{"type":"extension_ui_request","id":"5","method":"setWidget","widgetKey":"todo","widgetLines":["[x] one","[ ] two"],"widgetPlacement":"aboveEditor"}`,
		`{"type":"extension_ui_request","id":"6","method":"setTitle","title":"pi - work"}`,
		`{"type":"extension_ui_request","id":"7","method":"set_editor_text","text":"try this"}`,
		`{"type":"extension_error","extensionPath":"/home/someone/.pi/gate.ts","event":"tool_call","error":"boom"}`,
	} {
		w.handleRecord(context.Background(), line)
	}
	got := events()
	var notes, texts []string
	for _, e := range got {
		data := object(e["data"])
		if data["sessionID"] != "ses" {
			t.Fatalf("event without its session: %v", e)
		}
		switch e["type"] {
		case "session.notice":
			notes = append(notes, str(data["level"])+" "+str(data["source"])+": "+str(data["message"]))
		case "session.extension.updated":
			texts = append(texts, str(data["key"])+"="+str(data["text"]))
		}
	}
	if want := []string{"warning pi: Command blocked", "info pi: Done", "error gate.ts: boom"}; !slices.Equal(notes, want) {
		t.Fatalf("notices = %q, want %q", notes, want)
	}
	if want := []string{"status:plan=2/3 checks", "status:plan=", "widget:todo=[x] one\n[ ] two", "title=pi - work", "editor=try this"}; !slices.Equal(texts, want) {
		t.Fatalf("extension texts = %q, want %q", texts, want)
	}
}

func TestTerminalText(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                             "plain",
		"\x1b[1;38;2;1;2;3mbold\x1b[0m [x]": "bold [x]",
		"\x1b]8;;https://example.com\x07link\x1b]8;;\x07":     "link",
		"\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\": "link",
		"  진행 2/3 \n": "진행 2/3",
	} {
		if got := terminalText(in); got != want {
			t.Errorf("terminalText(%q) = %q, want %q", in, got, want)
		}
	}
}

// ez-code never writes to the profile a user registered as their own.
func TestExternalPiLoadsTheExtensionFromTheInstanceRoot(t *testing.T) {
	root := t.TempDir()
	path, err := installPiSurfaceExtension(filepath.Join(root, "agent-tools"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil || before.Mode().Perm() != 0o600 {
		t.Fatalf("extension file: %v %v", before, err)
	}
	if again, err := installPiSurfaceExtension(filepath.Join(root, "agent-tools")); err != nil || again != path {
		t.Fatalf("second install: %q %v", again, err)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatal("an unchanged extension was written again")
	}
	if _, err := installPiSurfaceExtension(""); err == nil {
		t.Fatal("an extension without a directory was installed")
	}
}
