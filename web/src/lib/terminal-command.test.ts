import { describe, expect, it } from "vitest";
import { commandRefusal, normalizeCommand } from "./terminal-command";

describe("commandRefusal", () => {
  it("allows ordinary multi-line commands and non-ASCII text", () => {
    expect(commandRefusal("npm test\ngo vet ./...\necho '안녕'")).toBeUndefined();
    expect(commandRefusal("echo \"a; b\" && ls | wc -l")).toBeUndefined();
  });

  it.each([
    ["ESC", "echo \x1b[2Jx"],
    ["NUL", "ls\x00"],
    ["carriage return", "echo ok\rrm -rf x"],
    ["bell", "echo \x07"],
    ["Tab", "git\tstatus"],
    ["DEL", "ls\x7f"],
    ["C1 CSI", "echo \u009b31m"],
    ["NEL", "ls\u0085rm x"],
    ["line separator", "ls\u2028rm x"],
    ["paragraph separator", "ls\u2029rm x"],
    ["zero-width space", "ls\u200b-la"],
    ["zero-width joiner", "ls\u200d-la"],
    ["left-to-right mark", "echo \u200e"],
    ["right-to-left mark", "echo \u200f"],
    ["Arabic letter mark", "echo \u061c"],
    ["word joiner", "ls\u2060-la"],
    ["soft hyphen", "ls\u00ad-la"],
    ["BOM", "\ufeffls"],
    ["bidi override", "echo \u202etxt.sh"],
    ["bidi isolate", "echo \u2066x\u2069"],
  ])("refuses %s and says nothing was run", (_name, command) => {
    const reason = commandRefusal(command);
    expect(reason).toMatch(/보이지 않는 문자/);
    expect(reason).toMatch(/아무것도 실행하지 않았습니다/);
  });
});

describe("normalizeCommand", () => {
  it("turns CRLF into LF so a pasted Windows snippet runs", () => {
    const text = normalizeCommand("npm ci\r\nnpm test\r\n");
    expect(text).toBe("npm ci\nnpm test\n");
    expect(commandRefusal(text)).toBeUndefined();
  });

  it("leaves a lone carriage return for the refusal", () => {
    expect(commandRefusal(normalizeCommand("echo a\rrm x"))).toBeDefined();
  });
});
