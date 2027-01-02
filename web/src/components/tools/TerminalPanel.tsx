import { useCallback, useEffect, useRef, useState } from "react";
import { ChevronsUp, MessageSquareQuote, MoreHorizontal, PanelBottom, PanelRight, Plus, RefreshCw, RotateCcw, X } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { buildTerminalMenu } from "../../lib/menus/terminal-menus";
import { commandRefusal, normalizeCommand } from "../../lib/terminal-command";
import { createTerminalInputQueue, terminalInputCloseMessage, type TerminalInputQueue } from "../../lib/terminal-input";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast, useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../../ui/action-menu";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Button } from "../../ui/primitives";
import { useIsDesktop } from "../../ui/use-is-desktop";
import {
  autoDismissTargets,
  closeNeedsConfirm,
  otherTerminals,
  stillSelected,
  type TerminalBatch,
  closeTerminalDescription,
  canRunInTerminal,
  dismissedTerminals,
  dismissFailureAction,
  initialStreamLink,
  isEnded,
  keepTabsOnListFailure,
  latestRequests,
  removeTerminal,
  replaceTerminals,
  resurfaceFailed,
  shouldRetryAtRoot,
  STREAM_RECHECK_AFTER,
  streamLost,
  streamOpened,
  streamReconnect,
  terminalDotClass,
  terminalPhase,
  terminalStatusLabel,
  type DismissMode,
  type StreamLink,
  type StreamTransport,
  type TerminalRecord,
  type TerminalView,
} from "./terminal-state";
import { ensureTerminalFont, TERMINAL_FONT_SIZE, terminalFontFamily } from "./terminal-font";
import {
  base64Bytes,
  FramedStream,
  olderOutput,
  parseTerminalControl,
  TERMINAL_HISTORY_FEATURE,
  TERMINAL_QUOTE_LINES,
  TERMINAL_QUOTE_BYTES,
  quotePage,
  TERMINAL_SCROLLBACK,
  TERMINAL_SCROLLBACK_CEILING,
  terminalHistoryPath,
  TerminalScreen,
  terminalStreamPath,
  type OlderOutput,
  type ScreenTerminal,
  type TerminalControl,
} from "./terminal-history";
import { useScrollEdges } from "../../lib/use-scroll-edges";
import { dockTerm } from "../../lib/pane-terms";
import { shortcutLabel } from "../../lib/shortcuts";

interface TerminalHandle {
  sendInput: (data: string) => void;
  focus: () => void;
  fit: () => void;
  readRecentOutput: (maxLines?: number) => string;
}

function makeXtermTheme(light: boolean): Record<string, string> {
  return light
    ? {
        background: "#f8f7f4",
        foreground: "#16161a",
        cursor: "#4338ca",
        selectionBackground: "rgba(67,56,202,0.18)",
        black: "#16161a",
        red: "#c81e3a",
        green: "#16794b",
        yellow: "#a15c00",
        blue: "#4338ca",
        magenta: "#6d28d9",
        cyan: "#0e7490",
        white: "#646472",
      }
    : {
        background: "#0c0c0e",
        foreground: "#ececef",
        cursor: "#818cf8",
        selectionBackground: "rgba(129,140,248,0.28)",
      };
}

/** Programs choose colours for a dark ground or for a light one; the terminal moves those that could not be read on this one. */
const leastContrast = (theme: string) => (theme === "high-contrast" ? 7 : 4.5);

