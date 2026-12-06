package ade

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProviderProfileBinding(t *testing.T) {
	cfg := Config{ID: "custom", Protocol: "v2", Version: "2.4.3", Profile: t.TempDir()}
	if err := os.Mkdir(filepath.Join(cfg.Profile, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := bindNativeProfile(cfg); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Version = "2.2.5"
	if bindNativeProfile(cfg) == nil {
		t.Fatal("older binary acquired another version's database")
	}
}

func TestExternalPolicyFailsClosed(t *testing.T) {
	c := Config{Management: "external", NativeConfig: "/operator/config.json", Protocol: "v2", Version: "2.4.3", AllowEnv: []string{"OPENCODE_CONFIG"}}
	if _, err := externalEnvironment(c); err == nil {
		t.Fatal("inherited configuration override")
	}
	p := &Provider{Config: c}
	p.verifyNativeWorkflowVersion(obj{"version": "2.4.3"})
	if !p.manageSessions {
		t.Fatal("healthy V2 external binary should support session management")
	}
	if p.nativeCapabilities()["jobCancellation"] != false {
		t.Fatal("job cancellation should stay disabled until job API is probed")
	}
}

func TestV2UnknownEventDoesNotInterruptOutput(t *testing.T) {
	// Sanitized Native V2 step and delta fields, plus an unrecognized extension.
	for _, version := range []string{"2.2.5", "2.4.3"} {
		t.Run(version, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for _, kind := range []string{"session.step.started", "fixture.future-event", "session.text.delta"} {
					fmt.Fprintf(w, "data: {\"type\":%q,\"created\":123,\"data\":{\"sessionID\":\"fixture-session\",\"assistantMessageID\":\"fixture-message\",\"delta\":\"sample\"}}\n\n", kind)
				}
				if version == "2.4.3" {
					fmt.Fprint(w, "data: {\"type\":\"session.step.first-token\",\"created\":124,\"data\":{\"sessionID\":\"fixture-session\",\"assistantMessageID\":\"fixture-message\"}}\n\n")
				}
			}))
			defer srv.Close()
			p := &Provider{Config: Config{Protocol: "v2", Version: version}, address: srv.URL, client: srv.Client(), epoch: "fixture"}
			tracker := executionTracker{}
			err := p.subscribe(context.Background(), func() {}, func(e obj) { tracker.apply(p, Session{}, str(e["type"]), object(e["data"]), e) })
			if err != nil {
				t.Fatal(err)
			}
			step := tracker.row("step:fixture-message")
			if step == nil || step.FirstOutputObserved == 0 || (step.NativeFirstToken > 0) != (version == "2.4.3") {
				t.Fatalf("wrong output provenance: %+v", step)
			}
		})
	}
}
