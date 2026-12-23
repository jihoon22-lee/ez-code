package ade

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

// An MCP server can ask the user for input while one of its tools runs. The
// request reaches OpenCode on the server's connection, so OpenCode files it
// under the session "global" and does not say which session's call it is for.
// ez-code finds that session, since a request shown nowhere leaves the call,
// and with it the run, waiting forever. The call is the session's own, named
// "<server>_<tool>", or one its execute call is running ("<server>.<tool>").
const globalSession = "global"

var mcpToolNameUnsafe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// placeGlobalRequests gives such requests the session that is calling a tool
// of the asking server, or else the latest one running in the workspace. It
// is certain only of the one session that runs, or of the one whose execute
// call names the server while every running session is known: a tool's flat
// name does not tell server "a" from "a_b", and what a session that is not
// connected to ez-code calls is not seen. Otherwise the request says Unsure.
// A request keeps the session it was first given, unless that was a guess and
// the session is certain now. running are the Native IDs that run in the
// workspace, hidden how many more run there that ez-code does not show.
// Called under State.mu.
func (s *State) placeGlobalRequests(p *Provider, requests []AttentionRequest, running []string, hidden int) {
	alone := len(running) == 1 && hidden == 0
	for i := range requests {
		req := &requests[i]
		if req.Native != globalSession {
			continue
		}
		known := s.placedRequest(p, req)
		if known != nil && (!known.Unsure || known.Status != "pending") {
			req.placeAs(&known.AttentionRequest)
			continue
		}
		server := mcpToolNameUnsafe.ReplaceAllString(req.Server, "_")
		type candidate struct {
			native string
			call   ExecutionItem
			named  bool // the call names the server itself
			seen   int64
		}
		var calling, others []candidate
		for _, native := range running {
			key := p.ID + "~" + native
			found := candidate{native: native, seen: s.sessions[key].Updated}
			if record := s.executions[key]; record != nil && server != "" {
				for _, row := range record.tracker.rows {
					if row.Kind != "tool" || row.Status != "running" || row.Observed < found.call.Observed {
						continue
					}
					named := slices.ContainsFunc(row.inner, func(name string) bool { return strings.HasPrefix(name, server+".") })
					if named || strings.HasPrefix(row.Title, server+"_") {
						found.call, found.named = row.ExecutionItem, named
					}
				}
			}
			if found.call.ID != "" {
				found.seen = found.call.Observed
				calling = append(calling, found)
			} else {
				others = append(others, found)
			}
		}
		certain := alone || len(calling) == 1 && calling[0].named && hidden == 0
		if known != nil && !certain {
			req.placeAs(&known.AttentionRequest)
			continue
		}
		if len(calling) == 0 {
			calling = others
		}
		if len(calling) == 0 {
			continue
		}
		owner := slices.MaxFunc(calling, func(a, b candidate) int { return cmp.Compare(a.seen, b.seen) })
		req.placeAs(&AttentionRequest{Native: owner.native, Message: owner.call.Message, Call: owner.call.Part, Unsure: !certain})
	}
}

func (s *State) placedRequest(p *Provider, req *AttentionRequest) *inboxEntry {
	for key, entry := range s.inbox {
		if entry.Provider == p.ID && entry.Workspace == p.workspaceID && entry.replyTo == globalSession && key.Kind == req.Kind && key.ID == req.ID {
			return entry
		}
	}
	return nil
}

// placeAs shows a global request in the session of another one. The answer
// still goes to the address OpenCode gave it.
func (req *AttentionRequest) placeAs(placed *AttentionRequest) {
	req.replyTo = req.Native
	req.Native, req.Message, req.Call, req.Unsure = placed.Native, placed.Message, placed.Call, placed.Unsure
}

// address is the Native session a reply names.
func (req *AttentionRequest) address() string {
	if req.replyTo != "" {
		return req.replyTo
	}
	return req.Native
}
