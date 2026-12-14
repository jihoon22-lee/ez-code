package ade

import (
	"context"
	"errors"
	"net/http"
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
