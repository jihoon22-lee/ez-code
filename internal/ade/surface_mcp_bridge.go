package ade

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// startMCPBridge exposes an ephemeral loopback HTTP JSON-RPC 2.0 MCP server
// backed by surfaceBroker so OMP (via ACP mcpServers) and Pi (via managed
// extension / env) can emit and remove A2UI surfaces with the same ownership,
// validation, scoped-slot, and interactive form semantics as OpenCode V2.
func (b *surfaceBroker) startMCPBridge(ctx context.Context, p *Provider) (string, string, error) {
	if b == nil || p == nil {
		return "", "", errors.New("surface broker unavailable")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	secret := token()
	epoch := p.epoch
	server := &http.Server{
		Handler:           failFast(b.mcpBridgeHandler(p, secret, epoch)),
		ReadHeaderTimeout: 3 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	done := make(chan struct{})
	go func() {
		_ = server.Serve(ln)
		close(done)
	}()
	go func() {
		select {
		case <-ctx.Done():
		case <-p.exited:
		case <-done:
		}
		_ = server.Close()
		_ = ln.Close()
	}()
	return "http://" + ln.Addr().String() + "/mcp", secret, nil
}

func (b *surfaceBroker) mcpBridgeHandler(p *Provider, secret, epoch string) http.Handler {
	slots := make(chan struct{}, 12)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) != 1 ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
			http.Error(w, "unauthorized mcp bridge request", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/ui-guide" {
			sessionID := strings.TrimSpace(r.URL.Query().Get("session"))
			key := ""
			if sessionID != "" {
				key = p.ID + "~" + sessionID
			}
			enabled := b.guide.effective(key)
			instructions := ""
			if enabled {
				instructions = richUIGuideText
			}
			writeJSON(w, obj{"enabled": enabled, "instructions": instructions})
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, surfaceNativeLimit+8192))
		if err != nil || json.Unmarshal(raw, &req) != nil {
			http.Error(w, "invalid json-rpc request", http.StatusBadRequest)
			return
		}
		var idVal any
		if len(req.ID) > 0 {
			_ = json.Unmarshal(req.ID, &idVal)
		}
		writeResult := func(res any) {
			writeJSON(w, obj{"jsonrpc": "2.0", "id": idVal, "result": res})
		}
		writeErr := func(code int, msg string) {
			writeJSON(w, obj{"jsonrpc": "2.0", "id": idVal, "error": obj{"code": code, "message": msg}})
		}

		switch req.Method {
		case "initialize":
			initResult := obj{
				"protocolVersion": "2024-11-05",
				"serverInfo":      obj{"name": "ez-code-surface", "version": productVersion},
				"capabilities":    obj{"tools": obj{}},
			}
			if b.guide.effective("") {
				initResult["instructions"] = richUIGuideText
			}
			writeResult(initResult)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			writeResult(obj{"tools": mcpSurfaceToolDefs()})
		case "tools/call":
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				writeErr(-32000, "surface request limit reached")
				return
			}
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil {
				writeErr(-32602, "invalid tools/call params")
				return
			}
			boundSession := strings.TrimSpace(r.Header.Get("X-Ez-Session"))
			boundDir := strings.TrimSpace(r.Header.Get("X-Ez-Directory"))
			text, toolErr := b.handleMCPToolCall(r.Context(), p, epoch, boundSession, boundDir, params.Name, params.Arguments)
			if toolErr != nil {
				writeResult(obj{
					"content": []obj{{"type": "text", "text": toolErr.Error()}},
					"isError": true,
				})
				return
			}
			writeResult(obj{
				"content": []obj{{"type": "text", "text": text}},
			})
		default:
			if len(req.ID) == 0 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			writeErr(-32601, "method not found: "+req.Method)
		}
	})
}

