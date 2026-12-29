// Terminal output beyond what the screen shows: framed streams that say
// where their bytes start, and loading older output from the Daemon.
//
// A Daemon that announces TERMINAL_HISTORY_FEATURE keeps about 4.25 MiB of a
// terminal's output (its 256 KiB ring and four 1 MiB segments) and answers a
// stream asked with frames=1 with a replay control frame first: where the
// bytes start, whether they continue exactly where the client asked, and the
// oldest byte it still keeps. A client then counts absolute offsets, resumes
// a dropped stream without drawing the screen again, and pages older output
// in through the history route. Without the feature, the stream is requested
// exactly as before and nothing here is used.

/** The Daemon feature for framed streams and the history route. */
export const TERMINAL_HISTORY_FEATURE = "terminal-history-v1";
/** What a Daemon keeps of one terminal at most: the client copy is never larger. */
export const TERMINAL_COPY_LIMIT = (256 + 4 * 1024) * 1024;
/** One page of older output, the most the history route returns. */
export const TERMINAL_PAGE_LIMIT = 1 << 20;
/** The scrollback a terminal starts with. */
export const TERMINAL_SCROLLBACK = 5000;
/** The most the scrollback is raised to for older output (about 12 bytes a cell: 30 MB at 100 columns). */
export const TERMINAL_SCROLLBACK_CEILING = 25000;
/** A rebuild writes this much at a time, so the terminal yields to the page between pieces. */
export const TERMINAL_REBUILD_CHUNK = 64 << 10;

export type StreamTransport = "ws" | "sse";

/**
 * Path of a terminal stream. Unframed it is exactly what the client asked
 * before framed streams existed: the WebSocket resumes with `after` and the
 * event stream with `cursor`, from a counted offset. Framed it carries
 * frames=1 and, to resume, the absolute offset in `after`; without it the
 * Daemon sends a tail.
 */
export function terminalStreamPath(opts: {
  workspaceId: string;
  terminalId: string;
  epoch: string;
  transport: StreamTransport;
  framed: boolean;
  /** Framed: the offset to resume at, or null for a tail. Unframed: the counted offset (0: none). */
  offset: number | null;
}): string {
  const params = new URLSearchParams();
  if (opts.epoch) params.set("epoch", opts.epoch);
  if (opts.framed) {
    params.set("frames", "1");
    if (opts.offset !== null) params.set("after", String(opts.offset));
  } else if (opts.offset) {
    params.set(opts.transport === "ws" ? "after" : "cursor", String(opts.offset));
  }
  const query = params.toString();
  const route = opts.transport === "ws" ? "ws" : "events";
  return `/api/workspaces/${encodeURIComponent(opts.workspaceId)}/terminals/${encodeURIComponent(opts.terminalId)}/${route}${query ? `?${query}` : ""}`;
}

/** Path of the page of older output that ends at `before`. */
export function terminalHistoryPath(workspaceId: string, terminalId: string, epoch: string, before: number): string {
  const params = new URLSearchParams({ epoch, before: String(before), limit: String(TERMINAL_PAGE_LIMIT) });
  return `/api/workspaces/${encodeURIComponent(workspaceId)}/terminals/${encodeURIComponent(terminalId)}/history?${params}`;
}

/** A control frame of a framed stream (a WebSocket text frame, or the data of an event of the same name). */
export type TerminalControl =
  | { type: "replay"; start: number; end: number; oldest: number; resumed: boolean }
  | { type: "gap"; start: number };

const isOffset = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value >= 0;

export function parseTerminalControl(text: string): TerminalControl | null {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return null;
  }
  if (!value || typeof value !== "object") return null;
  const frame = value as Record<string, unknown>;
  if (frame.type === "replay" && isOffset(frame.start) && isOffset(frame.end) && isOffset(frame.oldest) && typeof frame.resumed === "boolean") {
    return { type: "replay", start: frame.start, end: frame.end, oldest: frame.oldest, resumed: frame.resumed };
  }
  if (frame.type === "gap" && isOffset(frame.start)) return { type: "gap", start: frame.start };
  return null;
}

export const TERMINAL_QUOTE_LINES = 35;
export const TERMINAL_QUOTE_BYTES = 64 * 1024;

/** Empty output, an expired prefix and an incomplete response have different meanings. */
export function quotePage(page: { start: number; end: number; oldest: number; data: string }) {
  const { start, end, oldest, data } = page;
  if (!isOffset(start) || !isOffset(end) || !isOffset(oldest) || start < oldest || end < start || end - start > TERMINAL_QUOTE_BYTES || typeof data !== "string") {
    throw new Error("터미널 기록 범위를 확인하지 못했습니다.");
  }
  const bytes = base64Bytes(data);
  if (bytes.length !== end - start) throw new Error("터미널 기록이 일부만 도착했습니다.");
  const lines = new TextDecoder().decode(bytes).replace(/\r/g, "").trimEnd().split("\n");
  return { text: lines.slice(-TERMINAL_QUOTE_LINES).join("\n").trim(), expired: oldest > 0, earlier: start > oldest };
}

