import { describe, expect, it } from "vitest";
import {
  base64Bytes,
  FramedStream,
  olderOutput,
  parseTerminalControl,
  StaleRebuild,
  TERMINAL_COPY_LIMIT,
  TERMINAL_REBUILD_CHUNK,
  TERMINAL_SCROLLBACK,
  TERMINAL_SCROLLBACK_CEILING,
  TerminalCopy,
  terminalHistoryPath,
  TerminalScreen,
  terminalStreamPath,
  type ScreenTerminal,
} from "./terminal-history";

const text = (s: string) => new TextEncoder().encode(s);
const str = (b: Uint8Array) => new TextDecoder().decode(b);

/**
 * Stands in for xterm: written chunks wait in a queue and are parsed when
 * the test says so, each chunk's callback right after it, as xterm's
 * WriteBuffer does. reset() empties the screen at once, whatever waits.
 */
class FakeTerminal implements ScreenTerminal {
  rows = 4;
  options: { scrollback?: number } = { scrollback: TERMINAL_SCROLLBACK };
  screen = "";
  resets = 0;
  scrolledTo: number | null = null;
  writes: number[] = [];
  private queue: { data: Uint8Array; callback?: () => void }[] = [];
  viewportY = 0;
  get buffer() {
    const lines = Math.max(this.rows, this.screen.split("\n").length);
    const length = Math.min(lines, (this.options.scrollback ?? 0) + this.rows);
    return { active: { type: "normal" as const, length, viewportY: this.viewportY } };
  }
  write(data: Uint8Array, callback?: () => void) {
    this.writes.push(data.byteLength);
    this.queue.push({ data, callback });
  }
  reset() {
    this.resets++;
    this.screen = "";
  }
  scrollToLine(line: number) {
    this.scrolledTo = line;
    this.viewportY = line;
  }
  /** Parses everything queued, including what callbacks queue. */
  parse() {
    while (this.queue.length) {
      const { data, callback } = this.queue.shift()!;
      this.screen += str(data);
      callback?.();
    }
  }
}

describe("stream paths", () => {
  const base = { workspaceId: "w s", terminalId: "t/1", epoch: "e1" };
  it("asks exactly what an unframed client asked before framed streams", () => {
    expect(terminalStreamPath({ ...base, transport: "ws", framed: false, offset: 0 })).toBe("/api/workspaces/w%20s/terminals/t%2F1/ws?epoch=e1");
    expect(terminalStreamPath({ ...base, transport: "ws", framed: false, offset: 512 })).toBe("/api/workspaces/w%20s/terminals/t%2F1/ws?epoch=e1&after=512");
    expect(terminalStreamPath({ ...base, transport: "sse", framed: false, offset: 512 })).toBe("/api/workspaces/w%20s/terminals/t%2F1/events?epoch=e1&cursor=512");
    expect(terminalStreamPath({ ...base, epoch: "", transport: "sse", framed: false, offset: 0 })).toBe("/api/workspaces/w%20s/terminals/t%2F1/events");
  });
  it("asks a framed stream for a tail, or to resume at an offset, 0 included", () => {
    expect(terminalStreamPath({ ...base, transport: "ws", framed: true, offset: null })).toBe("/api/workspaces/w%20s/terminals/t%2F1/ws?epoch=e1&frames=1");
    expect(terminalStreamPath({ ...base, transport: "ws", framed: true, offset: 0 })).toBe("/api/workspaces/w%20s/terminals/t%2F1/ws?epoch=e1&frames=1&after=0");
    expect(terminalStreamPath({ ...base, transport: "sse", framed: true, offset: 77 })).toBe("/api/workspaces/w%20s/terminals/t%2F1/events?epoch=e1&frames=1&after=77");
    expect(terminalHistoryPath("w", "t", "e1", 4096)).toBe("/api/workspaces/w/terminals/t/history?epoch=e1&before=4096&limit=1048576");
  });
});

describe("control frames", () => {
  it("reads replay and gap frames and nothing else", () => {
    expect(parseTerminalControl('{"type":"replay","start":5,"end":9,"oldest":0,"resumed":true}')).toEqual({ type: "replay", start: 5, end: 9, oldest: 0, resumed: true });
    expect(parseTerminalControl('{"type":"gap","start":44}')).toEqual({ type: "gap", start: 44 });
    for (const bad of ['{"first":41}', '{"type":"replay","start":-1,"end":9,"oldest":0,"resumed":true}', '{"type":"gap","start":1.5}', "ls -la", "[1]", "null"]) {
      expect(parseTerminalControl(bad)).toBeNull();
    }
  });
});

