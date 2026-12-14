package ade

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// The answer an import carries is about the folder it names. A request
// about a session the Daemon has no row for goes by the rule for such
// sessions all the same: it is sent only when Native answers it without
// reading the session's folder, which is what the import reads.
func TestTheAnswerOfAnImportDoesNotCoverASessionTheDaemonDoesNotKnow(t *testing.T) {
	f := newTrustFixture(t)
	ctx := context.Background()
	trusting := f.reads.trusting()
	f.native.forget()
	if _, err := trusting.call(ctx, http.MethodPost, "/api/session/ses_unknown/command", obj{"command": "init"}); !errors.Is(err, errSessionUnknown) {
		t.Fatalf("a command for a session the Daemon does not know, with the answer: %v", err)
	}
	if sent := f.native.about("ses_unknown"); len(sent) != 0 {
		t.Fatalf("Native was asked:\n%s", strings.Join(sent, "\n"))
	}
	if _, err := trusting.call(ctx, http.MethodGet, "/api/session/ses_unknown", nil); errors.Is(err, errConfigUntrusted) {
		t.Fatalf("the session itself, with the answer: %v", err)
	}
	if len(f.native.about("ses_unknown")) == 0 {
		t.Fatal("the session was not read")
	}
}

// An import with the answer whose registration fails leaves nothing of its
// folder at the Provider: Native was asked with an answer that was never
// recorded, so the folder is dropped like one that left, whatever was read.
func TestAFailedImportWithTheAnswerLeavesNothingOfItsFolderAtTheProvider(t *testing.T) {
	f := newTrustFixture(t)
	withoutPlain(f)
	root := t.TempDir()
	// Registered without the answer; the folder imported lies inside it.
	outer := f.register(t, jsonText(obj{"directory": lifecycleDirectory(t, filepath.Join(root, "outer"))}))
	inner := lifecycleDirectory(t, filepath.Join(outer.Directory, "inner"))
	home := filepath.Join(root, "home")
	f.native.mu.Lock()
	f.native.own, f.native.loaded = home, []string{home, inner}
	f.native.answers = map[string]string{"/api/session/ses_inner": jsonText(obj{"data": obj{"id": "ses_inner", "location": obj{"directory": inner}}})}
	f.native.mu.Unlock()
	rec := f.do("POST", "/api/import", jsonText(obj{"provider": "reads", "epoch": "gen", "trust": true,
		"items": []obj{{"directory": inner, "native": "ses_inner"}}}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("importing a folder inside a registered one: %d %s", rec.Code, rec.Body)
	}
	if read := f.native.sent("GET /api/session/ses_inner"); len(read) == 0 {
		t.Fatalf("the import did not read its session: %q", f.native.seen)
	}
	if dropped := f.native.sent("DELETE /api/debug/location"); len(dropped) != 1 || !strings.Contains(dropped[0], inner) {
		t.Fatalf("what the Provider was told to drop after the import failed: %q", dropped)
	}
}
