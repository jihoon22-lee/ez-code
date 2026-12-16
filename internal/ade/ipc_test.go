package ade

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestGatewayNegotiatesProjectWorkspaceCapability(t *testing.T) {
	current := ReleaseContract().Provides
	type handshakeCase struct {
		name     string
		features []string
		missing  string
	}
	cases := []handshakeCase{
		{"current", current, ""},
		{"legacy", []string{"sse", "a2ui-1.0"}, "project-workspaces"},
	}
	for _, feature := range []string{"project-workspaces", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management"} {
		if !slices.Contains(current, feature) {
			t.Fatalf("Daemon did not advertise %s", feature)
		}
		features := slices.DeleteFunc(slices.Clone(current), func(value string) bool { return value == feature })
		cases = append(cases, handshakeCase{feature, features, feature})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
			listener, err := net.Listen("unix", socket())
			if err != nil {
				t.Fatal(err)
			}
			server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, obj{"version": 1, "features": tc.features})
			})}
			go server.Serve(listener)
			defer server.Close()
			err = CheckIPC(context.Background())
			if tc.missing == "" && err != nil || tc.missing != "" && (err == nil || !strings.Contains(err.Error(), tc.missing)) {
				t.Fatalf("missing %q, handshake returned %v", tc.missing, err)
			}
		})
	}
}
func TestLegacyProjectRefKeepsWorktree(t *testing.T) {
	s := newState()
	s.projects["parent"] = Project{ID: "parent", Workspaces: []Workspace{{ID: "ws-main"}, {ID: "ws-old", PreviousProject: "old"}}}
	project, workspace := s.resolveProjectRef("old", "")
	if project != "parent" || workspace != "ws-old" {
		t.Fatal(project, workspace)
	}
}

// The tokens the web stopped checking once direct updates from v0.7.1 ended:
// the Gateway requires them, so a Daemon without one is refused with the
// usual reason, while the Daemon of v0.8.0 and later announces all of them.
var webUncheckedFeatures = []string{"terminal-cwd", "conversation-export", "diagnostics-v1", "telemetry-otlp-v1", "telemetry-otlp-v2", "push-v1", "session-compact-v1", "session-background-v1", "schedule-v1"}

// The features the published v0.9.0 Daemon announces (daemonFeatures at the
// v0.9.0 tag): this Gateway stands in front of it during an update.
var v090DaemonFeatures = []string{"session", "sse", "a2ui-1.0", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "release-admission", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "collaboration-insight", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "prompt-receipt-fence", "sse-heartbeat-event", "extension-management", "usage-ledger", "terminal-cwd", "conversation-export", "health-v1", "provider-autorestart", "diagnostics-v1", "telemetry-otlp-v1", "push-v1", "session-compact-v1", "session-background-v1", "session-activity-v1", "schedule-v1", "telemetry-otlp-v2", "a2a-v1", "session-context-usage-v1", "store-status-v1", "error-codes-v1", "shared-state-v1", "project-trust-v1"}

// What the Gateways of v0.8.0, v0.8.1 and v0.9.0 require (gatewayFeatures,
// the same at the three tags): such a Gateway stands in front of this Daemon
// during an update.
var v080GatewayFeatures = []string{"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management"}

func TestGatewayRequiresTheFeaturesTheWebNoLongerChecks(t *testing.T) {
	handshake := func(t *testing.T, features []string) error {
		t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
		listener, err := net.Listen("unix", socket())
		if err != nil {
			t.Fatal(err)
		}
		server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, obj{"version": 1, "features": features})
		})}
		go server.Serve(listener)
		defer server.Close()
		return CheckIPC(context.Background())
	}
	for _, feature := range webUncheckedFeatures {
		if !slices.Contains(daemonFeatures, feature) || !slices.Contains(v090DaemonFeatures, feature) {
			t.Fatalf("%s is not announced by this Daemon and by v0.9.0's", feature)
		}
		t.Run(feature, func(t *testing.T) {
			without := slices.DeleteFunc(slices.Clone(daemonFeatures), func(value string) bool { return value == feature })
			err := handshake(t, without)
			want := "Daemon에 " + feature + " 기능이 없습니다. 활성 작업 종료 후 업데이트하세요."
			if err == nil || err.Error() != want {
				t.Fatalf("a Daemon without %s: handshake returned %v, want %q", feature, err, want)
			}
		})
	}
	t.Run("v0.9.0", func(t *testing.T) {
		if err := handshake(t, v090DaemonFeatures); err != nil {
			t.Fatalf("the published v0.9.0 Daemon is refused: %v", err)
		}
	})
	for _, feature := range v080GatewayFeatures {
		if !slices.Contains(daemonFeatures, feature) {
			t.Errorf("the Gateway of v0.8.0 to v0.9.0 requires %s, which this Daemon does not announce", feature)
		}
	}
}
