/**
 * Input on its way to a terminal. xterm hands over a whole paste at once, but
 * the Daemon takes at most 16 KiB per message (a WebSocket frame or a POST
 * body) and refuses a bigger one outright. So input is split into messages of
 * that size and sent through one queue: a paste and the keys typed while it is
 * still going reach the shell in the order they were given, and input that
 * cannot be delivered is reported instead of disappearing.
 */

/** The largest message the Daemon takes. */
export const TERMINAL_INPUT_CHUNK = 16 * 1024;
/** Sending waits while the socket still holds more than this unsent. */
export const TERMINAL_INPUT_HIGH_WATER = 256 * 1024;
const POLL_MS = 16;
// WebSocket.OPEN, spelled out so the logic does not need a browser.
const OPEN = 1;

export const TERMINAL_INPUT_LOST = "터미널 연결이 끊겨 입력 일부가 전달되지 않았을 수 있습니다. 화면을 확인하고 다시 입력하세요.";

/**
 * Splits UTF-8 bytes into chunks of at most `max` bytes, never inside a
 * character: a cut that would land in one moves back to where it starts.
 */
export function splitTerminalInput(bytes: Uint8Array<ArrayBuffer>, max = TERMINAL_INPUT_CHUNK): Uint8Array<ArrayBuffer>[] {
  const chunks: Uint8Array<ArrayBuffer>[] = [];
  let start = 0;
  while (start < bytes.length) {
    let end = Math.min(start + max, bytes.length);
    if (end < bytes.length) {
      // A UTF-8 character is at most 4 bytes, its continuation bytes are 10xxxxxx.
      let cut = end;
      while (cut > start && cut > end - 4 && (bytes[cut] & 0xc0) === 0x80) cut--;
      // Not UTF-8 after all: a plain cut keeps every byte, which is what matters.
      if (cut > start && (bytes[cut] & 0xc0) !== 0x80) end = cut;
    }
    chunks.push(bytes.subarray(start, end));
    start = end;
  }
  return chunks;
}

/**
 * What a socket closed by the Daemon says about input, or null when the close
 * is not about input. The reason is shown when the Daemon gave one.
 */
export function terminalInputCloseMessage(code: number, reason: string): string | null {
  switch (code) {
    case 1009: // Message too big; the library's own reason is not for people.
      return "한 번에 보낸 터미널 입력이 16 KiB를 넘어 전달되지 않았습니다.";
    case 1013: // Try again later: the shell did not read its input.
      return reason || "터미널이 입력을 읽지 않아 입력 일부가 전달되지 않았을 수 있습니다.";
    case 1011:
      return reason || "터미널 입력을 전달하지 못했습니다.";
    default:
      return null;
  }
}

/** The part of a WebSocket the queue uses. */
export interface TerminalInputSocket {
  readonly readyState: number;
  readonly bufferedAmount: number;
  send(data: Uint8Array<ArrayBuffer>): void;
}

/** Where the next chunk goes: the open socket, or a POST that settles before the next one. */
export type TerminalInputRoute = { socket: TerminalInputSocket } | { post: (chunk: Uint8Array<ArrayBuffer>) => Promise<void> };

export interface TerminalInputQueue {
  write(data: string | Uint8Array<ArrayBuffer>): void;
  /**
   * The socket closed. A reason (the Daemon refused input) is always
   * reported; otherwise the loss is reported only when the socket may have
   * held input of ours. Either way the rest of the queue is dropped: sending
   * it would leave a hole in the middle of a paste.
   */
  lost(socket: TerminalInputSocket, reason?: string | null): void;
  /** Settles once everything written so far was handed over or dropped. */
  idle(): Promise<void>;
  dispose(): void;
}

export function createTerminalInputQueue(options: {
  route: () => TerminalInputRoute;
  onError: (message: string) => void;
  sleep?: (ms: number) => Promise<void>;
  chunkSize?: number;
  highWater?: number;
}): TerminalInputQueue {
  const sleep = options.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  const chunkSize = options.chunkSize ?? TERMINAL_INPUT_CHUNK;
  const highWater = options.highWater ?? TERMINAL_INPUT_HIGH_WATER;
  const encoder = new TextEncoder();
  const queue: Uint8Array<ArrayBuffer>[] = [];
  // The socket that carried part of what is queued: the rest may only follow
  // on it, since another route would skip whatever it did not deliver.
  let carrier: TerminalInputSocket | null = null;
  // Bumped whenever the queue is dropped, so a send that was waiting learns it.
  let dropped = 0;
  let disposed = false;
  let running: Promise<void> | null = null;

  const drop = (message: string) => {
    queue.length = 0;
    carrier = null;
    dropped++;
    if (!disposed) options.onError(message);
  };

  const pump = async () => {
    while (queue.length > 0 && !disposed) {
      const turn = dropped;
      const route = options.route();
      if ("socket" in route) {
        const socket = route.socket;
        if (carrier && carrier !== socket) {
          drop(TERMINAL_INPUT_LOST);
          continue;
        }
        while (socket.readyState === OPEN && socket.bufferedAmount > highWater && turn === dropped && !disposed) {
          await sleep(POLL_MS);
        }
        if (turn !== dropped || disposed) continue;
        if (socket.readyState !== OPEN) {
          // Closed while waiting: a carrier loses the rest; otherwise the next route takes it.
          if (carrier) drop(TERMINAL_INPUT_LOST);
          continue;
        }
        socket.send(queue.shift()!);
        carrier = socket;
        continue;
      }
      if (carrier) {
        drop(TERMINAL_INPUT_LOST);
        continue;
      }
      try {
        await route.post(queue[0]);
      } catch (error) {
        if (turn === dropped) drop(error instanceof Error && error.message ? error.message : "터미널 입력을 전달하지 못했습니다.");
        continue;
      }
      if (turn === dropped) queue.shift();
    }
    carrier = null;
  };

  const start = () => {
    running ??= pump().finally(() => {
      running = null;
      // A write that came in as the pump was finishing.
      if (queue.length > 0 && !disposed) start();
    });
  };

  return {
    write(data) {
      if (disposed) return;
      const bytes = typeof data === "string" ? encoder.encode(data) : data;
      if (bytes.length === 0) return;
      queue.push(...splitTerminalInput(bytes, chunkSize));
      start();
    },
    lost(socket, reason) {
      if (disposed) return;
      if (reason) drop(reason);
      else if (carrier === socket || socket.bufferedAmount > 0) drop(TERMINAL_INPUT_LOST);
    },
    async idle() {
      while (running) await running;
    },
    dispose() {
      disposed = true;
      queue.length = 0;
      carrier = null;
    },
  };
}