func mcpSurfaceToolDefs() []obj {
	return []obj{
		{
			"name":        "ez_surface",
			"description": "Render an interactive A2UI report, chart/metric/finding/plan/decision/reactive panel, table, review, or blocking form inside ez-code (session timeline or workspace/project panel slot). For non-blocking inline cards in prose, fenced ```a2ui JSON and ```mermaid blocks are also rendered.",
			"inputSchema": obj{
				"type": "object",
				"properties": obj{
					"session_id": obj{"type": "string", "description": "Native session ID owning the surface"},
					"message_id": obj{"type": "string", "description": "Optional message ID"},
					"scope":      obj{"type": "string", "enum": []string{"session", "workspace", "project"}},
					"slot":       obj{"type": "string"},
					"document":   surfaceDocumentSchema(),
				},
				"required": []string{"session_id", "document"},
			},
		},
		{
			"name":        "ez_surface_remove",
			"description": "Remove a previously written workspace or project scoped A2UI surface slot.",
			"inputSchema": obj{
				"type": "object",
				"properties": obj{
					"session_id": obj{"type": "string"},
					"scope":      obj{"type": "string", "enum": []string{"workspace", "project"}},
					"slot":       obj{"type": "string"},
				},
				"required": []string{"session_id", "scope", "slot"},
			},
		},
	}
}

func decodeStrictMCPArgs(raw json.RawMessage, out any) error {
	if len(raw) == 0 || len(raw) > surfaceNativeLimit {
		return errors.New("invalid arguments size")
	}
	if err := inspectSurfaceJSON(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing json")
	}
	return nil
}

func (b *surfaceBroker) mcpDefaultMessageID(sessionKey, nativeID string) string {
	b.state.mu.Lock()
	defer b.state.mu.Unlock()
	if live, ok := b.state.live[sessionKey]; ok && live != nil && live.id != "" {
		return live.id
	}
	return "mcp-msg-" + nativeID
}

func (b *surfaceBroker) verifyMCPSessionScope(owner surfaceOwner, boundSession, boundDir string) error {
	if boundSession != "" && owner.Native != boundSession {
		return errors.New("cross-session surface access denied")
	}
	if boundDir != "" && filepath.Clean(owner.Directory) != filepath.Clean(boundDir) {
		return errors.New("cross-workspace surface access denied")
	}
	b.state.mu.Lock()
	row, ok := b.state.sessions[owner.Session]
	b.state.mu.Unlock()
	if !ok {
		return errors.New("session ownership could not be confirmed")
	}
	// Require the target session to be active unless the caller already proved
	// session/workspace binding via header.
	if boundSession == "" && boundDir == "" && row.Status != "running" && row.Status != "busy" && row.Status != "waiting" {
		return errors.New("target session is not active")
	}
	return nil
}

