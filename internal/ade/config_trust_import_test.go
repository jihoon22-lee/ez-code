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
		"items": []obj{{"directory": inner, "native": "ses_inner"}, {"directory": filepath.Join(root, "missing")}}}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("importing a selection with a missing folder: %d %s", rec.Code, rec.Body)
	}
	if read := f.native.sent("GET /api/session/ses_inner"); len(read) == 0 {
		t.Fatalf("the import did not read its session: %q", f.native.seen)
	}
	if dropped := f.native.sent("DELETE /api/debug/location"); len(dropped) != 1 || !strings.Contains(dropped[0], inner) {
		t.Fatalf("what the Provider was told to drop after the import failed: %q", dropped)
	}
}

// An import may read the session by ID before registration. The refresh
// after it must recheck the registered parent before loading any config.
func TestNestedImportRefreshKeepsParentTrust(t *testing.T) {
	f := newTrustFixture(t)
	if err := f.s.initImports(); err != nil {
		t.Fatal(err)
	}
	outer := f.register(t, jsonText(obj{"directory": t.TempDir()}))
	inner := lifecycleDirectory(t, filepath.Join(outer.Directory, "inner"))
	f.reads.refreshRequests = make(chan *Provider, 1)
	f.native.answers = map[string]string{"/api/session/ses_inner": jsonText(obj{"data": obj{"id": "ses_inner", "location": obj{"directory": inner}}})}
	rec := f.do("POST", "/api/import", jsonText(obj{"provider": "reads", "epoch": "gen", "trust": true,
		"items": []obj{{"directory": inner, "native": "ses_inner"}}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	select {
	case scope := <-f.reads.refreshRequests:
		if scope.workspace != inner || scope.projectID == outer.ID || !f.s.projects[scope.projectID].ConfigTrusted {
			t.Fatalf("wrong import scope: %s at %s", scope.projectID, scope.workspace)
		}
		if _, err := scope.list(context.Background()); !errors.Is(err, errConfigUntrusted) || !strings.Contains(err.Error(), outer.Name) {
			t.Fatalf("refresh should wait for the parent: %v", err)
		}
	default:
		t.Fatal("missing import refresh")
	}
}
