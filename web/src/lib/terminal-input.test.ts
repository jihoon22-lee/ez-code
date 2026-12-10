import { describe, expect, it } from "vitest";
import {
  createTerminalInputQueue,
  splitTerminalInput,
  TERMINAL_INPUT_CHUNK,
  TERMINAL_INPUT_HIGH_WATER,
  TERMINAL_INPUT_LOST,
  terminalInputCloseMessage,
  type TerminalInputRoute,
} from "./terminal-input";

const encode = (text: string) => new TextEncoder().encode(text);
const decode = (bytes: Uint8Array) => new TextDecoder("utf-8", { fatal: true }).decode(bytes);
const join = (chunks: Uint8Array[]) => {
  const out = new Uint8Array(chunks.reduce((n, c) => n + c.length, 0));
  let at = 0;
  for (const c of chunks) {
    out.set(c, at);
    at += c.length;
  }
  return out;
};

class FakeSocket {
  readyState = 1;
  bufferedAmount = 0;
  sent: Uint8Array[] = [];
  peak = 0;
  send(data: Uint8Array) {
    if (this.readyState !== 1) throw new Error("not open");
    this.sent.push(data.slice());
    this.bufferedAmount += data.length;
    this.peak = Math.max(this.peak, this.bufferedAmount);
  }
}

describe("splitTerminalInput", () => {
  it("keeps every chunk within the limit and every character whole", () => {
    for (const text of [
      "가".repeat(20000), // 3-byte characters
      "🙂".repeat(9000), // 4-byte characters
      "a" + "한글🙂é".repeat(5000),
    ]) {
      const bytes = encode(text);
      const chunks = splitTerminalInput(bytes);
      expect(chunks.length).toBeGreaterThan(1);
      for (const chunk of chunks) {
        expect(chunk.length).toBeLessThanOrEqual(TERMINAL_INPUT_CHUNK);
        expect(() => decode(chunk)).not.toThrow();
      }
      expect(join(chunks)).toEqual(bytes);
    }
  });

  it("moves a cut that would split a character back to where the character starts", () => {
    // Korean straddles the 16 KiB boundary: 16383 ASCII bytes, then 3 bytes.
    const bytes = encode("x".repeat(TERMINAL_INPUT_CHUNK - 1) + "가나");
    const chunks = splitTerminalInput(bytes);
    expect(chunks.map((c) => c.length)).toEqual([TERMINAL_INPUT_CHUNK - 1, 6]);
    // An emoji straddling it by one byte.
    const emoji = encode("x".repeat(TERMINAL_INPUT_CHUNK - 3) + "🙂");
    expect(splitTerminalInput(emoji).map((c) => c.length)).toEqual([TERMINAL_INPUT_CHUNK - 3, 4]);
    // Exactly at the limit: no cut is needed.
    expect(splitTerminalInput(encode("x".repeat(TERMINAL_INPUT_CHUNK - 2) + "é")).length).toBe(1);
  });

  it("still keeps every byte of input that is not UTF-8", () => {
    const bytes = new Uint8Array(40000).fill(0x80);
    const chunks = splitTerminalInput(bytes);
    expect(join(chunks)).toEqual(bytes);
    expect(chunks.every((c) => c.length > 0 && c.length <= TERMINAL_INPUT_CHUNK)).toBe(true);
  });
});