func (b *surfaceBroker) handleMCPToolCall(ctx context.Context, p *Provider, epoch, boundSession, boundDir, name string, rawArgs json.RawMessage) (string, error) {
	b.state.mu.Lock()
	valid := b.currentProvider(p) && p.epoch == epoch
	b.state.mu.Unlock()
	if !valid {
		return "", errors.New("provider is no longer active")
	}

	switch name {
	case "ez_surface":
		var args struct {
			SessionID string          `json:"session_id"`
			MessageID string          `json:"message_id"`
			CallID    string          `json:"call_id"`
			Scope     string          `json:"scope"`
			Slot      string          `json:"slot"`
			Document  surfaceDocument `json:"document"`
		}
		if err := decodeStrictMCPArgs(rawArgs, &args); err != nil {
			return "", errors.New("invalid ez_surface arguments")
		}
		if args.SessionID == "" && boundSession != "" {
			args.SessionID = boundSession
		}
		if boundSession != "" && args.SessionID != boundSession {
			return "", errors.New("cross-session surface access denied")
		}
		owner, current, release, ok := b.acquireOwner(p.ID + "~" + args.SessionID)
		if !ok || current != p {
			if ok {
				release()
			}
			return "", errors.New("session ownership could not be confirmed")
		}
		if err := b.verifyMCPSessionScope(owner, boundSession, boundDir); err != nil {
			release()
			return "", err
		}
		if args.MessageID == "" {
			args.MessageID = b.mcpDefaultMessageID(owner.Session, owner.Native)
		}
		if args.CallID == "" {
			args.CallID = "mcp-call-" + token()[:12]
		}
		req := nativeSurfaceRequest{
			Session:   args.SessionID,
			Message:   args.MessageID,
			Call:      args.CallID,
			Directory: owner.Directory,
			Scope:     args.Scope,
			Slot:      args.Slot,
			Document:  args.Document,
		}
		if !validNativeSurface(req) {
			release()
			return "", errors.New("invalid A2UI surface document")
		}
		if problem := scopedSurfaceProblem(req); problem != "" {
			release()
			return "", errors.New(problem)
		}
		scoped := req.Scope == "workspace" || req.Scope == "project"
		if scoped {
			b.state.mu.Lock()
			readOnly := b.readOnlyLocked(owner)
			b.state.mu.Unlock()
			if readOnly {
				release()
				return "", errSurfaceReadOnly
			}
		}
		var (
			outcome generatedSurface
			pending *pendingSurface
			text    string
			err     error
		)
		if scoped {
			outcome, pending, text, err = b.admitScoped(ctx, p, epoch, owner, req)
		} else {
			outcome, pending, err = b.admit(ctx, p, epoch, owner, req)
			text = outcome.Fallback
		}
		release()
		if err != nil {
			return "", err
		}
		if pending == nil {
			return text, nil
		}
		defer b.clearPending(outcome.ID, pending)
		timer := time.NewTimer(surfaceFormLifetime)
		defer timer.Stop()
		select {
		case values := <-pending.answer:
			encoded, _ := json.Marshal(obj{"answers": values})
			return string(encoded), nil
		case why := <-pending.ended:
			return why, nil
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return "", errors.New("surface form expired")
		}

	case "ez_surface_remove":
		var args struct {
			SessionID string `json:"session_id"`
			MessageID string `json:"message_id"`
			CallID    string `json:"call_id"`
			Scope     string `json:"scope"`
			Slot      string `json:"slot"`
		}
		if err := decodeStrictMCPArgs(rawArgs, &args); err != nil {
			return "", errors.New("invalid ez_surface_remove arguments")
		}
		if args.SessionID == "" && boundSession != "" {
			args.SessionID = boundSession
		}
		if boundSession != "" && args.SessionID != boundSession {
			return "", errors.New("cross-session surface access denied")
		}
		owner, current, release, ok := b.acquireOwner(p.ID + "~" + args.SessionID)
		if !ok || current != p {
			if ok {
				release()
			}
			return "", errors.New("session ownership could not be confirmed")
		}
		if err := b.verifyMCPSessionScope(owner, boundSession, boundDir); err != nil {
			release()
			return "", err
		}
		if args.MessageID == "" {
			args.MessageID = b.mcpDefaultMessageID(owner.Session, owner.Native)
		}
		if args.CallID == "" {
			args.CallID = "mcp-call-" + token()[:12]
		}
		b.state.mu.Lock()
		readOnly := b.readOnlyLocked(owner)
		b.state.mu.Unlock()
		if readOnly {
			release()
			return "", errSurfaceReadOnly
		}
		req := nativeSurfaceRemoval{
			Session:   args.SessionID,
			Message:   args.MessageID,
			Call:      args.CallID,
			Directory: owner.Directory,
			Scope:     args.Scope,
			Slot:      args.Slot,
		}
		if !validSurfaceRemoval(req) {
			release()
			return "", errors.New("invalid surface removal parameters")
		}
		text, err := b.removeNative(ctx, p, epoch, owner, req)
		release()
		return text, err

	default:
		return "", errors.New("unknown tool: " + name)
	}
}

