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

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// startMCPBridge exposes an ephemeral loopback MCP server (Streamable HTTP)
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
	// The SDK refuses a foreign Host itself but leaves Origin to its caller.
	protocol := http.NewCrossOriginProtection().Handler(b.mcpProtocolHandler(p, epoch))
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
		// No Accept header means that any type will do (RFC 9110), but the
		// SDK takes it for a client that cannot read the answer.
		if len(r.Header.Values("Accept")) == 0 {
			r.Header.Set("Accept", "*/*")
		}
		protocol.ServeHTTP(w, r)
	})
}

// mcpProtocolHandler speaks MCP through the official SDK, without sessions:
// every request gets its own server, which knows the request it is for.
func (b *surfaceBroker) mcpProtocolHandler(p *Provider, epoch string) http.Handler {
	tools := mcpSurfaceToolDefs()
	slots := make(chan struct{}, 12)
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		options := &mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}}
		if b.guide.effective("") {
			options.Instructions = richUIGuideText
		}
		server := mcp.NewServer(&mcp.Implementation{Name: "ez-code-surface", Version: productVersion}, options)
		bind := mcpBinding{
			provider:  p,
			epoch:     epoch,
			session:   strings.TrimSpace(r.Header.Get("X-Ez-Session")),
			directory: strings.TrimSpace(r.Header.Get("X-Ez-Directory")),
		}
		for _, tool := range tools {
			server.AddTool(&tool.Tool, func(ctx context.Context, call *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				// The SDK runs tools on goroutines of its own, out of
				// failFast's sight.
				defer endOnPanic("mcp tool " + tool.Name)
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				default:
					return nil, &jsonrpc.Error{Code: -32000, Message: "surface request limit reached"}
				}
				// Before protocol 2026-07-28 the SDK lets a tool run on when its
				// client goes away. A form nobody can answer to must end.
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				defer context.AfterFunc(r.Context(), cancel)()
				result := &mcp.CallToolResult{}
				text, err := b.callMCPTool(ctx, tool, bind, call.Params.Arguments)
				if err != nil {
					text, result.IsError = err.Error(), true
				}
				result.Content = []mcp.Content{&mcp.TextContent{Text: text}}
				return result, nil
			})
		}
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: surfaceNativeLimit + 8192})
}

// mcpBinding says for whom a tool call came in: the Provider the bridge
// belongs to, and the session and directory its CLI was started for when the
// connection names them. A tool that acts on a session takes it from
// mcpOwner, which refuses arguments that leave this binding.
type mcpBinding struct {
	provider           *Provider
	epoch              string
	session, directory string
}

// bridgeTool is a tool as clients see it and what runs when they call it. An
// error of run is the tool's own answer to the model, not a protocol error.
type bridgeTool struct {
	mcp.Tool
	run func(b *surfaceBroker, ctx context.Context, bind mcpBinding, args json.RawMessage) (string, error)
}