describe("createTerminalInputQueue", () => {
  it("sends a 1 MiB paste over the socket in order, waiting while it is backed up", async () => {
    const socket = new FakeSocket();
    let waits = 0;
    const queue = createTerminalInputQueue({
      route: () => ({ socket }),
      onError: (message) => expect.unreachable(message),
      // The network takes 64 KiB each time the queue waits.
      sleep: async () => {
        waits++;
        socket.bufferedAmount = Math.max(0, socket.bufferedAmount - 64 * 1024);
      },
    });
    const paste = "붙여넣기 paste 🙂\n".repeat(50000);
    queue.write(paste);
    queue.write("ls\n"); // typed while the paste is still going
    await queue.idle();
    expect(waits).toBeGreaterThan(0);
    expect(socket.sent.every((c) => c.length <= TERMINAL_INPUT_CHUNK)).toBe(true);
    expect(socket.peak).toBeLessThanOrEqual(TERMINAL_INPUT_HIGH_WATER + TERMINAL_INPUT_CHUNK);
    expect(decode(join(socket.sent))).toBe(paste + "ls\n");
  });

  it("does not send while the socket holds more than the threshold", async () => {
    const socket = new FakeSocket();
    socket.bufferedAmount = TERMINAL_INPUT_HIGH_WATER + 1;
    let release!: () => void;
    const drained = new Promise<void>((resolve) => (release = resolve));
    const queue = createTerminalInputQueue({
      route: () => ({ socket }),
      onError: (message) => expect.unreachable(message),
      sleep: () => drained,
    });
    queue.write("a");
    await Promise.resolve();
    expect(socket.sent).toHaveLength(0);
    socket.bufferedAmount = 0;
    release();
    await queue.idle();
    expect(decode(join(socket.sent))).toBe("a");
  });

  it("posts chunks one after another and keeps later input behind them", async () => {
    const posted: string[] = [];
    const pending: (() => void)[] = [];
    const queue = createTerminalInputQueue({
      route: () => ({
        post: (chunk) =>
          new Promise<void>((resolve) => {
            posted.push(decode(chunk));
            pending.push(resolve);
          }),
      }),
      onError: (message) => expect.unreachable(message),
    });
    queue.write("가".repeat(6000)); // 18000 bytes: two chunks
    queue.write("b");
    await Promise.resolve();
    expect(posted).toHaveLength(1); // the second waits for the first to settle
    while (pending.length) {
      pending.shift()!();
      await new Promise((resolve) => setTimeout(resolve));
    }
    await queue.idle();
    expect(posted.join("")).toBe("가".repeat(6000) + "b");
    expect(posted.map((p) => encode(p).length)).toEqual([16383, 18000 - 16383, 1]);
  });

  it("reports a failed post with its reason and drops the rest instead of leaving a hole", async () => {
    const errors: string[] = [];
    const posted: string[] = [];
    let calls = 0;
    let fail = true;
    const queue = createTerminalInputQueue({
      route: () => ({
        post: async (chunk) => {
          calls++;
          if (fail && calls === 2) throw new Error("터미널이 입력을 받지 않습니다.");
          posted.push(decode(chunk));
        },
      }),
      onError: (message) => errors.push(message),
    });
    queue.write("x".repeat(TERMINAL_INPUT_CHUNK * 3));
    await queue.idle();
    expect(errors).toEqual(["터미널이 입력을 받지 않습니다."]);
    expect(posted).toHaveLength(1);
    // Input written after the failure is sent normally.
    fail = false;
    queue.write("y");
    await queue.idle();
    expect(posted.at(-1)).toBe("y");
    expect(errors).toHaveLength(1);
  });

  it("does not finish a paste over another route when the socket that carried its start is gone", async () => {
    const socket = new FakeSocket();
    const posted: Uint8Array[] = [];
    const errors: string[] = [];
    let route: TerminalInputRoute = { socket };
    let backedUp = true;
    const queue = createTerminalInputQueue({
      route: () => route,
      onError: (message) => errors.push(message),
      sleep: async () => {
        // The socket closes while the queue waits for it to drain.
        if (backedUp) {
          backedUp = false;
          socket.readyState = 3;
          route = { post: async (chunk) => void posted.push(chunk) };
        }
      },
      highWater: TERMINAL_INPUT_CHUNK,
    });
    queue.write("z".repeat(TERMINAL_INPUT_CHUNK * 4));
    await queue.idle();
    expect(socket.sent).toHaveLength(2);
    expect(posted).toHaveLength(0);
    expect(errors).toEqual([TERMINAL_INPUT_LOST]);
  });

  it("reports a socket lost with input still in it, and a refusal from the Daemon", async () => {
    const socket = new FakeSocket();
    const errors: string[] = [];
    const queue = createTerminalInputQueue({ route: () => ({ socket }), onError: (m) => errors.push(m) });
    queue.write("echo hi\n");
    await queue.idle();
    socket.bufferedAmount = 0;
    queue.lost(socket); // everything had left: nothing to report
    expect(errors).toEqual([]);
    socket.bufferedAmount = 3;
    queue.lost(socket);
    expect(errors).toEqual([TERMINAL_INPUT_LOST]);
    queue.lost(socket, terminalInputCloseMessage(1013, "터미널이 입력을 읽지 않아 연결을 닫았습니다"));
    expect(errors.at(-1)).toBe("터미널이 입력을 읽지 않아 연결을 닫았습니다");
  });

  it("stays quiet after it is disposed", async () => {
    const errors: string[] = [];
    const socket = new FakeSocket();
    const queue = createTerminalInputQueue({ route: () => ({ socket }), onError: (m) => errors.push(m) });
    queue.dispose();
    queue.write("a");
    queue.lost(socket, "x");
    await queue.idle();
    expect(socket.sent).toHaveLength(0);
    expect(errors).toEqual([]);
  });
});

describe("terminalInputCloseMessage", () => {
  it("explains closes that are about input and ignores the rest", () => {
    expect(terminalInputCloseMessage(1009, "read limited at 65537 bytes")).toContain("16 KiB");
    expect(terminalInputCloseMessage(1013, "")).toContain("입력");
    expect(terminalInputCloseMessage(1011, "터미널 입력을 전달하지 못했습니다")).toBe("터미널 입력을 전달하지 못했습니다");
    expect(terminalInputCloseMessage(1000, "terminal exited")).toBeNull();
    expect(terminalInputCloseMessage(1006, "")).toBeNull();
  });
});