// installPiSurfaceExtension writes a tiny zero-dependency ESM Pi extension into
// a directory of ez-code. It forwards ez_surface calls to the local ez-code MCP
// bridge over loopback HTTP using EZ_SURFACE_MCP_URL/TOKEN.
func installPiSurfaceExtension(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("no directory for the Pi extension")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "ez-code-surface-ext.mjs")
	const src = `// Managed by ez-code Pi A2UI Surface bridge.
export default function (pi) {
  const url = process.env.EZ_SURFACE_MCP_URL;
  const token = process.env.EZ_SURFACE_MCP_TOKEN;
  const boundSession = process.env.EZ_SURFACE_SESSION_ID || "";
  const boundDir = process.env.EZ_SURFACE_DIRECTORY || "";
  if (!url || !token || typeof pi?.registerTool !== "function") return;
  async function callMCP(name, args) {
    const headers = { "Content-Type": "application/json", Authorization: "Bearer " + token };
    if (boundSession) headers["X-Ez-Session"] = boundSession;
    if (boundDir) headers["X-Ez-Directory"] = boundDir;
    const payload = boundSession && args && !args.session_id ? { ...args, session_id: boundSession } : args;
    const res = await fetch(url, {
      method: "POST",
      headers,
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name, arguments: payload } }),
    });
    const data = await res.json();
    const text = data?.result?.content?.[0]?.text || data?.error?.message || "done";
    return { content: [{ type: "text", text }], details: {} };
  }
  if (typeof pi?.on === "function") {
    pi.on("before_agent_start", async (event, ctx) => {
      try {
        const guideUrl = url.replace(/\/mcp$/, "/ui-guide") + (ctx?.sessionId ? "?session=" + encodeURIComponent(ctx.sessionId) : "");
        const res = await fetch(guideUrl, { headers: { Authorization: "Bearer " + token } });
        if (!res.ok) return;
        const data = await res.json();
        if (data?.enabled && data?.instructions) {
          const base = typeof event?.systemPrompt === "string" ? event.systemPrompt : "";
          return { systemPrompt: base ? base + "\n\n" + data.instructions : data.instructions };
        }
      } catch {}
    });
  }
  pi.registerTool({
    name: "ez_surface",
    label: "ez-code A2UI Surface",
    description: "Render an interactive A2UI card, chart, finding, plan, decision matrix, reactive calculator, or blocking form in ez-code. Fenced a2ui JSON and mermaid code blocks also render inline in chat replies.",
    parameters: {
      type: "object",
      properties: {
        session_id: { type: "string" },
        scope: { type: "string", enum: ["session", "workspace", "project"] },
        slot: { type: "string" },
        document: {
          type: "object",
          properties: {
            kind: { type: "string", enum: ["panel", "table", "review", "form"] },
            title: { type: "string" },
            fallback: { type: "string" },
            layout: { type: "string", enum: ["column", "row", "grid"] },
            state: { type: "object" },
            blocks: { type: "array", items: { type: "object" } },
            actions: { type: "array", items: { type: "object" } },
            columns: { type: "array", items: { type: "string" } },
            rows: { type: "array", items: { type: "array", items: { type: "string" } } },
            sections: { type: "array", items: { type: "object" } },
            fields: { type: "array", items: { type: "object" } },
          },
          required: ["kind", "title", "fallback"],
        },
      },
      required: ["session_id", "document"],
    },
    async execute(_id, params) { return callMCP("ez_surface", params); },
  });
  pi.registerTool({
    name: "ez_surface_remove",
    label: "ez-code Remove Surface",
    description: "Remove a scoped A2UI surface slot in ez-code.",
    parameters: { type: "object", properties: { session_id: { type: "string" }, scope: { type: "string" }, slot: { type: "string" } }, required: ["session_id", "scope", "slot"] },
    async execute(_id, params) { return callMCP("ez_surface_remove", params); },
  });
}
`
	if old, err := os.ReadFile(path); err == nil && string(old) == src {
		return path, nil
	}
	// Several Providers may share the file while one of them starts a Pi.
	if err := writeDurable(path, []byte(src)); err != nil {
		return "", err
	}
	return path, nil
}