export function base64Bytes(text: string): Uint8Array {
  const binary = atob(text);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

/**
 * A copy of the bytes written to the screen since `start`, in memory only.
 * The front is dropped beyond the limit, so the copy never holds more than
 * the Daemon keeps.
 */
export class TerminalCopy {
  private chunks: Uint8Array[] = [];
  private size = 0;
  constructor(
    public start: number,
    private readonly limit = TERMINAL_COPY_LIMIT,
  ) {}

  get length(): number {
    return this.size;
  }

  get end(): number {
    return this.start + this.size;
  }

  append(bytes: Uint8Array): void {
    if (bytes.byteLength === 0) return;
    this.chunks.push(bytes);
    this.size += bytes.byteLength;
    this.trim();
  }

  /** Puts a page that ends where the copy starts in front of it. */
  prepend(page: Uint8Array, start: number): void {
    if (start + page.byteLength !== this.start) throw new Error("the page does not end where the copy starts");
    if (page.byteLength > 0) this.chunks.unshift(page);
    this.size += page.byteLength;
    this.start = start;
    this.trim();
  }

  /** Starts over, empty, at `start`. */
  restart(start: number): void {
    this.chunks = [];
    this.size = 0;
    this.start = start;
  }

  bytes(): Uint8Array {
    if (this.chunks.length === 1) return this.chunks[0];
    const all = new Uint8Array(this.size);
    let at = 0;
    for (const chunk of this.chunks) {
      all.set(chunk, at);
      at += chunk.byteLength;
    }
    this.chunks = this.size ? [all] : [];
    return all;
  }

  private trim(): void {
    let excess = this.size - this.limit;
    while (excess > 0) {
      const first = this.chunks[0];
      if (first.byteLength <= excess) {
        this.chunks.shift();
        this.size -= first.byteLength;
        this.start += first.byteLength;
        excess -= first.byteLength;
      } else {
        this.chunks[0] = first.subarray(excess);
        this.size -= excess;
        this.start += excess;
        excess = 0;
      }
    }
  }
}

/** The part of an xterm Terminal the screen drives. */
export interface ScreenTerminal {
  write(data: Uint8Array, callback?: () => void): void;
  reset(): void;
  scrollToLine(line: number): void;
  readonly rows: number;
  readonly options: { scrollback?: number };
  readonly buffer: { readonly active: { readonly type: "normal" | "alternate"; readonly length: number; readonly viewportY: number } };
}

const EMPTY = new Uint8Array(0);

/** What a finished rebuild reports: the time from its first write to the last one parsed, in ms. */
export interface Rebuilt {
  ms: number;
}

export class StaleRebuild extends Error {
  constructor() {
    super("터미널 출력이 그 사이에 다시 그려졌습니다. 다시 시도하세요.");
  }
}

/**
 * The only way a framed stream's output reaches the terminal. Everything goes
 * through the terminal's own write queue, and changes of the whole screen
 * (a reset, a rebuild) run in a write callback, so they fall exactly between
 * the bytes written before them and those after. A rebuild holds back what
 * arrives until it has written its own bytes.
 */
export class TerminalScreen {
  copy: TerminalCopy | null = null;
  redraws = 0;
  rebuilds = 0;
  private held: (() => void)[] | null = null;

  constructor(
    private readonly term: ScreenTerminal,
    private readonly now: () => number = () => performance.now(),
  ) {}

  get rebuilding(): boolean {
    return this.held !== null;
  }

  /** Output that continues the stream. */
  write(bytes: Uint8Array): void {
    if (this.held) {
      this.held.push(() => this.write(bytes));
      return;
    }
    if (!this.copy) this.copy = new TerminalCopy(0);
    this.copy.append(bytes);
    this.term.write(bytes);
  }

  /**
   * The stream starts again at `start` (a replay that did not resume, or a
   * gap): the screen is cleared once everything before it has been drawn.
   * A fresh screen (`clear` false) has nothing to clear.
   */
  redraw(start: number, clear = true): void {
    if (this.held) {
      this.held.push(() => this.redraw(start, clear));
      return;
    }
    this.copy = new TerminalCopy(start);
    if (clear) {
      this.redraws++;
      this.term.write(EMPTY, () => this.term.reset());
    }
  }

  /**
   * Draws `page`, the output just before the copy, and the copy again below
   * it, with the line that was at the top of the view at the top again. It
   * fails if the copy started over in the meantime.
   */
  rebuild(page: Uint8Array, pageStart: number): Promise<Rebuilt> {
    if (this.held) return Promise.reject(new Error("rebuild under way"));
    const held: (() => void)[] = [];
    this.held = held;
    return new Promise((resolve, reject) => {
      this.term.write(EMPTY, () => {
        const release = () => {
          this.held = null;
          for (const step of held) step();
        };
        const copy = this.copy;
        if (!copy || pageStart + page.byteLength !== copy.start) {
          release();
          reject(new StaleRebuild());
          return;
        }
        const began = this.now();
        const active = this.term.buffer.active;
        const fromBottom = active.length - active.viewportY;
        const written = copy.bytes();
        copy.prepend(page, pageStart);
        this.rebuilds++;
        this.term.options.scrollback = Math.max(this.term.options.scrollback ?? 0, TERMINAL_SCROLLBACK_CEILING);
        this.term.reset();
        const pieces = [...slices(page), ...slices(written)];
        pieces.forEach((piece, i) => {
          const last = i === pieces.length - 1;
          this.term.write(
            piece,
            last
              ? () => {
                  const after = this.term.buffer.active;
                  this.term.scrollToLine(Math.max(0, after.length - fromBottom));
                  resolve({ ms: this.now() - began });
                }
              : undefined,
          );
        });
        if (pieces.length === 0) resolve({ ms: 0 });
        release();
      });
    });
  }
}

function* slices(bytes: Uint8Array): Generator<Uint8Array> {
  for (let at = 0; at < bytes.byteLength; at += TERMINAL_REBUILD_CHUNK) {
    yield bytes.subarray(at, at + TERMINAL_REBUILD_CHUNK);
  }
}

/**
 * Where a terminal's framed streams are, across reconnects: the absolute
 * offset of the next byte, and the oldest byte the Daemon keeps. Each
 * connection opens with a replay frame; output before it means the Daemon
 * ignored frames=1 (an older one), and the client goes back to unframed
 * streams.
 */
export class FramedStream {
  /** The offset of the next byte; null until the first replay. */
  offset: number | null = null;
  oldest = 0;
  private replayed = false;

  /** A connection starts: the offset to resume at, or null for a tail. */
  connect(): number | null {
    this.replayed = false;
    return this.offset;
  }

  get open(): boolean {
    return this.replayed;
  }

  /**
   * A control frame. Returns where the screen is drawn again from, and
   * whether that clears what is on it (not for the first replay of a fresh
   * screen); null when the stream goes on where it was.
   */
  control(control: TerminalControl): { from: number; clear: boolean } | null {
    if (control.type === "replay") {
      const fresh = this.offset === null;
      const resumed = control.resumed && control.start === this.offset;
      this.replayed = true;
      this.offset = control.start;
      this.oldest = control.oldest;
      return resumed ? null : { from: control.start, clear: !fresh };
    }
    if (!this.replayed || this.offset === null || control.start <= this.offset) return null;
    this.offset = control.start;
    this.oldest = Math.max(this.oldest, control.start);
    return { from: control.start, clear: true };
  }

  /** Output of n bytes. False when it came before the replay frame. */
  output(n: number): boolean {
    if (!this.replayed || this.offset === null) return false;
    this.offset += n;
    return true;
  }
}

/** What the top of the terminal offers about older output. */
export type OlderOutput = "none" | "available" | "loading" | "ceiling";

/**
 * "이전 출력 불러오기" is offered at the top of the normal buffer (never in a
 * full-screen program's alternate buffer) when the Daemon keeps output older
 * than the copy, or the terminal dropped lines of the copy to its scrollback
 * limit. Past the ceiling the top says the limit was reached instead.
 */
export function olderOutput(state: {
  framed: boolean;
  loading: boolean;
  type: "normal" | "alternate";
  viewportY: number;
  length: number;
  rows: number;
  scrollback: number;
  copyStart: number | null;
  oldest: number;
}): OlderOutput {
  if (!state.framed || state.copyStart === null || state.type !== "normal" || state.viewportY !== 0) return "none";
  if (state.loading) return "loading";
  const daemonHasOlder = state.copyStart > state.oldest;
  const linesDropped = state.length >= state.scrollback + state.rows;
  if (state.scrollback < TERMINAL_SCROLLBACK_CEILING) return daemonHasOlder || linesDropped ? "available" : "none";
  if (linesDropped) return "ceiling";
  return daemonHasOlder ? "available" : "none";
}
