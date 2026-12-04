package ade

import (
	"context"
	"net"
	"net/http"
	"testing"
)

func TestGatewayNegotiatesProjectWorkspaceCapability(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		func() {
			t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
			l, err := net.Listen("unix", socket())
			if err != nil {
				t.Fatal(err)
			}
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				features := []string{"sse", "a2ui-1.0"}
				if enabled {
					features = append(features, "project-workspaces", "provider-lifecycle", "execution-history", "attention-replies", "project-management", "session-navigation", "workspace-tools", "terminals", "conversation-parts-v1", "generated-surfaces", "workflows", "parallel-review", "prompt-receipts")
				}
				writeJSON(w, obj{"version": 1, "features": features})
			})}
			go srv.Serve(l)
			defer srv.Close()
			if err := CheckIPC(context.Background()); (err == nil) != enabled {
				t.Fatalf("new capability %v: %v", enabled, err)
			}
		}()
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