func mcpSurfaceToolDefs() []bridgeTool {
	return []bridgeTool{
		{mcp.Tool{
			Name:        "ez_surface",
			Description: "Render an interactive A2UI report, chart/metric/finding/plan/decision/reactive panel, table, review, or blocking form inside ez-code (session timeline or workspace/project panel slot). For non-blocking inline cards in prose, fenced ```a2ui JSON and ```mermaid blocks are also rendered.",
			InputSchema: obj{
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
		}, (*surfaceBroker).runSurfaceTool},
		{mcp.Tool{
			Name:        "ez_surface_remove",
			Description: "Remove a previously written workspace or project scoped A2UI surface slot.",
			InputSchema: obj{
				"type": "object",
				"properties": obj{
					"session_id": obj{"type": "string"},
					"scope":      obj{"type": "string", "enum": []string{"workspace", "project"}},
					"slot":       obj{"type": "string"},
				},
				"required": []string{"session_id", "scope", "slot"},
			},
		}, (*surfaceBroker).runSurfaceRemoveTool},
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

func (b *surfaceBroker) callMCPTool(ctx context.Context, tool bridgeTool, bind mcpBinding, args json.RawMessage) (string, error) {
	b.state.mu.Lock()
	valid := b.currentProvider(bind.provider) && bind.provider.epoch == bind.epoch
	b.state.mu.Unlock()
	if !valid {
		return "", errors.New("provider is no longer active")
	}
	return tool.run(b, ctx, bind, args)
}

// mcpOwner finds the session a call names, or the one it is bound to, and
// holds its project until release.
func (b *surfaceBroker) mcpOwner(bind mcpBinding, sessionID string) (owner surfaceOwner, release func(), err error) {
	if sessionID == "" {
		sessionID = bind.session
	}
	if bind.session != "" && sessionID != bind.session {
		return surfaceOwner{}, nil, errors.New("cross-session surface access denied")
	}
	owner, current, release, ok := b.acquireOwner(bind.provider.ID + "~" + sessionID)
	if !ok || current != bind.provider {
		if ok {
			release()
		}
		return surfaceOwner{}, nil, errors.New("session ownership could not be confirmed")
	}
	if err := b.verifyMCPSessionScope(owner, bind.session, bind.directory); err != nil {
		release()
		return surfaceOwner{}, nil, err
	}
	return owner, release, nil
}

func (b *surfaceBroker) runSurfaceTool(ctx context.Context, bind mcpBinding, rawArgs json.RawMessage) (string, error) {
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
	owner, release, err := b.mcpOwner(bind, args.SessionID)
	if err != nil {
		return "", err
	}
	if args.MessageID == "" {
		args.MessageID = b.mcpDefaultMessageID(owner.Session, owner.Native)
	}
	if args.CallID == "" {
		args.CallID = "mcp-call-" + token()[:12]
	}
	req := nativeSurfaceRequest{
		Session:   owner.Native,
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
	)
	if scoped {
		outcome, pending, text, err = b.admitScoped(ctx, bind.provider, bind.epoch, owner, req)
	} else {
		outcome, pending, err = b.admit(ctx, bind.provider, bind.epoch, owner, req)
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
}

func (b *surfaceBroker) runSurfaceRemoveTool(ctx context.Context, bind mcpBinding, rawArgs json.RawMessage) (string, error) {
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
	owner, release, err := b.mcpOwner(bind, args.SessionID)
	if err != nil {
		return "", err
	}
	defer release()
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
		return "", errSurfaceReadOnly
	}
	req := nativeSurfaceRemoval{
		Session:   owner.Native,
		Message:   args.MessageID,
		Call:      args.CallID,
		Directory: owner.Directory,
		Scope:     args.Scope,
		Slot:      args.Slot,
	}
	if !validSurfaceRemoval(req) {
		return "", errors.New("invalid surface removal parameters")
	}
	return b.removeNative(ctx, bind.provider, bind.epoch, owner, req)
}

// installPiSurfaceExtension writes a tiny zero-dependency ESM Pi extension into
// a directory of ez-code. It forwards ez_surface calls to the local ez-code MCP
// bridge over loopback HTTP using EZ_SURFACE_MCP_URL/TOKEN, and gives Pi the
// to-do list it has none of: the progress is read from the call itself.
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
    const headers = {
      "Content-Type": "application/json",
      Accept: "application/json, text/event-stream",
      "MCP-Protocol-Version": "2025-11-25",
      Authorization: "Bearer " + token,
    };
    if (boundSession) headers["X-Ez-Session"] = boundSession;
    if (boundDir) headers["X-Ez-Directory"] = boundDir;
    const payload = boundSession && args && !args.session_id ? { ...args, session_id: boundSession } : args;
    const res = await fetch(url, {
      method: "POST",
      headers,
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name, arguments: payload } }),
    });
    const raw = await res.text();
    let data;
    try {
      data = JSON.parse(raw);
    } catch {
      throw new Error(raw.trim() || "ez-code answered HTTP " + res.status);
    }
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
  pi.registerTool({
    name: "ez_plan",
    label: "ez-code Plan",
    description: "Write down the steps of the task and how far each one is. The user follows this list in ez-code while you work. Send the whole list every time, with at most one step in_progress.",
    promptSnippet: "Keep the list of steps the user follows while you work",
    promptGuidelines: ["Use ez_plan before you begin a task of three or more steps, and again each time one of its steps starts or ends."],
    parameters: {
      type: "object",
      properties: {
        todos: {
          type: "array",
          minItems: 1,
          maxItems: 100,
          items: {
            type: "object",
            properties: {
              content: { type: "string", description: "The step in a few words, in the language of the user" },
              status: { type: "string", enum: ["pending", "in_progress", "completed", "cancelled"] },
            },
            required: ["content", "status"],
          },
        },
      },
      required: ["todos"],
    },
    async execute(_id, params) {
      const left = params.todos.filter((todo) => todo.status === "pending" || todo.status === "in_progress").length;
      const text = left ? left + " of " + params.todos.length + " steps left." : "All steps are done.";
      return { content: [{ type: "text", text }], details: {} };
    },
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