describe("framed stream", () => {
  it("redraws a fresh screen without clearing, resumes without redrawing, and redraws on a lost resume or a gap", () => {
    const stream = new FramedStream();
    expect(stream.connect()).toBeNull();
    expect(stream.control({ type: "replay", start: 100, end: 900, oldest: 0, resumed: false })).toEqual({ from: 100, clear: false });
    expect(stream.output(50)).toBe(true);
    expect(stream.offset).toBe(150);
    // The connection drops; the next one resumes where it was.
    expect(stream.connect()).toBe(150);
    expect(stream.control({ type: "replay", start: 150, end: 2000, oldest: 0, resumed: true })).toBeNull();
    expect(stream.output(10)).toBe(true);
    // A gap jumps forward and redraws; one that does not jump is ignored.
    expect(stream.control({ type: "gap", start: 120 })).toBeNull();
    expect(stream.control({ type: "gap", start: 5000 })).toEqual({ from: 5000, clear: true });
    expect(stream.oldest).toBe(5000);
    // The bytes from the offset are gone by the next connection: a tail, cleared.
    expect(stream.connect()).toBe(5000);
    expect(stream.control({ type: "replay", start: 9000, end: 10000, oldest: 8000, resumed: false })).toEqual({ from: 9000, clear: true });
    // A replay that says it resumed somewhere else than the offset is drawn again.
    expect(stream.connect()).toBe(9000);
    expect(stream.control({ type: "replay", start: 9500, end: 10000, oldest: 8000, resumed: true })).toEqual({ from: 9500, clear: true });
  });
  it("tells output before the replay frame apart: an older Daemon ignored frames=1", () => {
    const stream = new FramedStream();
    stream.connect();
    expect(stream.output(10)).toBe(false);
    expect(stream.control({ type: "gap", start: 10 })).toBeNull();
    expect(stream.offset).toBeNull();
  });
});

describe("client copy", () => {
  it("keeps what was written since its start, never more than the Daemon keeps", () => {
    const copy = new TerminalCopy(10, 8);
    copy.append(text("abcd"));
    copy.append(text("efgh"));
    expect([copy.start, copy.end, str(copy.bytes())]).toEqual([10, 18, "abcdefgh"]);
    copy.append(text("ij"));
    expect([copy.start, copy.end, str(copy.bytes())]).toEqual([12, 20, "cdefghij"]);
    copy.append(text("0123456789"));
    expect([copy.start, str(copy.bytes())]).toEqual([22, "23456789"]);
    expect(() => copy.prepend(text("xy"), 19)).toThrow();
    copy.restart(30);
    copy.prepend(text("page"), 26);
    expect([copy.start, copy.end, str(copy.bytes())]).toEqual([26, 30, "page"]);
    expect(TERMINAL_COPY_LIMIT).toBe((256 + 4096) * 1024);
  });
});

