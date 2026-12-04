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