function TerminalInstance({
  workspaceId,
  terminalId,
  epoch,
  active,
  theme,
  reducedMotion,
  onRegister,
  onExited,
  onRecheck,
}: {
  workspaceId: string;
  terminalId: string;
  epoch: string;
  active: boolean;
  theme: string;
  reducedMotion: boolean;
  onRegister: (id: string, handle: TerminalHandle | null) => void;
  onExited: (id: string) => void;
  /** The stream keeps failing: the terminal list should be checked (the terminal may be gone). */
  onRecheck: () => void;
}) {
  const hostRef = useRef<HTMLDivElement>(null);
  // live: output is arriving (or the first attempt is under way). retrying: the
  // stream dropped and the next attempt is scheduled. lost: the attempts ran out.
  const [stream, setStream] = useState<"live" | "retrying" | "lost">("live");
  // What the top of the view offers about older output (framed streams only).
  const [older, setOlder] = useState<OlderOutput>("none");
  const loadOlderRef = useRef<(() => void) | null>(null);
  const frameRef = useRef<HTMLDivElement>(null);
  const reconnectRef = useRef<(() => void) | null>(null);
  const termRef = useRef<{
    options: { cursorBlink?: boolean; theme?: Record<string, string>; minimumContrastRatio?: number };
    focus?: () => void;
    buffer?: { active: { length: number; getLine: (i: number) => { translateToString: (trim?: boolean) => string } | undefined } };
  } | null>(null);
  const fitRef = useRef<(() => void) | null>(null);
  const reducedMotionRef = useRef(reducedMotion);
  reducedMotionRef.current = reducedMotion;
  const themeRef = useRef(theme);
  themeRef.current = theme;

  useEffect(() => {
    if (!terminalId || !workspaceId || !hostRef.current) return;
    let disposed = false;
    const container = hostRef.current;
    container.innerHTML = "";

    let ws: WebSocket | null = null;
    let es: EventSource | null = null;
    let observer: ResizeObserver | null = null;
    let cleanupTerm: (() => void) | null = null;
    let removeFontListener: (() => void) | null = null;
    let reconnectTimer: number | null = null;
    let inputQueue: TerminalInputQueue | null = null;
    // Absolute offset in the terminal's output of the last byte written to xterm.
    let byteOffset = 0;
    // The WebSocket does not say where its replay starts: a terminal that has
    // written more than the Daemon retains (256 KiB) starts later than 0, and
    // an offset counted from there is too small. Resuming from it would put
    // the retained output on screen a second time, so a stream that follows a
    // WebSocket starts from the retained output and redraws the screen.
    let counted = false;
    let redraw = false;
    let legacyRedraws = 0;
    // A Daemon with TERMINAL_HISTORY_FEATURE says where each stream starts
    // (see terminal-history.ts): the client then resumes without redrawing,
    // and pages older output in. Decided at each connection; once a Daemon
    // ignores frames=1 (an older one), the streams stay unframed.
    const framedStream = new FramedStream();
    let legacyOnly = false;
    // Unframed output is on the screen: a framed stream that follows clears it.
    let unframedShown = false;
    let stopWaiting: (() => void) | null = null;
    let link: StreamLink = initialStreamLink;
    // The attempt whose events count. A socket or EventSource of an earlier
    // attempt can still fire (error, then close): those are ignored, so a
    // loss is counted once and never two streams write to the terminal.
    let generation = 0;
    setStream("live");

    async function mount() {
      const [{ Terminal }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
        import("@xterm/xterm/css/xterm.css"),
      ]);
      const family = terminalFontFamily();
      await ensureTerminalFont(family);
      if (disposed) return;

      const resolveLight = (t: string) =>
        t === "light" || (t === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);

      const term = new Terminal({
        fontFamily: family,
        fontSize: TERMINAL_FONT_SIZE,
        scrollback: reducedMotionRef.current ? 1500 : TERMINAL_SCROLLBACK,
        cursorBlink: !reducedMotionRef.current,
        theme: makeXtermTheme(resolveLight(themeRef.current)),
        minimumContrastRatio: leastContrast(themeRef.current),
      });
      termRef.current = term as unknown as typeof termRef.current;
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(container);
      try { fit.fit(); } catch { /* hidden initially */ }
      fitRef.current = () => {
        try { fit.fit(); } catch { /* ignore */ }
      };

      // A face that finishes loading after the cell was measured (only the
      // terminal's monospace font — ignore the 92 Pretendard UI subsets so
      // normal chat text loading never triggers 92 xterm reflows).
      let alternate = false;
      const remeasure = () => {
        if (disposed) return;
        alternate = !alternate;
        term.options.fontFamily = alternate ? `${family}, monospace` : family;
        try { fit.fit(); } catch { /* hidden */ }
      };
      const onFontLoadingDone = (ev: Event) => {
        const faces = (ev as FontFaceSetLoadEvent).fontfaces;
        if (faces && faces.length > 0 && !faces.some((f) => /jetbrains|mono|d2coding/i.test(f.family))) {
          return;
        }
        remeasure();
      };
      document.fonts?.addEventListener?.("loadingdone", onFontLoadingDone);
      removeFontListener = () => document.fonts?.removeEventListener?.("loadingdone", onFontLoadingDone);

      const framedScreen = new TerminalScreen(term as unknown as ScreenTerminal);

      // The numbers tests read (offsets, counts, the first line in view;
      // never terminal text), and what the top of the view offers, at most
      // once a frame.
      let refreshFrame: number | null = null;
      let loading = false;
      let framedNow = false;
      let rebuildMs = 0;
      let offered: OlderOutput = "none";
      const refresh = () => {
        if (refreshFrame !== null || disposed) return;
        refreshFrame = window.requestAnimationFrame(() => {
          refreshFrame = null;
          const frame = frameRef.current;
          if (disposed || !frame) return;
          const buffer = term.buffer.active;
          const copy = framedNow ? framedScreen.copy : null;
          const set = (name: string, value: number | null) => {
            if (value === null) {
              if (frame.hasAttribute(name)) frame.removeAttribute(name);
            } else {
              const next = String(value);
              if (frame.getAttribute(name) !== next) frame.setAttribute(name, next);
            }
          };
          set("data-terminal-start", copy ? copy.start : null);
          set("data-terminal-end", framedNow ? framedStream.offset : byteOffset);
          set("data-terminal-oldest", framedNow ? framedStream.oldest : null);
          set("data-terminal-redraws", framedScreen.redraws + legacyRedraws);
          set("data-terminal-rebuilds", framedScreen.rebuilds);
          // Present once a rebuild has finished, and not while one is under way.
          set("data-terminal-rebuild-ms", framedScreen.rebuilds && !loading ? Math.round(rebuildMs) : null);
          set("data-terminal-lines", buffer.length);
          set("data-terminal-top", buffer.viewportY);
          offered = olderOutput({
            framed: framedNow,
            loading,
            type: buffer.type,
            viewportY: buffer.viewportY,
            length: buffer.length,
            rows: term.rows,
            scrollback: term.options.scrollback ?? TERMINAL_SCROLLBACK,
            copyStart: copy ? copy.start : null,
            oldest: framedStream.oldest,
          });
          setOlder(offered);
        });
      };
      const parsedDisp = term.onWriteParsed(refresh);
      const scrollDisp = term.onScroll(refresh);
      const bufferDisp = term.buffer.onBufferChange(refresh);

      // A connection that finds an older Daemon (output before the replay
      // frame) goes on unframed, as a fresh one: the screen starts over.
      const unframed = () => {
        legacyOnly = true;
        framedNow = false;
        byteOffset = 0;
        term.write(new Uint8Array(0), () => term.reset());
      };
      const applyControl = (control: TerminalControl) => {
        const step = framedStream.control(control);
        if (step) {
          framedScreen.redraw(step.from, step.clear || unframedShown);
          unframedShown = false;
        }
        refresh();
      };

      loadOlderRef.current = () => {
        const copy = framedScreen.copy;
        if (disposed || loading || !framedNow || !copy || framedScreen.rebuilding) return;
        loading = true;
        refresh();
        void (async () => {
          try {
            let page: Uint8Array = new Uint8Array(0);
            let pageStart = copy.start;
            if (copy.start > framedStream.oldest) {
              const res = await api<{ start: number; end: number; oldest: number; data: string }>(
                terminalHistoryPath(workspaceId, terminalId, epoch, copy.start),
              );
              if (disposed) return;
              framedStream.oldest = res.oldest;
              page = base64Bytes(res.data);
              pageStart = res.start;
            }
            rebuildMs = (await framedScreen.rebuild(page, pageStart)).ms;
          } catch (err) {
            if (!disposed) {
              useToasts.getState().push({
                kind: "error",
                title: "이전 출력을 불러오지 못했습니다",
                detail: err instanceof Error ? err.message : undefined,
                key: `terminal-history:${terminalId}`,
              });
            }
          } finally {
            loading = false;
            refresh();
          }
        })();
      };
      // Scrolling up with the wheel at the very top asks for it too.
      const onWheel = (e: WheelEvent) => {
        if (e.deltaY < 0 && offered === "available" && term.buffer.active.viewportY === 0) loadOlderRef.current?.();
      };
      container.addEventListener("wheel", onWheel, { capture: true, passive: true });

      const streamURL = (transport: StreamTransport, framed: boolean, resumeAt: number | null) => {
        // Unframed: resume where the output on screen ends, the WebSocket with
        // `after`, the SSE route with `cursor` (a new EventSource has no
        // Last-Event-ID). Framed: the absolute offset, or a tail.
        const path = terminalStreamPath({ workspaceId, terminalId, epoch, transport, framed, offset: framed ? resumeAt : byteOffset });
        if (transport === "sse") return path;
        return `${window.location.protocol === "https:" ? "wss:" : "ws:"}//${window.location.host}${path}`;
      };

      const closeTransports = () => {
        const sock = ws;
        ws = null;
        if (sock) {
          sock.onopen = sock.onmessage = sock.onerror = sock.onclose = null;
          try { sock.close(); } catch { /* already closed */ }
        }
        es?.close();
        es = null;
      };

      const connect = (transport: StreamTransport) => {
        if (disposed) return;
        closeTransports();
        const attempt = ++generation;
        const current = () => !disposed && attempt === generation;
        link = { ...link, transport };
        let framed = !legacyOnly && useAppStore.getState().features.includes(TERMINAL_HISTORY_FEATURE);
        framedNow = framed;
        const resumeAt = framed ? framedStream.connect() : null;
        if (!framed && counted) {
          counted = false;
          redraw = true;
          byteOffset = 0;
        }
        const opened = () => {
          if (!current()) return;
          link = streamOpened(link);
          // Only now: what is on screen stays readable while the stream is down.
          if (redraw) {
            redraw = false;
            legacyRedraws++;
            term.reset();
            refresh();
          }
          setStream("live");
        };
        // The attempt failed or its stream dropped; whether it ever opened
        // makes no difference to what happens next.
        const failed = () => {
          if (!current()) return;
          generation++;
          closeTransports();
          const step = streamLost(link);
          link = step.link;
          if (step.kind === "give-up" || link.failures === STREAM_RECHECK_AFTER) onRecheck();
          if (step.kind === "give-up") {
            setStream("lost");
            return;
          }
          if (step.delayMs > 0) setStream("retrying");
          reconnectTimer = window.setTimeout(() => {
            reconnectTimer = null;
            connect(step.link.transport);
          }, step.delayMs);
        };
        const exited = () => {
          if (!current()) return;
          generation++;
          closeTransports();
          setStream("live");
          onExited(terminalId);
        };

        if (transport === "sse") {
          let source: EventSource;
          try {
            source = new EventSource(streamURL("sse", framed, resumeAt));
          } catch {
            failed();
            return;
          }
          es = source;
          source.onopen = opened;
          if (framed) {
            for (const name of ["replay", "gap"]) {
              source.addEventListener(name, (ev) => {
                if (!current() || !framed) return;
                const control = parseTerminalControl((ev as MessageEvent).data);
                if (control && (control.type === "replay" || framedStream.open)) applyControl(control);
                else if (!framedStream.open) {
                  // An older Daemon's gap event: it ignored frames=1.
                  framed = false;
                  unframed();
                }
              });
            }
          }
          source.addEventListener("output", (ev) => {
            if (!current()) return;
            try {
              const message = ev as MessageEvent;
              const payload = JSON.parse(message.data) as { data?: string };
              if (payload.data && framed) {
                const bytes = base64Bytes(payload.data);
                if (framedStream.output(bytes.byteLength)) {
                  framedScreen.write(bytes);
                  return;
                }
                framed = false;
                unframed();
              }
              if (payload.data) {
                const bytes = Uint8Array.from(atob(payload.data), (c) => c.charCodeAt(0));
                // The event id is the absolute offset after this chunk.
                const end = Number(message.lastEventId);
                byteOffset = Number.isFinite(end) && end > 0 ? end : byteOffset + bytes.byteLength;
                unframedShown = true;
                term.write(bytes);
              }
            } catch { /* ignore */ }
          });
          source.addEventListener("status", (ev) => {
            if (!current()) return;
            try {
              const payload = JSON.parse((ev as MessageEvent).data) as { status?: string };
              // The server ends the stream after this event.
              if (payload.status === "exited" || payload.status === "failed") exited();
            } catch { /* ignore */ }
          });
          // The browser's own retry is not used: ours resumes from the offset,
          // is bounded and ends in a visible state.
          source.onerror = failed;
          return;
        }

        let sock: WebSocket;
        try {
          sock = new WebSocket(streamURL("ws", framed, resumeAt));
        } catch {
          failed();
          return;
        }
        ws = sock;
        sock.binaryType = "arraybuffer";
        sock.onopen = () => {
          if (!current()) return;
          opened();
          sock.send(JSON.stringify({ type: "resize", cols: term.cols, rows: term.rows }));
        };
        sock.onmessage = (ev) => {
          if (!current()) return;
          if (framed) {
            if (typeof ev.data === "string") {
              const control = parseTerminalControl(ev.data);
              if (control) applyControl(control);
              return;
            }
            if (ev.data instanceof ArrayBuffer) {
              const u8 = new Uint8Array(ev.data);
              if (framedStream.output(u8.byteLength)) {
                framedScreen.write(u8);
                return;
              }
              // Output before the replay frame: an older Daemon ignored frames=1.
              framed = false;
              unframed();
            }
          }
          if (ev.data instanceof ArrayBuffer) {
            const u8 = new Uint8Array(ev.data);
            byteOffset += u8.byteLength;
            counted = true;
            unframedShown = true;
            term.write(u8);
          } else if (typeof ev.data === "string") {
            byteOffset += new TextEncoder().encode(ev.data).byteLength;
            counted = true;
            unframedShown = true;
            term.write(ev.data);
          }
        };
        sock.onerror = () => {
          inputQueue?.lost(sock);
          failed();
        };
        sock.onclose = (ev) => {
          if (ev.code === 1000 && ev.reason === "terminal exited") exited();
          else {
            // The Daemon closes with a reason when it could not take input.
            inputQueue?.lost(sock, terminalInputCloseMessage(ev.code, ev.reason));
            failed();
          }
        };
      };

      reconnectRef.current = () => {
        if (disposed) return;
        if (reconnectTimer !== null) window.clearTimeout(reconnectTimer);
        reconnectTimer = null;
        generation++;
        link = streamReconnect(link);
        setStream("retrying");
        // The terminal may have gone while the stream was down.
        onRecheck();
        connect(link.transport);
      };

      // Whether streams are framed depends on what the Daemon announced, which
      // arrives with the first state: wait for it a little before the first
      // connection, so a page that just loaded does not start unframed.
      if (useAppStore.getState().features.length > 0) connect(link.transport);
      else {
        const begin = () => {
          stopWaiting?.();
          connect(link.transport);
        };
        const unsubscribe = useAppStore.subscribe((state) => {
          if (state.features.length > 0) begin();
        });
        const timer = window.setTimeout(begin, 2000);
        stopWaiting = () => {
          stopWaiting = null;
          unsubscribe();
          window.clearTimeout(timer);
        };
      }

      // One queue for typing, pastes and commands: the Daemon takes 16 KiB a
      // message, so a paste goes in parts, and nothing may overtake them.
      const queue = createTerminalInputQueue({
        route: () => {
          const sock = ws;
          if (sock && sock.readyState === WebSocket.OPEN) return { socket: sock };
          return {
            post: async (chunk) => {
              let bin = "";
              for (const b of chunk) bin += String.fromCharCode(b);
              await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(terminalId)}/input`, {
                method: "POST",
                body: { epoch, data: btoa(bin) },
              });
            },
          };
        },
        onError: (detail) =>
          useToasts.getState().push({ kind: "error", title: "터미널 입력을 전달하지 못했습니다", detail, key: `terminal-input:${terminalId}` }),
      });
      inputQueue = queue;
      const sendInput = (data: string) => queue.write(data);

      const readRecentOutput = (maxLines = 30) => {
        const buf = term.buffer?.active;
        if (!buf) return "";
        const lines: string[] = [];
        for (let i = buf.length - 1; i >= 0 && lines.length < maxLines; i--) {
          const line = buf.getLine(i)?.translateToString(true) ?? "";
          if (line.trim() || lines.length > 0) {
            lines.push(line);
          }
        }
        return lines.reverse().join("\n").trim();
      };

      onRegister(terminalId, {
        sendInput,
        focus: () => term.focus(),
        fit: () => { try { fit.fit(); } catch { /* ignore */ } },
        readRecentOutput,
      });

      const dataDisp = term.onData(sendInput);
      const resizeDisp = term.onResize(({ cols, rows }) => {
        if (ws && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "resize", cols, rows }));
        } else {
          void api(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(terminalId)}/resize`, {
            method: "POST",
            body: { epoch, cols, rows },
          }).catch(() => {});
        }
      });

      // A terminal created while its tab is hidden could not measure a cell (a
      // hidden box has no size): measure again the moment it is shown. Batch
      // resize fits in rAF so panel dragging doesn't refit multiple times/frame.
      let shown = container.offsetWidth > 0 && container.offsetHeight > 0;
      let resizeRaf: number | null = null;
      observer = new ResizeObserver(() => {
        if (resizeRaf !== null) return;
        resizeRaf = window.requestAnimationFrame(() => {
          resizeRaf = null;
          if (disposed) return;
          const visible = container.offsetWidth > 0 && container.offsetHeight > 0;
          if (visible) {
            if (!shown) remeasure();
            else {
              try { fit.fit(); } catch { /* ignore */ }
            }
          }
          shown = visible;
        });
      });
      observer.observe(container);

      cleanupTerm = () => {
        if (resizeRaf !== null) window.cancelAnimationFrame(resizeRaf);
        queue.dispose();
        inputQueue = null;
        onRegister(terminalId, null);
        termRef.current = null;
        fitRef.current = null;
        loadOlderRef.current = null;
        if (refreshFrame !== null) window.cancelAnimationFrame(refreshFrame);
        container.removeEventListener("wheel", onWheel, { capture: true });
        dataDisp.dispose();
        resizeDisp.dispose();
        parsedDisp.dispose();
        scrollDisp.dispose();
        bufferDisp.dispose();
        term.dispose();
      };
    }

    void mount();
    return () => {
      disposed = true;
      stopWaiting?.();
      reconnectRef.current = null;
      if (reconnectTimer !== null) window.clearTimeout(reconnectTimer);
      observer?.disconnect();
      removeFontListener?.();
      ws?.close();
      es?.close();
      cleanupTerm?.();
    };
  }, [terminalId, workspaceId, epoch, onRegister, onExited, onRecheck]);

  // Refit & focus when switching back to this persistent tab
  useEffect(() => {
    if (!active) return;
    const raf = window.requestAnimationFrame(() => {
      fitRef.current?.();
      termRef.current?.focus?.();
    });
    return () => window.cancelAnimationFrame(raf);
  }, [active]);

  // Update xterm options in-place without tearing down WebSocket or losing scrollback!
  useEffect(() => {
    const term = termRef.current;
    if (!term) return;
    const isLight =
      theme === "light" ||
      (theme === "system" && window.matchMedia?.("(prefers-color-scheme: light)")?.matches);
    term.options.cursorBlink = !reducedMotion;
    term.options.theme = makeXtermTheme(isLight);
    term.options.minimumContrastRatio = leastContrast(theme);
  }, [theme, reducedMotion]);

  return (
    <div ref={frameRef} className={cn("relative h-full w-full", !active && "hidden")}>
      <div ref={hostRef} className="h-full w-full p-1.5 overflow-hidden" />
      {older !== "none" && (
        <div className="absolute inset-x-0 top-0 z-10 flex justify-center px-2 pt-1 pointer-events-none">
          {older === "ceiling" ? (
            <span role="status" className="pointer-events-auto rounded border border-border bg-panel px-2 py-1 text-12 text-dim shadow-sm">
              터미널에 표시할 수 있는 {TERMINAL_SCROLLBACK_CEILING.toLocaleString("ko-KR")}줄을 넘어 더 이전 출력은 볼 수 없습니다.
            </span>
          ) : (
            <Button
              size="24"
              variant="secondary"
              className="pointer-events-auto shadow-sm"
              disabled={older === "loading"}
              onClick={() => loadOlderRef.current?.()}
            >
              <ChevronsUp size={12} /> {older === "loading" ? "이전 출력 불러오는 중…" : "이전 출력 불러오기"}
            </Button>
          )}
        </div>
      )}
      {stream !== "live" && (
        <div
          role={stream === "lost" ? "alert" : undefined}
          data-terminal-stream={stream}
          className="absolute inset-x-0 bottom-0 z-10 flex items-center justify-between gap-2 px-2.5 py-1.5 border-t border-border bg-panel text-12"
        >
          {stream === "lost" ? (
            <>
              <span className="min-w-0 text-danger">연결 끊김 · 터미널 출력을 받지 못하고 있습니다.</span>
              <Button size="24" variant="secondary" className="shrink-0" onClick={() => reconnectRef.current?.()}>
                <RefreshCw size={12} /> 다시 연결
              </Button>
            </>
          ) : (
            <span className="min-w-0 text-dim">터미널 연결이 끊겨 다시 연결하는 중…</span>
          )}
        </div>
      )}
    </div>
  );
}

