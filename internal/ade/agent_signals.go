package ade

import (
	"net/http"
	"regexp"
	"strings"
)

// An adapter turns a CLI's own protocol into the events OpenCode sends. Some
// things a CLI reports have no such event. Adapters send them as these:
//
//	session.plan.updated       entries: [{content, status, priority}], the whole
//	                           plan each time; an empty list clears it
//	session.subagent.updated   id (the tool call), assistantMessageID,
//	                           agents: [{id, name, agent, task, status, note, model,
//	                           tool, target, toolStarted, toolCount, tokens, cost, durationMs}]
//	session.notice             level (info|warning|error), message, source
//	session.extension.updated  key, text; an empty text clears the key
//
// They describe the running work, not the conversation, so none of them makes
// a client read the session's messages again.
func agentSignal(typ string) bool {
	switch typ {
	case "session.plan.updated", "session.subagent.updated", "session.notice", "session.extension.updated":
		return true
	}
	return false
}

// Extensions of terminal programs color their text. Only the text is wanted.
var terminalEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[@-Z\\^_])`)

func terminalText(s string) string {
	return strings.TrimSpace(terminalEscape.ReplaceAllString(s, ""))
}

// writeAdapterConfig answers GET /api/config the way OpenCode does, with the
// documents its config is made of. todo says that the CLI's agents have a tool
// to keep a to-do list with.
func writeAdapterConfig(w http.ResponseWriter, model string, todo bool) {
	info := obj{"experimental": obj{"todo": todo}}
	if model != "" {
		info["model"] = model
	}
	writeJSON(w, []obj{{"type": "document", "info": info}})
}
