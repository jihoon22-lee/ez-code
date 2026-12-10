import { describe, expect, it } from "vitest";
import { splitSlashCommand } from "./slash-command";

describe("splitSlashCommand", () => {
  it("reads the command name up to the first whitespace", () => {
    expect(splitSlashCommand("/compact")).toEqual({ name: "compact", args: "" });
    expect(splitSlashCommand("/review src/app.ts")).toEqual({ name: "review", args: "src/app.ts" });
  });

  it("keeps line breaks and indentation of the argument", () => {
    expect(splitSlashCommand("/review\nline1\n  indented")).toEqual({ name: "review", args: "line1\n  indented" });
    expect(splitSlashCommand("/review 다음 코드를 봐줘:\n\n    if (a) {\n\tb();\n    }")).toEqual({
      name: "review",
      args: "다음 코드를 봐줘:\n\n    if (a) {\n\tb();\n    }",
    });
  });

  it("keeps runs of spaces inside the argument", () => {
    expect(splitSlashCommand("/say a  b   c")).toEqual({ name: "say", args: "a  b   c" });
  });

  it("drops only the separator: spaces before the argument, or the first line break", () => {
    expect(splitSlashCommand("/say    hello")).toEqual({ name: "say", args: "hello" });
    expect(splitSlashCommand("/review \n    indented first line")).toEqual({ name: "review", args: "    indented first line" });
    expect(splitSlashCommand("/review\r\ncrlf")).toEqual({ name: "review", args: "crlf" });
  });

  it("is not a command without a leading slash", () => {
    expect(splitSlashCommand("review this")).toBeNull();
  });
});