describe("terminal screen", () => {
  it("writes output through and clears only after what came before is drawn", () => {
    const term = new FakeTerminal();
    const screen = new TerminalScreen(term);
    screen.redraw(100, false);
    screen.write(text("old\n"));
    screen.redraw(200);
    screen.write(text("new\n"));
    expect(term.resets).toBe(0);
    term.parse();
    expect([term.resets, term.screen, screen.redraws]).toEqual([1, "new\n", 1]);
    expect([screen.copy!.start, str(screen.copy!.bytes())]).toEqual([200, "new\n"]);
  });

  it("rebuilds the page above the copy and keeps the line that was at the top of the view at the top", async () => {
    const term = new FakeTerminal();
    let now = 0;
    const screen = new TerminalScreen(term, () => (now += 5));
    screen.redraw(1000, false);
    screen.write(text("L5\nL6\nL7\nL8\nL9\n"));
    term.parse();
    term.viewportY = 0;
    const done = screen.rebuild(text("L1\nL2\nL3\nL4\n"), 988);
    // Output that arrives meanwhile waits until the rebuild has written.
    screen.write(text("L10\n"));
    term.parse();
    const rebuilt = await done;
    expect(term.screen).toBe("L1\nL2\nL3\nL4\nL5\nL6\nL7\nL8\nL9\nL10\n");
    expect([screen.copy!.start, str(screen.copy!.bytes())]).toEqual([988, "L1\nL2\nL3\nL4\nL5\nL6\nL7\nL8\nL9\nL10\n"]);
    // The top line (L5) was 6 lines above the end (5 lines and the cursor's).
    expect(term.scrolledTo).toBe(4);
    expect(term.options.scrollback).toBe(TERMINAL_SCROLLBACK_CEILING);
    expect([screen.rebuilds, screen.rebuilding, rebuilt.ms > 0]).toEqual([1, false, true]);
  });

  it("writes a long rebuild in pieces so the page stays responsive", async () => {
    const term = new FakeTerminal();
    const screen = new TerminalScreen(term);
    const copy = new Uint8Array(3 * TERMINAL_REBUILD_CHUNK).fill(65);
    screen.redraw(5 * TERMINAL_REBUILD_CHUNK, false);
    screen.write(copy);
    term.parse();
    term.writes = [];
    const done = screen.rebuild(new Uint8Array(2 * TERMINAL_REBUILD_CHUNK + 1).fill(66), 3 * TERMINAL_REBUILD_CHUNK - 1);
    term.parse();
    await done;
    expect(term.writes).toEqual([0, ...Array(2).fill(TERMINAL_REBUILD_CHUNK), 1, ...Array(3).fill(TERMINAL_REBUILD_CHUNK)]);
  });

  it("gives up a rebuild whose page no longer ends where the copy starts", async () => {
    const term = new FakeTerminal();
    const screen = new TerminalScreen(term);
    screen.redraw(50, false);
    screen.write(text("abc"));
    const done = screen.rebuild(text("xyz"), 47);
    screen.redraw(90);
    screen.write(text("def"));
    // The redraw waited behind the rebuild, which found its page still fits.
    term.parse();
    await expect(done).resolves.toBeDefined();
    expect(term.screen).toBe("def");
    // A rebuild for a copy that started over is refused.
    const stale = screen.rebuild(text("xyz"), 47);
    term.parse();
    await expect(stale).rejects.toBeInstanceOf(StaleRebuild);
    expect(screen.rebuilding).toBe(false);
  });
});

describe("older output", () => {
  const top = {
    framed: true,
    loading: false,
    type: "normal" as const,
    viewportY: 0,
    length: 40,
    rows: 24,
    scrollback: TERMINAL_SCROLLBACK,
    copyStart: 5000,
    oldest: 0,
  };
  it("is offered at the top of the normal buffer when the Daemon keeps older output", () => {
    expect(olderOutput(top)).toBe("available");
    expect(olderOutput({ ...top, loading: true })).toBe("loading");
    expect(olderOutput({ ...top, viewportY: 3 })).toBe("none");
    expect(olderOutput({ ...top, type: "alternate" })).toBe("none");
    expect(olderOutput({ ...top, framed: false })).toBe("none");
    expect(olderOutput({ ...top, copyStart: null })).toBe("none");
    expect(olderOutput({ ...top, copyStart: 0 })).toBe("none");
    expect(olderOutput({ ...top, copyStart: 900, oldest: 900 })).toBe("none");
  });
  it("is offered when the scrollback dropped lines of the copy, until the ceiling", () => {
    const full = { ...top, copyStart: 0, length: TERMINAL_SCROLLBACK + 24 };
    expect(olderOutput(full)).toBe("available");
    const ceiling = { ...full, scrollback: TERMINAL_SCROLLBACK_CEILING, length: TERMINAL_SCROLLBACK_CEILING + 24 };
    expect(olderOutput(ceiling)).toBe("ceiling");
    expect(olderOutput({ ...ceiling, copyStart: 5000 })).toBe("ceiling");
    expect(olderOutput({ ...ceiling, length: 30000 - 10000, copyStart: 5000 })).toBe("available");
  });
});

describe("history page data", () => {
  it("decodes the page's bytes", () => {
    expect(Array.from(base64Bytes("AAH/"))).toEqual([0, 1, 255]);
  });
});