// A queued "실행" command or "terminal here" request that no terminal picked up
// within this time is dropped, so it can never fire in a later, different context.
const REQUEST_TTL_MS = 8000;

// Unmount hidden xterm instances after 5 minutes of inactivity to release canvas
// buffers and up to 25,000 lines of scrollback; re-activating the tab reconnects
// losslessly to the Daemon's 4 MiB ring buffer.
export const TERMINAL_DORMANT_MS = 5 * 60 * 1000;

function terminalDormantDelayMs(): number {
  const custom = typeof window !== "undefined" ? (window as { __ezTerminalDormantMs?: unknown }).__ezTerminalDormantMs : undefined;
  return typeof custom === "number" && Number.isFinite(custom) && custom > 0 ? custom : TERMINAL_DORMANT_MS;
}

// Not "닫기" (the dialog's own X) and not a tab's "터미널 N 닫기".
const CLOSE_CONFIRM_LABEL = "터미널 닫기";

interface TerminalPanelProps {
  workspaceId: string;
  dockedBottom?: boolean;
  /** The focused session when it belongs to this workspace: the only conversation output may be quoted into. */
  quoteSessionKey?: string;
}

export function TerminalPanel(props: TerminalPanelProps) {
  // A create or close can finish after navigation and start another list
  // read. Keep those requests, handles and queued input in their own mount.
  return <WorkspaceTerminals key={props.workspaceId} {...props} />;
}

