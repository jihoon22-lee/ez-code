import { useEffect, useRef, useState } from "react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { api } from "./state";
import type { WorkspaceTerminal } from "./TerminalTools";
import "@xterm/xterm/css/xterm.css";

const inputEncoder = new TextEncoder();
const maxInput = 16 << 10;
const inputFrame = 4 << 10;
const maxPendingOutput = 256 << 10;
const blockedInputs = new Set<string>();

function rememberUncertain(owner: string) {
  blockedInputs.add(owner);
  if (blockedInputs.size > 64) {
    const oldest = blockedInputs.values().next().value;
    if (oldest) blockedInputs.delete(oldest);
  }
}

function encode(bytes: Uint8Array) {
  return btoa(String.fromCharCode(...bytes));
}

function offset(value: string) {
  return /^[0-9]{1,20}$/.test(value) ? BigInt(value) : undefined;
}

type Connection = "connecting" | "live" | "disconnected" | "closed";
type InputState = "clear" | "uncertain";
type Controls = {
  input: (bytes: Uint8Array) => boolean;
  connect: () => void;
  unlock: () => void;
};

export default function TerminalSurface({
  item,
  statusChanged,
  refresh,
}: {
  item: WorkspaceTerminal;
  statusChanged: (item: WorkspaceTerminal) => void;
  refresh: () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const controls = useRef<Controls>(null);
  const callbacks = useRef({ statusChanged, refresh });
  callbacks.current = { statusChanged, refresh };
  const current = useRef(item);
  current.current = item;
  const owner = JSON.stringify([item.epoch, item.workspace, item.id]);
  const [connection, setConnection] = useState<Connection>("connecting");
  const [inputState, setInputState] = useState<InputState>(() =>
    blockedInputs.has(owner) ? "uncertain" : "clear",
  );
  const [gap, setGap] = useState(false);
  const [awaitingInput, setAwaitingInput] = useState(false);
  const [resizeError, setResizeError] = useState("");
  const [command, setCommand] = useState("");

  useEffect(() => {
    const element = host.current;
    if (!element) return;
    const terminal = new Terminal({
      scrollback: 900,
      fontFamily: "monospace",
      fontSize: 13,
      theme: {
        background: "#111713",
        foreground: "#d6e3dc",
        cursor: "#a3e9c1",
      },
      cursorBlink: false,
      screenReaderMode: true,
      linkHandler: { activate: () => {} },
      disableStdin: true,
    });
    const fit = new FitAddon();
    terminal.loadAddon(fit);
    terminal.open(element);
    const { project, workspace, epoch, id } = current.current;
    const path =
      "/api/workspaces/" +
      encodeURIComponent(workspace) +
      "/terminals/" +
      encodeURIComponent(id);
    const life = new AbortController();
    let stream: EventSource | undefined;
    let online = false;
    let cursor = 0n;
    let resetting = false;
    let writing = false;
    let outputBytes = 0;
    const output: Uint8Array[] = [];
    let inputBytes = 0;
    const inputQueue: Uint8Array[] = [];
    let sending = false;
    let resizeTimer: ReturnType<typeof setTimeout> | undefined;
    let resizePending = false;
    let lastSize = "";
    let desiredSizeKey = "";
    let desiredSize = { cols: 80, rows: 24 };
    const alive = () => !life.signal.aborted;
    const canInput = () =>
      alive() &&
      online &&
      current.current.status === "running" &&
      !blockedInputs.has(owner);
    const syncInput = () => {
      terminal.options.disableStdin = !canInput();
    };

    function resetOutput() {
      output.length = 0;
      outputBytes = 0;
      resetting = true;
      if (alive()) setGap(true);
    }

    function pumpOutput() {
      if (!alive() || writing) return;
      if (resetting) {
        terminal.reset();
        resetting = false;
      }
      const next = output.shift();
      if (!next) return;
      outputBytes -= next.length;
      writing = true;
      terminal.write(next, () => {
        writing = false;
        pumpOutput();
      });
    }

    function accept(data: string, end: bigint) {
      if (end <= cursor) return;
      const bytes = Uint8Array.from(atob(data), (value) => value.charCodeAt(0));
      const begin = end - BigInt(bytes.length);
      if (begin < 0n) throw new Error("Invalid terminal offset");
      if (begin > cursor || outputBytes + bytes.length > maxPendingOutput)
        resetOutput();
      const skip = begin < cursor ? Number(cursor - begin) : 0;
      const next = bytes.subarray(
        Math.max(skip, bytes.length - maxPendingOutput),
      );
      cursor = end;
      output.push(next);
      outputBytes += next.length;
      pumpOutput();
    }

    function dropInput() {
      inputQueue.length = 0;
      inputBytes = 0;
    }

    function uncertain() {
      dropInput();
      rememberUncertain(owner);
      if (alive()) {
        setInputState("uncertain");
        syncInput();
      }
    }

    async function pumpInput() {
      if (!canInput() || sending) return;
      const next = inputQueue.shift();
      if (!next) return;
      inputBytes -= next.length;
      sending = true;
      setAwaitingInput(true);
      try {
        await api(
          path + "/input",
          { epoch, data: encode(next) },
          AbortSignal.any([life.signal, AbortSignal.timeout(8000)]),
        );
      } catch {
        // A connection can close after the daemon writes the bytes to the PTY.
        uncertain();
      } finally {
        sending = false;
        if (alive()) {
          setAwaitingInput(false);
          void pumpInput();
        }
      }
    }

    function queueInput(bytes: Uint8Array) {
      if (!canInput() || !bytes.length) return false;
      if (bytes.length + inputBytes > maxInput) {
        uncertain();
        return false;
      }
      for (let index = 0; index < bytes.length; index += inputFrame)
        inputQueue.push(bytes.subarray(index, index + inputFrame));
      inputBytes += bytes.length;
      void pumpInput();
      return true;
    }

    async function sendSize() {
      if (
        !online ||
        !alive() ||
        resizePending ||
        current.current.status !== "running" ||
        desiredSizeKey === lastSize
      )
        return;
      resizePending = true;
      const sent = desiredSizeKey;
      let succeeded = false;
      try {
        await api(
          path + "/resize",
          { epoch, ...desiredSize },
          AbortSignal.any([life.signal, AbortSignal.timeout(8000)]),
        );
        lastSize = sent;
        succeeded = true;
        if (alive()) setResizeError("");
      } catch {
        if (alive() && online)
          setResizeError("터미널 크기를 적용하지 못했습니다.");
      } finally {
        resizePending = false;
        if (succeeded && lastSize !== desiredSizeKey && alive())
          void sendSize();
      }
    }

    function scheduleSize() {
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => {
        const size = fit.proposeDimensions();
        if (!size || !alive()) return;
        const cols = Math.max(2, Math.min(512, size.cols));
        const rows = Math.max(1, Math.min(256, size.rows));
        terminal.resize(cols, rows);
        desiredSize = { cols, rows };
        desiredSizeKey = cols + "x" + rows;
        void sendSize();
      }, 100);
    }

    function connect() {
      if (!alive()) return;
      stream?.close();
      online = false;
      syncInput();
      setConnection("connecting");
      const query = new URLSearchParams({ epoch, cursor: String(cursor) });
      const source = new EventSource(path + "/events?" + query);
      stream = source;
      const active = () => alive() && stream === source;
      source.onopen = () => {
        if (!active()) return;
        online = true;
        lastSize = "";
        setConnection("live");
        syncInput();
        scheduleSize();
      };
      source.onerror = () => {
        if (!active()) return;
        online = false;
        if (inputQueue.length || sending) uncertain();
        syncInput();
        setConnection("disconnected");
        callbacks.current.refresh();
      };
      source.addEventListener("gap", (event) => {
        if (!active()) return;
        try {
          const { first } = JSON.parse(event.data) as { first: number };
          const next = offset(String(first));
          if (next === undefined) return;
          resetOutput();
          cursor = next;
          pumpOutput();
        } catch {
          callbacks.current.refresh();
        }
      });
      source.addEventListener("output", (event) => {
        if (!active()) return;
        const end = offset(event.lastEventId);
        if (end === undefined) return;
        try {
          const { data } = JSON.parse(event.data) as { data: string };
          accept(data, end);
        } catch {
          online = false;
          syncInput();
          source.close();
          setConnection("disconnected");
        }
      });
      source.addEventListener("status", (event) => {
        if (!active()) return;
        const next = JSON.parse(event.data) as WorkspaceTerminal;
        if (
          next.id !== id ||
          next.epoch !== epoch ||
          next.workspace !== workspace ||
          next.project !== project
        )
          return;
        current.current = next;
        callbacks.current.statusChanged(next);
        syncInput();
        if (next.status === "exited" || next.status === "failed") {
          online = false;
          dropInput();
          source.close();
          setConnection("closed");
        }
      });
    }

    const inputs = [
      terminal.onData((data) => queueInput(inputEncoder.encode(data))),
      terminal.onBinary((data) =>
        queueInput(Uint8Array.from(data, (char) => char.charCodeAt(0))),
      ),
    ];
    const observer = new ResizeObserver(scheduleSize);
    observer.observe(element);
    controls.current = {
      input: queueInput,
      connect,
      unlock: () => {
        if (!online || sending || current.current.status !== "running") return;
        blockedInputs.delete(owner);
        setInputState("clear");
        syncInput();
      },
    };
    scheduleSize();
    connect();
    return () => {
      life.abort();
      if (sending || inputQueue.length) uncertain();
      stream?.close();
      observer.disconnect();
      clearTimeout(resizeTimer);
      for (const listener of inputs) listener.dispose();
      terminal.dispose();
      controls.current = null;
    };
  }, [owner]);

  const running = item.status === "running";
  const ready = running && connection === "live" && inputState === "clear";
  return (
    <div className="terminal-surface">
      <div className="terminal-messages">
        {connection === "connecting" && (
          <p role="status">터미널에 연결하는 중…</p>
        )}
        {connection === "disconnected" && (
          <div role="status">
            터미널 연결이 끊겼습니다.
            <button type="button" onClick={() => controls.current?.connect()}>
              다시 연결
            </button>
          </div>
        )}
        {gap && <p role="status">일부 출력이 보존 범위를 벗어났습니다.</p>}
        {resizeError && <p role="status">{resizeError}</p>}
        {inputState === "uncertain" && running && (
          <div role="alert">
            입력 전달 여부를 확인할 수 없습니다. 출력을 확인한 뒤 입력을 다시
            활성화하세요.
            <button
              type="button"
              disabled={connection !== "live" || awaitingInput}
              onClick={() => controls.current?.unlock()}
            >
              입력 다시 활성화
            </button>
          </div>
        )}
      </div>
      <div
        className="terminal-screen"
        data-terminal-id={item.id}
        role="region"
        aria-label="터미널 출력"
        ref={host}
      />
      {running && (
        <form
          className="terminal-entry"
          onSubmit={(event) => {
            event.preventDefault();
            if (
              ready &&
              controls.current?.input(inputEncoder.encode(command + "\r"))
            )
              setCommand("");
          }}
        >
          <label>
            <span className="sr-only">터미널 명령</span>
            <input
              type="text"
              value={command}
              disabled={!ready}
              autoCapitalize="none"
              autoComplete="off"
              spellCheck={false}
              placeholder="터미널에 입력"
              onChange={(event) => setCommand(event.target.value)}
            />
          </label>
          <button type="submit" disabled={!ready}>
            보내기
          </button>
          <button
            type="button"
            disabled={!ready}
            onClick={() => controls.current?.input(new Uint8Array([3]))}
          >
            Ctrl+C
          </button>
        </form>
      )}
    </div>
  );
}
