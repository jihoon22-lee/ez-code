import { describe, expect, it } from "vitest";
import {
  applySummary,
  emptyMcpForm,
  joinCommandLine,
  matchesQuery,
  mcpFormFromDefinition,
  mcpPayload,
  mcpStatusMeta,
  parseSkillMarkdown,
  schemaFields,
  splitCommandLine,
  validateMcpForm,
  validateSkill,
} from "./extensions";

describe("splitCommandLine", () => {
  it("splits words, quotes and escapes without expansion", () => {
    expect(splitCommandLine(`npx -y "@scope/server pkg" --dir '/tmp/a b' $HOME a\\ b`).args).toEqual([
      "npx",
      "-y",
      "@scope/server pkg",
      "--dir",
      "/tmp/a b",
      "$HOME",
      "a b",
    ]);
    expect(splitCommandLine(`say "it\\"s" ''`).args).toEqual(["say", 'it"s', ""]);
    expect(splitCommandLine("  ").args).toEqual([]);
    expect(splitCommandLine(`echo "open`).error).toBeTruthy();
  });

  it("round-trips through joinCommandLine", () => {
    const args = ["python3", "-I", "/srv/my server.py", "it's", "", "--flag=a,b"];
    expect(splitCommandLine(joinCommandLine(args)).args).toEqual(args);
  });
});

describe("MCP form", () => {
  it("keeps stored secrets with null and sends new values", () => {
    const form = mcpFormFromDefinition("gh", { type: "local", command: ["gh-mcp", "--stdio"], environment: ["TOKEN", "OTHER"] });
    form.env[1].value = "new";
    form.env.push({ key: "ADDED", value: "x", stored: false });
    expect(mcpPayload(form)).toEqual({ type: "local", command: ["gh-mcp", "--stdio"], environment: { TOKEN: null, OTHER: "new", ADDED: "x" } });
    expect(validateMcpForm(form, false)).toEqual({});
  });

  it("validates names, commands, URLs and rows in Korean", () => {
    const form = { ...emptyMcpForm(), name: "bad/name" };
    const errors = validateMcpForm(form, true);
    expect(errors.name).toBeTruthy();
    expect(errors.command).toBeTruthy();
    const remote = { ...emptyMcpForm(), name: "remote", type: "remote" as const, url: "https://u:p@example.test/mcp", headers: [{ key: "Bad Header", value: "v", stored: false }] };
    const remoteErrors = validateMcpForm(remote, true);
    expect(remoteErrors.url).toContain("계정");
    expect(remoteErrors.row0).toBeTruthy();
    expect(mcpPayload({ ...remote, url: " https://example.test/mcp ", headers: [{ key: "Authorization", value: "Bearer x", stored: false }] })).toEqual({
      type: "remote",
      url: "https://example.test/mcp",
      headers: { Authorization: "Bearer x" },
    });
    expect(validateMcpForm({ ...emptyMcpForm(), name: "a", command: "x", env: [{ key: "K", value: "", stored: false }] }, true).row0).toBe("값을 입력하세요.");
  });
});

describe("skills", () => {
  it("parses a pasted SKILL.md", () => {
    const parsed = parseSkillMarkdown('---\nname: "release-notes"\ndescription: Writes notes: carefully\n---\n\n# Body\n');
    expect(parsed).toEqual({ name: "release-notes", description: "Writes notes: carefully", body: "# Body\n" });
    expect(parseSkillMarkdown("# Only body").body).toBe("# Only body");
  });

  it("validates name, description and size", () => {
    expect(validateSkill("Bad_Name", "", "", true)).toMatchObject({ name: expect.any(String), description: expect.any(String) });
    expect(validateSkill("good-name", "Does things", "body", true)).toEqual({});
    expect(validateSkill("good", "x", "a".repeat(64 * 1024 + 1), true).body).toBeTruthy();
  });
});

describe("display helpers", () => {
  it("maps nested MCP statuses", () => {
    expect(mcpStatusMeta("connected", true).label).toBe("연결됨");
    expect(mcpStatusMeta("needs_auth", true).tone).toBe("warning");
    expect(mcpStatusMeta("", true).label).toBe("적용 전");
    expect(mcpStatusMeta(undefined, false).label).toBe("Provider 꺼짐");
  });

  it("summarises tool input schemas", () => {
    expect(schemaFields({ type: "object", properties: { text: { type: "string", description: "t" }, ids: { type: "array", items: { type: "number" } }, mode: { enum: ["a"] } }, required: ["text"] })).toEqual([
      { name: "text", type: "string", required: true, description: "t" },
      { name: "ids", type: "number[]", required: false, description: undefined },
      { name: "mode", type: "enum", required: false, description: undefined },
    ]);
    expect(schemaFields(null)).toEqual([]);
  });

  it("filters and summarises apply results", () => {
    expect(matchesQuery({ name: "github", description: "Issues" }, "ISSUE")).toBe(true);
    expect(matchesQuery({ name: "github" }, "slack")).toBe(false);
    expect(applySummary({ state: "pending", message: "m" }, "스킬을").title).toContain("적용 대기");
    expect(applySummary({ state: "failed" }, "서버를").kind).toBe("error");
    expect(applySummary({ state: "live", message: "적용했습니다." }, "서버를").detail).toBeUndefined();
    expect(applySummary({ state: "live", message: "적용했습니다. 서버가 아직 시작 중입니다." }, "서버를").detail).toContain("시작 중");
  });
});
