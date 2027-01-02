package ade

import (
	"context"
	"path/filepath"
	"strings"
)

type Attention struct {
	Permissions int  `json:"permissions"`
	Questions   int  `json:"questions"`
	Known       bool `json:"known"`
}

func (p *Provider) pending(ctx context.Context) (map[string]Attention, bool) {
	requests, err := p.attentionRequests(ctx)
	return attentionCounts(requests), err == nil
}
func attentionCounts(requests []AttentionRequest) map[string]Attention {
	counts := map[string]Attention{}
	for _, req := range requests {
		a := counts[req.Native]
		if req.Kind == "permission" {
			a.Permissions++
		} else {
			a.Questions++
		}
		counts[req.Native] = a
	}
	return counts
}

// runningShell is a Native shell command still running in a workspace.
type runningShell struct{ provider, id, session, command, cwd string }

// insideWorkspaces reports whether a directory is one of the workspaces or
// inside one.
func insideWorkspaces(dir string, workspaces []Workspace) bool {
	if dir == "" {
		return false
	}
	dir = filepath.Clean(dir)
	for _, w := range workspaces {
		root := filepath.Clean(w.Directory)
		if dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func executing(status string) bool {
	return status == "running" || status == "busy" || status == "retry"
}

func (s *State) forgetWorkspaceSessions(id, target string, workspaces []Workspace) {
	s.forgetImports(workspaces...)
	left := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		for provider := range s.providers {
			delete(s.scopeLocks, provider+"~"+ws.ID)
			delete(s.scopeNews, provider+"~"+ws.ID)
		}
		left = append(left, ws.ID)
	}
	// Removal waited until no terminal of these workspaces was active, so
	// what is left of them has ended and goes with the workspaces.
	s.terminals.forgetWorkspace(left...)
	for key, row := range s.sessions {
		if row.Project == id && (target == "" || row.Workspace == target) {
			s.removeSession(key)
		}
	}
}
