import { useCallback, useEffect, useRef, useState } from "react";
import { PanelBottom, PanelRight, Plus, Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Button } from "../../ui/primitives";

interface TerminalRecord {
  id: string;
  workspace: string;
  status: string;
  exitCode?: number;
  created?: number;
}

export function TerminalPanel({ workspaceId, dockedBottom }: { workspaceId: string; dockedBottom?: boolean }) {
  const toggleTerminalDockedBottom = useUI((s) => s.toggleTerminalDockedBottom);
  const theme = useUI((s) => s.theme);
  const reducedMotion = useUI((s) => s.reducedMotion);

  const [terminals, setTerminals] = useState<TerminalRecord[]>([]);
  const [epoch, setEpoch] = useState("");
  const [activeId, setActiveId] = useState("");
  const [creating, setCreating] = useState(false);

  const hostRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<{ options: { cursorBlink?: boolean; theme?: Record<string, string> }; focus?: () => void } | null>(null);
  const sendInputRef = useRef<((data: string) => void) | null>(null);
  const reducedMotionRef = useRef(reducedMotion);
  reducedMotionRef.current = reducedMotion;

  const loadList = useCallback(async () => {
    if (!workspaceId) return;
    try {
      const res = await api<{ epoch?: string; terminals?: TerminalRecord[]; items?: TerminalRecord[] }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/terminals`,
      );
      if (res.epoch) setEpoch(res.epoch);
      const list = res.terminals ?? res.items ?? [];
      setTerminals(list);
      setActiveId((prev) => (list.some((t) => t.id === prev) ? prev : list[0]?.id ?? ""));
    } catch {
      setTerminals([]);
    }
  }, [workspaceId]);

  useEffect(() => {
    setActiveId("");
    void loadList();
  }, [loadList]);

  async function createTerminal() {
    if (!workspaceId || creating) return;
    setCreating(true);
    try {
      const res = await api<TerminalRecord>(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals`, {
        method: "POST",
        body: { cols: 100, rows: 28 },
      });
      await loadList();
      if (res?.id) setActiveId(res.id);
    } catch (err) {
      toast("터미널 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setCreating(false);
    }
  }

  async function closeTerminal(id: string) {
    try {
      const q = epoch ? `?epoch=${encodeURIComponent(epoch)}` : "";
      await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(id)}${q}`, {
        method: "DELETE",
      });
      await loadList();
    } catch (err) {
      toast("터미널 종료 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  // Mount lazy xterm.js with WebSocket (falling back to SSE + POST if WS unavailable)
  useEffect(() => {
    if (!activeId || !workspaceId || !hostRef.current) return;
    let disposed = false;
    const container = hostRef.current;
    container.innerHTML = "";

    let ws: WebSocket | null = null;
    let es: EventSource | null = null;
    let observer: ResizeObserver | null = null;
    let cleanupTerm: (() => void) | null = null;

    async function mount() {
      const [{ Terminal }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
        import("@xterm/xterm/css/xterm.css"),
      ]);
      if (disposed) return;

      const resolveLight = (t: string) =>
        t === "light" || (t === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);
      const isLight = resolveLight(theme);
      const makeXtermTheme = (light: boolean) =>
        light
          ? {
              background: "#f7f8fa",
              foreground: "#1b2130",
              cursor: "#2c5be0",
              selectionBackground: "rgba(44,91,224,0.2)",
              black: "#1b2130",
              red: "#c42b47",
              green: "#1d7a42",
              yellow: "#996100",
              blue: "#2c5be0",
              magenta: "#6e42c1",
              cyan: "#0b7285",
              white: "#646e82",
            }
          : {
              background: "#0c0e14",
              foreground: "#e2e7f0",
              cursor: "#6c8eef",
              selectionBackground: "rgba(108,142,239,0.28)",
            };

      const term = new Terminal({
        fontFamily: 'var(--font-mono), "JetBrains Mono Variable", ui-monospace, monospace',
        fontSize: 12.5,
        scrollback: 5000,
        cursorBlink: !reducedMotionRef.current,
        theme: makeXtermTheme(isLight),
      });
      termRef.current = term as unknown as typeof termRef.current;
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(container);
      fit.fit();

      const epochQuery = epoch ? `?epoch=${encodeURIComponent(epoch)}` : "";
      const wsProto = window.location.protocol === "https:" ? "wss:" : "ws:";
      const wsUrl = `${wsProto}//${window.location.host}/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(activeId)}/ws${epochQuery}`;

      const fallbackToSSE = () => {
        if (disposed) return;
        es = new EventSource(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(activeId)}/events${epochQuery}`);
        es.addEventListener("output", (ev) => {
          try {
            const payload = JSON.parse((ev as MessageEvent).data) as { data?: string };
            if (payload.data) {
              const bytes = Uint8Array.from(atob(payload.data), (c) => c.charCodeAt(0));
              term.write(bytes);
            }
          } catch { /* ignore */ }
        });
      };

      let wsConnected = false;
      try {
        ws = new WebSocket(wsUrl);
        ws.binaryType = "arraybuffer";
        ws.onopen = () => {
          wsConnected = true;
          ws?.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
        };
        ws.onmessage = (ev) => {
          if (ev.data instanceof ArrayBuffer) {
            term.write(new Uint8Array(ev.data));
          } else if (typeof ev.data === "string") {
            term.write(ev.data);
          }
        };
        ws.onerror = () => {
          if (!wsConnected) {
            ws?.close();
            ws = null;
            fallbackToSSE();
          }
        };
      } catch {
        fallbackToSSE();
      }

      const sendInput = (data: string) => {
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(new TextEncoder().encode(data));
          return;
        }
        const bytes = new TextEncoder().encode(data);
        let bin = "";
        for (const b of bytes) bin += String.fromCharCode(b);
        void api(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(activeId)}/input`, {
          method: "POST",
          body: { epoch, data: btoa(bin) },
        }).catch(() => {});
      };

      sendInputRef.current = sendInput;
      const dataDisp = term.onData(sendInput);
      const resizeDisp = term.onResize(({ cols, rows }) => {
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "resize", cols, rows }));
        } else {
          void api(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(activeId)}/resize`, {
            method: "POST",
            body: { epoch, cols, rows },
          }).catch(() => {});
        }
      });

      observer = new ResizeObserver(() => {
        try { fit.fit(); } catch { /* ignore */ }
      });
      observer.observe(container);

      cleanupTerm = () => {
        sendInputRef.current = null;
        termRef.current = null;
        dataDisp.dispose();
        resizeDisp.dispose();
        term.dispose();
      };
    }

    void mount();
    return () => {
      disposed = true;
      observer?.disconnect();
      ws?.close();
      es?.close();
      cleanupTerm?.();
    };
  }, [activeId, workspaceId, epoch]);

  // Update xterm options in-place without tearing down WebSocket or losing scrollback!
  useEffect(() => {
    const term = termRef.current;
    if (!term) return;
    const isLight =
      theme === "light" ||
      (theme === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);
    term.options.cursorBlink = !reducedMotion;
    term.options.theme = isLight
      ? {
          background: "#f7f8fa",
          foreground: "#1b2130",
          cursor: "#2c5be0",
          selectionBackground: "rgba(44,91,224,0.2)",
          black: "#1b2130",
          red: "#c42b47",
          green: "#1d7a42",
          yellow: "#996100",
          blue: "#2c5be0",
          magenta: "#6e42c1",
          cyan: "#0b7285",
          white: "#646e82",
        }
      : {
          background: "#0c0e14",
          foreground: "#e2e7f0",
          cursor: "#6c8eef",
          selectionBackground: "rgba(108,142,239,0.28)",
        };
  }, [theme, reducedMotion]);

  return (
    <div className="flex flex-col h-full min-h-0 bg-term">
      {/* Terminal Tab Strip */}
      <div className="h-9 px-2 bg-panel border-b border-border flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-1 overflow-x-auto min-w-0">
          {terminals.map((t, idx) => (
            <div
              key={t.id}
              className={cn(
                "inline-flex items-center gap-1.5 h-6.5 pl-2 pr-1 rounded border text-[11.5px] shrink-0",
                activeId === t.id
                  ? "bg-panel2 border-accent/45 text-text font-medium"
                  : "bg-transparent border-transparent text-dim hover:bg-panel2/60",
              )}
            >
              <button type="button" onClick={() => setActiveId(t.id)} className="cursor-pointer">
                터미널 {idx + 1}
              </button>
              <button
                type="button"
                aria-label={`터미널 ${idx + 1} 종료`}
                onClick={() => void closeTerminal(t.id)}
                className="text-faint hover:text-danger cursor-pointer p-0.5"
              >
                <Trash2 size={11} />
              </button>
            </div>
          ))}
          <Button size="xs" variant="ghost" onClick={() => void createTerminal()} disabled={creating || !workspaceId}>
            <Plus size={12} /> 새 터미널
          </Button>
        </div>

        <Button
          size="xs"
          variant="ghost"
          className="hidden md:inline-flex shrink-0"
          onClick={toggleTerminalDockedBottom}
          title={dockedBottom ? "우측 사이드바로 이동" : "하단 패널로 도킹"}
        >
          {dockedBottom ? <PanelRight size={13} /> : <PanelBottom size={13} />}
          <span>{dockedBottom ? "우측으로" : "하단 도킹"}</span>
        </Button>
      </div>

      {/* Terminal Viewport */}
      {terminals.length === 0 ? (
        <div className="flex-1 flex flex-col items-center justify-center gap-2.5 text-dim bg-bg p-4">
          <p className="text-[12.5px]">열려 있는 터미널이 없습니다.</p>
          <Button variant="primary" size="sm" onClick={() => void createTerminal()} disabled={creating || !workspaceId}>
            <Plus size={13} /> 새 터미널 열기
          </Button>
        </div>
      ) : (
        <>
          <div ref={hostRef} className="flex-1 min-h-0 p-1.5 overflow-hidden" />
          {/* Mobile Terminal Shortcut Key Bar (Esc, Tab, Ctrl+C, Arrows) */}
          <div className="md:hidden px-2 py-1.5 bg-panel border-t border-border flex items-center gap-1.5 overflow-x-auto shrink-0">
            {[
              { label: "Esc", seq: "\x1b" },
              { label: "Tab", seq: "\t" },
              { label: "Ctrl+C", seq: "\x03" },
              { label: "Ctrl+D", seq: "\x04" },
              { label: "↑", seq: "\x1b[A" },
              { label: "↓", seq: "\x1b[B" },
              { label: "←", seq: "\x1b[D" },
              { label: "→", seq: "\x1b[C" },
            ].map((k) => (
              <button
                key={k.label}
                type="button"
                onClick={() => {
                  sendInputRef.current?.(k.seq);
                  termRef.current?.focus?.();
                }}
                className="px-2.5 h-8 rounded bg-panel2 border border-border text-[11.5px] font-mono text-text active:bg-accent/20 shrink-0 cursor-pointer"
              >
                {k.label}
              </button>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
