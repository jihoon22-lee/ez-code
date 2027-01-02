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

// The tokens the web uses without checking them: the Gateway requires them, so
// a Daemon without one is refused with the usual reason. From v0.12.1
// the browser sends request IDs when it creates a task or note.
var webUncheckedFeatures = []string{"terminal-cwd", "conversation-export", "diagnostics-v1", "telemetry-otlp-v1", "telemetry-otlp-v2", "push-v1", "session-compact-v1", "session-background-v1", "schedule-v1", "session-progress-v1", "prompt-queue-events-v1", "tasks-v1", "flow-v1", "agents-v1", "work-requests-v1", "work-overview-v1", "provider-compatibility-v1", "search-v2", "snippets-v1", "git-advanced-v1", "git-safety-v1", "transfer-batch-v1", "permission-scopes-v1", "registration-controls-v1", "workspace-editor-v2", "settings-concurrency-v1", "draft-references-v1", "session-creation-v1", "mcp-removal-preview-v1", "ui-guide-state-v1", "reference-preview-v1", "onboarding-v1", "updater-v1", "update-mode-v1", "budget-v1", "budget-details-v1", "project-access-v1", "project-auto-v1", "check-failure-v1", "session-worktree-v1", "usage-session-v1", "saved-answers-v1", "registration-trust-v1", "project-removal-v1", "git-hooks-v1", "typed-commands-v1"}

// What the published Gateways require (gatewayFeatures at their tags): an
// update switches the Daemon first and a rollback the Gateway first, so each
// of them stands in front of this Daemon for a while.
var publishedGatewayFeatures = map[string][]string{
	"v0.8.0 to v0.9.0": {"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management"},
	"v0.11.0":          {"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management", "terminal-cwd", "conversation-export", "diagnostics-v1", "telemetry-otlp-v1", "telemetry-otlp-v2", "push-v1", "session-compact-v1", "session-background-v1", "schedule-v1"},
	"v0.12.0":          {"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management", "terminal-cwd", "conversation-export", "diagnostics-v1", "telemetry-otlp-v1", "telemetry-otlp-v2", "push-v1", "session-compact-v1", "session-background-v1", "schedule-v1", "session-progress-v1", "prompt-queue-events-v1", "tasks-v1", "flow-v1", "agents-v1"},
	"v0.14.2":          {"sse", "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "prompt-receipts", "text-delta-v1", "prompt-queue", "timeline-parts", "surface-panels", "git-index", "session-management", "provider-capabilities-v2", "native-composer-v2", "workspace-search", "v040-ide-tools", "v050-enterprise", "v060-paseo", "read-only-git-review", "extension-management", "terminal-cwd", "conversation-export", "diagnostics-v1", "telemetry-otlp-v1", "telemetry-otlp-v2", "push-v1", "session-compact-v1", "session-background-v1", "schedule-v1", "session-progress-v1", "prompt-queue-events-v1", "tasks-v1", "flow-v1", "agents-v1", "work-requests-v1", "work-overview-v1", "provider-compatibility-v1", "search-v2", "snippets-v1", "git-advanced-v1", "git-safety-v1", "transfer-batch-v1", "permission-scopes-v1", "registration-controls-v1", "workspace-editor-v2", "settings-concurrency-v1", "draft-references-v1", "session-creation-v1", "mcp-removal-preview-v1", "ui-guide-state-v1", "reference-preview-v1", "onboarding-v1", "updater-v1", "update-mode-v1", "budget-v1", "budget-details-v1"},
}

func TestGatewayRequiresTheFeaturesTheWebDoesNotCheck(t *testing.T) {
	for _, feature := range webUncheckedFeatures {
		if !slices.Contains(daemonFeatures, feature) {
			t.Fatalf("%s is not announced by this Daemon", feature)
		}
		t.Run(feature, func(t *testing.T) {
			t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
			listener, err := net.Listen("unix", socket())
			if err != nil {
				t.Fatal(err)
			}
			without := slices.DeleteFunc(slices.Clone(daemonFeatures), func(value string) bool { return value == feature })
			server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, obj{"version": 1, "features": without})
			})}
			go server.Serve(listener)
			defer server.Close()
			err = CheckIPC(context.Background())
			want := "Daemon에 " + feature + " 기능이 없습니다. 실행 중인 세션이 끝난 뒤 업데이트하세요."
			if err == nil || err.Error() != want {
				t.Fatalf("a Daemon without %s: handshake returned %v, want %q", feature, err, want)
			}
		})
	}
	for release, features := range publishedGatewayFeatures {
		for _, feature := range features {
			if !slices.Contains(daemonFeatures, feature) {
				t.Errorf("the Gateway of %s requires %s, which this Daemon does not announce", release, feature)
			}
		}
	}
}
