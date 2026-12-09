import { describe, expect, it } from "vitest";
import { commandRefusal } from "./terminal-command";

describe("commandRefusal", () => {
  it("allows ordinary multi-line commands with tabs and non-ASCII text", () => {
    expect(commandRefusal("npm test\n\tgo vet ./...\necho '안녕'")).toBeUndefined();
    expect(commandRefusal("echo \"a; b\" && ls | wc -l")).toBeUndefined();
  });

  it.each([
    ["ESC", "echo \x1b[2Jx"],
    ["NUL", "ls\x00"],
    ["carriage return", "echo ok\rrm -rf x"],
    ["bell", "echo \x07"],
    ["DEL", "ls\x7f"],
    ["C1 CSI", "echo \u009b31m"],
    ["NEL", "ls\u0085rm x"],
    ["line separator", "ls rm x"],
    ["paragraph separator", "ls rm x"],
    ["bidi override", "echo ‮txt.sh"],
    ["bidi isolate", "echo ⁦x⁩"],
  ])("refuses %s", (_name, command) => {
    expect(commandRefusal(command)).toMatch(/제어 문자/);
  });
});
