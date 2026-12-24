package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// ez-code's tools for agents are an MCP server, and Claude Code takes one that
// its caller serves over the pipe the two already have. A process works on one
// chat, so there is no doubt for which session a call is, and there is no port
// and no key an agent could pass on. Nothing is added to the user's own servers.
const (
	claudeTools       = "ez-code-surface"
	claudeToolsConfig = `{"mcpServers":{"` + claudeTools + `":{"type":"sdk","name":"` + claudeTools + `"}}}`
)

// relay answers a message for that server. A form can take the user minutes,
// and the reader has other things to do.
func (a *claudeAdapter) relay(p *claudeProcess, id string, message obj) {
	ctx, cancel := context.WithCancel(a.ctx)
	p.mu.Lock()
	p.calls[id] = cancel
	p.mu.Unlock()
	go func() {
		defer cancel()
		answer := a.serveTools(ctx, p.chat, message)
		p.mu.Lock()
		_, wanted := p.calls[id]
		delete(p.calls, id)
		p.mu.Unlock()
		if wanted {
			p.answer(id, obj{"mcp_response": answer})
		}
	}()
}

func (a *claudeAdapter) serveTools(ctx context.Context, c *claudeChat, message obj) obj {
	if message["id"] == nil {
		return obj{"jsonrpc": "2.0", "result": obj{}} // a notification, which the pipe has answered too
	}
	params := object(message["params"])
	if message["method"] == "tools/call" {
		a.place(c, params)
	}
	delete(params, "_meta")
	raw, _ := json.Marshal(message)
	key := a.tools.key(c.id, a.where(c))
	defer a.tools.forget(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/mcp", bytes.NewReader(raw))
	var reply obj
	if err == nil {
		req.Header = http.Header{"Authorization": {"Bearer " + key}, "Content-Type": {"application/json"},
			"Accept": {"application/json, text/event-stream"}}
		var res *http.Response
		if res, err = (&inProcessTransport{handler: a.bridge}).RoundTrip(req); err == nil {
			err = json.NewDecoder(res.Body).Decode(&reply)
		}
	}
	if err != nil || reply == nil {
		return obj{"jsonrpc": "2.0", "id": message["id"], "error": obj{"code": -32603, "message": "ez-code could not run the tool"}}
	}
	if message["method"] == "tools/list" {
		for _, v := range rows(object(reply["result"])["tools"]) {
			claudeOffer(object(v))
		}
	}
	return reply
}

// claudeOffer fits a tool to a server with one session. Claude Code keeps the
// tools of a server out of sight until the model searches for them, unless one
// says that it is always needed.
func claudeOffer(tool obj) {
	tool["_meta"] = obj{"anthropic/alwaysLoad": true}
	delete(object(object(tool["inputSchema"])["properties"]), "message_id") // place knows it
}

// place puts a card where the conversation has the call that drew it.
func (a *claudeAdapter) place(c *claudeChat, params obj) {
	args := object(params["arguments"])
	if args == nil {
		return
	}
	if !strings.HasPrefix(str(params["name"]), "ez_surface") {
		return
	}
	id := str(object(params["_meta"])["claudecode/toolUseId"])
	a.mu.Lock()
	defer a.mu.Unlock()
	if call := c.log.calls[id]; call != nil {
		args["message_id"], args["call_id"] = call.message, call.id
	}
}