function WorkspaceTerminals({ workspaceId, dockedBottom, quoteSessionKey }: TerminalPanelProps) {
  const toggleTerminalDockedBottom = useUI((s) => s.toggleTerminalDockedBottom);
  const theme = useUI((s) => s.theme);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const insertQuote = useUI((s) => s.insertQuote);
  const isDesktop = useIsDesktop();
  const pendingTerminalCommand = useUI((s) => s.pendingTerminalCommand);
  const clearTerminalCommand = useUI((s) => s.clearTerminalCommand);
  const pendingTerminalOpen = useUI((s) => s.pendingTerminalOpen);
  const clearTerminalOpen = useUI((s) => s.clearTerminalOpen);

  const [view, setView] = useState<TerminalView>({ terminals: [], activeId: "" });
  const { terminals, activeId } = view;
  const stripRef = useRef<HTMLDivElement>(null);
  const edges = useScrollEdges(stripRef, terminals.length);
  // The tab that was just opened or chosen must be in view, however many sit in the strip.
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      stripRef.current?.querySelector<HTMLElement>(`[data-terminal-id="${CSS.escape(activeId)}"]`)?.scrollIntoView({ block: "nearest", inline: "nearest" });
    });
    return () => cancelAnimationFrame(frame);
  }, [activeId, terminals.length, edges.overflowing]);
  const setActiveId = useCallback((id: string) => setView((prev) => ({ ...prev, activeId: id })), []);
  const [epoch, setEpoch] = useState("");
  const [creating, setCreating] = useState(false);
  const [closeErrors, setCloseErrors] = useState<Record<string, string>>({});
  const [dormantIds, setDormantIds] = useState<Record<string, boolean>>({});

  useEffect(() => {
    const valid = new Set(terminals.map((t) => t.id));
    setDormantIds((prev) => {
      let changed = false;
      const next: Record<string, boolean> = {};
      for (const [id, flag] of Object.entries(prev)) {
        if (!flag || !valid.has(id) || id === activeId) {
          changed = true;
          continue;
        }
        next[id] = true;
      }
      return changed ? next : prev;
    });
    const delay = terminalDormantDelayMs();
    const timers: number[] = [];
    for (const t of terminals) {
      if (t.id === activeId || dormantIds[t.id]) continue;
      timers.push(
        window.setTimeout(() => {
          setDormantIds((prev) => (prev[t.id] ? prev : { ...prev, [t.id]: true }));
        }, delay),
      );
    }
    return () => {
      for (const timer of timers) window.clearTimeout(timer);
    };
  }, [terminals, activeId, dormantIds]);

  const rootRef = useRef<HTMLDivElement>(null);
  const epochRef = useRef("");
  epochRef.current = epoch;
  const handlesRef = useRef(new Map<string, TerminalHandle>());
  // A command waiting for the terminal created for it (and only that one).
  const pendingRunRef = useRef<{ id: string; command: string; at: number } | null>(null);
  const [batch, setBatch] = useState<TerminalBatch | null>(null);
  const checkingBatch = useRef(false);
  const liveTerminals = useRef(terminals);
  liveTerminals.current = terminals;
  const [quotes] = useState(latestRequests);
  useEffect(() => () => { quotes.begin(); }, [quotes, quoteSessionKey, epoch]);

  const registerHandle = useCallback((id: string, handle: TerminalHandle | null) => {
    if (handle) {
      handlesRef.current.set(id, handle);
      const queued = pendingRunRef.current;
      if (queued && queued.id === id) {
        pendingRunRef.current = null;
        if (Date.now() - queued.at < REQUEST_TTL_MS) {
          window.setTimeout(() => {
            handle.sendInput(queued.command.endsWith("\n") ? queued.command : `${queued.command}\n`);
            handle.focus();
          }, 120);
        }
      }
    } else {
      handlesRef.current.delete(id);
    }
  }, []);

  // Shared by every workspace this panel shows, so an older workspace's answer is dropped too.
  const [listRequests] = useState(latestRequests);
  const loadList = useCallback(async () => {
    const request = listRequests.begin();
    if (!workspaceId) return;
    try {
      const res = await api<{ epoch?: string; terminals?: TerminalRecord[]; items?: TerminalRecord[] }>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/terminals`,
      );
      if (!listRequests.isLatest(request)) return;
      if (res.epoch) {
        epochRef.current = res.epoch;
        setEpoch(res.epoch);
      }
      const list = resurfaceFailed(res.terminals ?? res.items ?? []);
      setView((prev) => replaceTerminals(prev, list));
      return { epoch: res.epoch ?? "", list };
    } catch (err) {
      // Nothing answered (Gateway or Daemon down): the shells are most likely
      // still there, so the tabs stay. An answer from the Daemon clears them.
      if (!listRequests.isLatest(request) || keepTabsOnListFailure(err instanceof ApiError ? err.status : 0)) return;
      setView((prev) => replaceTerminals(prev, []));
    }
  }, [workspaceId, listRequests]);

  useEffect(() => {
    setView({ terminals: [], activeId: "" });
    void loadList();
  }, [loadList]);

  const handleExited = useCallback(() => {
    void loadList();
  }, [loadList]);

  // The panel can be mounted twice (sidebar and bottom dock) and hidden with CSS.
  // Refresh when it becomes visible so a close made elsewhere leaves no stale tab.
  useEffect(() => {
    const root = rootRef.current;
    if (!root) return;
    let shown = root.offsetWidth > 0 && root.offsetHeight > 0;
    const observer = new ResizeObserver(() => {
      const now = root.offsetWidth > 0 && root.offsetHeight > 0;
      if (now && !shown) void loadList();
      shown = now;
    });
    observer.observe(root);
    return () => observer.disconnect();
  }, [loadList]);

  // `auto` dismissals (the shell exited with code 0) stay hidden for the page session even
  // if DELETE fails, so a failing Daemon is never hit in a loop. A user's close rolls back
  // and explains the failure.
  const dismissTerminal = useCallback(
    async (id: string, mode: DismissMode = "user") => {
      dismissedTerminals.add(id);
      setView((prev) => removeTerminal(prev, id));
      setCloseErrors((prev) => {
        if (!(id in prev)) return prev;
        const { [id]: _removed, ...rest } = prev;
        return rest;
      });
      const epochQuery = epochRef.current ? `?epoch=${encodeURIComponent(epochRef.current)}` : "";
      try {
        await api(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(id)}${epochQuery}`, {
          method: "DELETE",
        });
      } catch (err) {
        const status = err instanceof ApiError ? err.status : 0;
        const message = err instanceof ApiError ? err.message : undefined;
        const action = dismissFailureAction(mode, status);
        if (action === "keep") return;
        if (action === "refetch") {
          await loadList();
          return;
        }
        dismissedTerminals.delete(id);
        if (mode === "user") {
          setCloseErrors((prev) => ({ ...prev, [id]: message ?? "터미널을 닫지 못했습니다." }));
          toast("터미널 닫기 실패", "error", message);
        }
        await loadList();
      }
    },
    [workspaceId, loadList],
  );

  // Revalidate the selected tabs with the Daemon. New tabs never join the batch.
  async function closeBatch(selection: TerminalBatch) {
    if (checkingBatch.current) return;
    checkingBatch.current = true;
    try {
      const current = await loadList();
      if (!rootRef.current) return;
      if (!current || !stillSelected(selection, current.epoch, current.list) || epochRef.current !== selection.epoch) {
        toast("터미널 목록을 다시 확인해 주세요", "info", "상태가 바뀌었거나 목록을 확인하지 못해 일괄 닫기를 중단했습니다.");
        return;
      }
      for (const t of selection.targets) void dismissTerminal(t.id);
    } finally {
      checkingBatch.current = false;
    }
  }

  function requestCloseOthers(keep: TerminalRecord) {
    const selection = otherTerminals(terminals, keep, epoch);
    if (!selection.targets.length) return;
    if (selection.targets.some(closeNeedsConfirm)) setBatch(selection);
    else void closeBatch(selection);
  }

  // The user's close (X, middle click, menu). A running shell asks first; an
  // ended or failed tab disappears at once.
  // The target outlives the open flag so the text does not blank while closing.
  const [closeTarget, setCloseTarget] = useState<{ id: string; description: string } | null>(null);
  const [closeOpen, setCloseOpen] = useState(false);
  // The question was about a terminal of the workspace shown then. Under
  // another workspace its answer would close nothing and hide the tab.
  useEffect(() => {
    setCloseOpen(false);
    setCloseTarget(null);
  }, [workspaceId]);
  const requestClose = useCallback(
    (id: string) => {
      const index = terminals.findIndex((t) => t.id === id);
      const terminal = terminals[index];
      if (!closeNeedsConfirm(terminal)) {
        void dismissTerminal(id);
        return;
      }
      setCloseTarget({ id, description: closeTerminalDescription(index + 1, terminal.cwd) });
      setCloseOpen(true);
    },
    [terminals, dismissTerminal],
  );
  // The confirmation is one Enter: the focus goes to its confirm button (the
  // dialog itself starts on its header's X).
  useEffect(() => {
    if (!closeOpen) return;
    const frame = requestAnimationFrame(() => {
      const dialogs = document.querySelectorAll<HTMLElement>('[role="dialog"]');
      const buttons = Array.from(dialogs[dialogs.length - 1]?.querySelectorAll<HTMLButtonElement>("button") ?? []);
      buttons.find((b) => b.textContent?.trim() === CLOSE_CONFIRM_LABEL)?.focus();
    });
    return () => cancelAnimationFrame(frame);
  }, [closeOpen]);

  // A shell that ended with exit code 0 (`exit`, Ctrl+D) closes its own tab.
  useEffect(() => {
    for (const id of autoDismissTargets(terminals)) void dismissTerminal(id, "auto");
  }, [terminals, dismissTerminal]);

  // POST of a new terminal. The Gateway requires "terminal-cwd" of its Daemon,
  // so `cwd` is always understood.
  const postTerminal = useCallback(
    (cwd: string) =>
      api<TerminalRecord>(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals`, {
        method: "POST",
        body: { cols: 100, rows: 28, ...(cwd ? { cwd } : {}) },
      }),
    [workspaceId],
  );

  // Starts a new shell, optionally in a workspace-relative folder. The Daemon
  // resolves the folder beneath the workspace; no path is ever typed into a shell.
  const createTerminal = useCallback(
    async (opts: { cwd?: string; command?: string } = {}) => {
      if (!workspaceId) return;
      if (creating) {
        // A request that asked for something specific must not vanish without a word.
        if (opts.cwd || opts.command) toast("터미널을 만드는 중입니다", "info", "요청을 처리하지 못했습니다. 잠시 뒤에 다시 시도하세요.");
        return;
      }
      setCreating(true);
      try {
        const res = await postTerminal(opts.cwd ?? "");
        if (res?.id && opts.command) pendingRunRef.current = { id: res.id, command: opts.command, at: Date.now() };
        await loadList();
        if (res?.id) setActiveId(res.id);
      } catch (err) {
        pendingRunRef.current = null;
        toast("터미널 생성 실패", "error", err instanceof ApiError ? err.message : undefined);
      } finally {
        setCreating(false);
      }
    },
    [workspaceId, creating, loadList, postTerminal, setActiveId],
  );

  // "이 폴더에서 터미널 열기": always a new terminal that starts in the folder.
  useEffect(() => {
    if (!pendingTerminalOpen || pendingTerminalOpen.workspaceId !== workspaceId) return;
    const { cwd, at } = pendingTerminalOpen;
    clearTerminalOpen();
    if (Date.now() - at > REQUEST_TTL_MS) {
      toast("터미널을 열지 못했습니다", "info", "요청이 오래되어 취소되었습니다. 다시 시도하세요.");
      return;
    }
    void createTerminal({ cwd });
  }, [pendingTerminalOpen, workspaceId, clearTerminalOpen, createTerminal]);

  // Execute shell snippet sent from Markdown code fence ("실행" button)
  useEffect(() => {
    if (!pendingTerminalCommand || pendingTerminalCommand.workspaceId !== workspaceId) return;
    const { command: queued, at } = pendingTerminalCommand;
    const cmd = normalizeCommand(queued);
    clearTerminalCommand();
    if (Date.now() - at > REQUEST_TTL_MS) {
      toast("명령을 실행하지 않았습니다", "info", "요청이 오래되어 취소되었습니다. 다시 시도하세요.");
      return;
    }
    const refusal = commandRefusal(cmd);
    if (refusal) {
      toast("터미널에서 실행하지 않았습니다", "error", refusal);
      return;
    }
    // An ended, closing or failed tab cannot take input: run it in a new terminal.
    const usable = canRunInTerminal(terminals, activeId);
    const activeHandle = usable && activeId ? handlesRef.current.get(activeId) : undefined;
    if (activeHandle) {
      activeHandle.sendInput(cmd.endsWith("\n") ? cmd : `${cmd}\n`);
      activeHandle.focus();
    } else {
      void createTerminal({ command: cmd });
    }
  }, [pendingTerminalCommand, workspaceId, activeId, terminals, clearTerminalCommand, createTerminal]);

  const restartTerminal = useCallback(
    async (id: string) => {
      if (!workspaceId || creating) return;
      setCreating(true);
      try {
        // The new shell starts where the ended one did. When that folder is
        // gone the Daemon says so (404 with its own message) and the restart
        // goes on at the workspace root, which the user is told. Any other
        // refusal, including a bare 404 for an unknown workspace, is not retried.
        const cwd = terminals.find((t) => t.id === id)?.cwd ?? "";
        let res: TerminalRecord;
        try {
          res = await postTerminal(cwd);
        } catch (err) {
          if (!shouldRetryAtRoot(cwd, err)) throw err;
          res = await postTerminal("");
          toast("작업 경로 루트에서 다시 시작했습니다", "info", `이전 폴더(${cwd})를 열 수 없어 작업 경로의 최상위에서 시작했습니다.`);
        }
        await dismissTerminal(id, "auto");
        await loadList();
        if (res?.id) setActiveId(res.id);
      } catch (err) {
        toast("터미널 다시 시작 실패", "error", err instanceof ApiError ? err.message : undefined);
      } finally {
        setCreating(false);
      }
    },
    [workspaceId, creating, terminals, postTerminal, dismissTerminal, loadList, setActiveId],
  );

  async function quoteOutputToChat(id = activeId, retry = false) {
    const tab = terminals.find((t) => t.id === id);
    if (!quoteSessionKey || !tab) return;
    const request = quotes.begin();
    const current = () => quotes.isLatest(request) && !!rootRef.current && epochRef.current === epoch &&
      !dismissedTerminals.has(id) && liveTerminals.current.some((t) => t.id === id && t.started === tab.started);
    const key = `terminal-quote:${workspaceId}:${id}`;
    const tell = useToasts.getState().push;
    const handle = handlesRef.current.get(id);
    const fromHistory = retry || dormantIds[id] || !handle;
    let recent = "";
    let range = `화면의 최근 최대 ${TERMINAL_QUOTE_LINES}줄`;
    if (fromHistory) {
      if (!current()) return;
      if (!epoch || !useAppStore.getState().features.includes(TERMINAL_HISTORY_FEATURE)) {
        tell({ key, title: "터미널 화면에서 다시 인용해 주세요", kind: "info", detail: "이 연결에서는 저장된 출력을 조회할 수 없습니다." });
        return;
      }
      range = `보관된 최근 ${TERMINAL_QUOTE_BYTES / 1024} KiB 중 최대 ${TERMINAL_QUOTE_LINES}줄`;
      try {
        const params = new URLSearchParams({ epoch, limit: String(TERMINAL_QUOTE_BYTES) });
        const data = await api<Parameters<typeof quotePage>[0]>(`/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(id)}/history?${params}`);
        if (!current()) return;
        const page = quotePage(data);
        if (!page.text && (page.expired || page.earlier)) {
          tell({ key, title: page.expired ? "이전 출력은 보관 범위를 벗어났습니다" : "최근 기록에 인용할 줄이 없습니다", kind: "info", detail: range });
          return;
        }
        recent = page.text;
        if (page.expired) range += " · 앞부분은 보관 범위를 벗어났습니다.";
      } catch (err) {
        if (!current()) return;
        if (err instanceof ApiError && [404, 409, 410].includes(err.status)) {
          tell({ key, title: "이 터미널의 출력 기록을 더 이상 읽을 수 없습니다", kind: "info", detail: "터미널이 닫혔거나 연결이 바뀌었습니다. 목록을 새로 확인해 주세요." });
          void loadList();
          return;
        }
        tell({
          key, title: "터미널 출력을 불러오지 못했습니다", kind: "error", detail: range,
          action: { label: "다시 읽기", run: () => { if (current()) void quoteOutputToChat(id, true); } },
        });
        return;
      }
    } else {
      recent = handle.readRecentOutput(TERMINAL_QUOTE_LINES);
    }
    if (!current()) return;
    if (!recent) {
      tell({ key, title: "인용할 터미널 출력이 없습니다", kind: "info", detail: range });
      return;
    }
    insertQuote(quoteSessionKey, `\`\`\`text\n${recent}\n\`\`\`\n`);
    tell({ key, title: `터미널 출력 ${recent.split("\n").length}줄을 입력창에 인용했습니다`, kind: "success", detail: range });
  }

  const terminalHeader = (t: TerminalRecord, idx: number) => (t.cwd ? `터미널 ${idx + 1} · ${t.cwd}` : `터미널 ${idx + 1}`);

  const terminalMenu = (t: TerminalRecord): MenuSource => () => {
    const phase = terminalPhase(t);
    return buildTerminalMenu(
      {
        position: terminals.indexOf(t) + 1,
        terminalCount: terminals.length,
        ended: isEnded(t),
        failed: phase === "failed",
        closing: phase === "closing",
        creating,
        canQuote: Boolean(quoteSessionKey),
        dockedBottom: Boolean(dockedBottom),
        dockAvailable: isDesktop,
      },
      {
        close: () => requestClose(t.id),
        closeOthers: () => requestCloseOthers(t),
        restart: () => void restartTerminal(t.id),
        quoteOutput: () => {
          setActiveId(t.id);
          quoteOutputToChat(t.id);
        },
        create: () => void createTerminal(),
        toggleDock: toggleTerminalDockedBottom,
      },
    );
  };

  return (
    <div ref={rootRef} className="@container/term flex flex-col h-full min-h-0 bg-term">
      {/* Persistent Terminal Tab Strip */}
      <div className="h-36px touch:h-[44px] px-2 bg-panel border-b border-border flex items-center justify-between gap-2 shrink-0">
        {/* Only the tabs scroll: "새 터미널" stays pinned at the end of the strip. */}
        <div className="flex h-full items-center gap-1 min-w-0 flex-1">
        <div
          ref={stripRef}
          data-fade-start={edges.start ? "true" : undefined}
          data-fade-end={edges.end ? "true" : undefined}
          className="ez-tab-scroller flex h-full items-center gap-1 overflow-x-auto overflow-y-hidden min-w-0"
        >
          {terminals.map((t, idx) => {
            const phase = terminalPhase(t);
            return (
              <ContextMenuArea key={t.id} items={terminalMenu(t)} header={terminalHeader(t, idx)}>
              <div
                data-terminal-id={t.id}
                data-active={activeId === t.id ? "true" : undefined}
                title={t.cwd ? `${terminalHeader(t, idx)} (오른쪽 클릭으로 메뉴)` : "오른쪽 클릭으로 메뉴"}
                onMouseDown={(e) => {
                  if (e.button === 1) e.preventDefault();
                }}
                onAuxClick={(e) => {
                  if (e.button === 1) requestClose(t.id);
                }}
                className={cn(
                  "inline-flex items-center gap-1.5 touch:gap-[12px] h-24px touch:h-36px pl-2 pr-1 rounded border text-12 shrink-0",
                  activeId === t.id
                    ? "bg-panel2 border-accent/45 text-text font-medium"
                    : "bg-transparent border-transparent text-dim hover:bg-panel2/60",
                  "data-[state=open]:bg-panel2 data-[state=open]:border-accent/45",
                )}
              >
                <span className={cn("h-1.5 w-1.5 rounded-full shrink-0", terminalDotClass(t))} title={terminalStatusLabel(t)} />
                <button type="button" onClick={() => setActiveId(t.id)} className="touch-hit h-full cursor-pointer tabular-nums">
                  터미널 {idx + 1}
                  {t.cwd && <span className="ml-1.5 font-mono text-12 text-faint font-normal max-w-[96px] truncate inline-block align-bottom">{t.cwd.split("/").pop()}</span>}
                  {phase === "closing" && <span className="ml-1 text-faint font-normal">닫는 중</span>}
                </button>
                <button
                  type="button"
                  aria-label={`터미널 ${idx + 1} 닫기`}
                  onClick={() => requestClose(t.id)}
                  className="touch-hit size-[18px] touch:size-32px inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0"
                >
                  <X size={11} />
                </button>
                <span className="pointer-fine:hidden">
                  <ActionMenu
                    items={terminalMenu(t)}
                    header={terminalHeader(t, idx)}
                    trigger={
                      <button type="button" aria-label={`터미널 ${idx + 1} 메뉴`} className="touch-hit size-32px inline-flex items-center justify-center rounded text-faint hover:text-text cursor-pointer">
                        <MoreHorizontal size={12} />
                      </button>
                    }
                  />
                </span>
              </div>
              </ContextMenuArea>
            );
          })}
        </div>
          <Button size="24" variant="ghost" className="shrink-0 whitespace-nowrap" onClick={() => void createTerminal()} disabled={creating || !workspaceId}>
            <Plus size={12} /> 새 터미널
          </Button>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {quoteSessionKey && activeId && (
            <Button
              size="24"
              variant="ghost"
              onClick={() => quoteOutputToChat()}
              aria-label="출력 인용"
              title={`최근 터미널 출력 최대 ${TERMINAL_QUOTE_LINES}줄을 대화 입력창에 인용`}
            >
              <MessageSquareQuote size={12} />
              <span className="hidden @2xl/term:inline">출력 인용</span>
            </Button>
          )}
          <Button
            size="24"
            variant="ghost"
            className="hidden md:inline-flex shrink-0"
            aria-label={dockTerm(Boolean(dockedBottom))}
            onClick={toggleTerminalDockedBottom}
            title={`${dockTerm(Boolean(dockedBottom))} (${shortcutLabel("`")})`}
          >
            {dockedBottom ? <PanelRight size={13} /> : <PanelBottom size={13} />}
            <span className="hidden @2xl/term:inline">{dockTerm(Boolean(dockedBottom))}</span>
          </Button>
        </div>
      </div>

      {/* Persistent Terminal Viewports (all tabs stay mounted via CSS hidden so scrollback & WS survive tab switches!) */}
      {terminals.length === 0 ? (
        <div className="flex-1 flex flex-col items-center justify-center gap-2.5 text-dim bg-bg p-4">
          <p className="text-13">열려 있는 터미널이 없습니다.</p>
          <Button variant="primary" onClick={() => void createTerminal()} disabled={creating || !workspaceId}>
            <Plus size={13} /> 새 터미널 열기
          </Button>
        </div>
      ) : (
        <>
          <div className="flex-1 min-h-0 relative overflow-hidden">
            {terminals.map((t) =>
              dormantIds[t.id] && activeId !== t.id ? (
                <div key={t.id} hidden data-terminal-dormant={t.id} />
              ) : (
                <TerminalInstance
                  key={t.id}
                  workspaceId={workspaceId}
                  terminalId={t.id}
                  epoch={epoch}
                  active={activeId === t.id}
                  theme={theme}
                  reducedMotion={reducedMotion}
                  onRegister={registerHandle}
                  onExited={handleExited}
                  onRecheck={handleExited}
                />
              ),
            )}
          </div>
          {terminals.map((t) => {
            if (t.id !== activeId || !isEnded(t)) return null;
            const failed = terminalPhase(t) === "failed";
            return (
              <div
                key={t.id}
                role="status"
                className="px-2 py-1.5 bg-panel border-t border-border flex items-center justify-between gap-2 shrink-0"
              >
                <span className="text-12 min-w-0 text-danger" title={closeErrors[t.id]}>
                  {failed ? (closeErrors[t.id] ?? "터미널 정리를 확인하지 못했습니다. 닫기를 눌러 다시 시도하세요.") : terminalStatusLabel(t)}
                </span>
                <span className="flex items-center gap-1 shrink-0">
                  {!failed && (
                    <Button size="24" variant="ghost" onClick={() => void restartTerminal(t.id)} disabled={creating}>
                      <RotateCcw size={12} /> 다시 시작
                    </Button>
                  )}
                  <Button size="24" variant="ghost" onClick={() => void dismissTerminal(t.id)}>
                    닫기
                  </Button>
                </span>
              </div>
            );
          })}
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
                  const h = activeId ? handlesRef.current.get(activeId) : undefined;
                  h?.sendInput(k.seq);
                  h?.focus();
                }}
                className="touch-hit min-w-[44px] px-2.5 h-36px rounded bg-panel2 border border-border text-12 font-mono text-text active:bg-accent/20 shrink-0 cursor-pointer"
              >
                {k.label}
              </button>
            ))}
          </div>
        </>
      )}
      <ConfirmDialog
        open={batch !== null}
        onOpenChange={(o) => { if (!o) setBatch(null); }}
        title="다른 터미널 닫기"
        description={batch ? `${batch.description} 닫은 탭의 출력 기록도 사라집니다.` : ""}
        confirmLabel={`${batch?.targets.length ?? 0}개 닫기`}
        danger
        onConfirm={() => batch ? closeBatch(batch) : undefined}
      />
      <ConfirmDialog
        open={closeOpen}
        onOpenChange={setCloseOpen}
        title="실행 중인 터미널 닫기"
        description={closeTarget?.description ?? ""}
        confirmLabel={CLOSE_CONFIRM_LABEL}
        danger
        onConfirm={() => {
          if (closeTarget && terminals.some((t) => t.id === closeTarget.id)) void dismissTerminal(closeTarget.id);
        }}
      />
    </div>
  );
}
