import { describe, expect, it } from "vitest";
import {
  applySummary,
  emptyMcpForm,
  formatFetchedAt,
  MASK,
  joinCommandLine,
  matchesQuery,
  mcpFormFromDefinition,
  mcpPayload,
  mcpStatusMeta,
  parseSkillMarkdown,
  skillPathLabel,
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

  it("reports edge cases instead of guessing", () => {
    expect(splitCommandLine(`run 'unclosed`).error).toBeTruthy();
    expect(splitCommandLine(`run tail\\`).error).toContain("\\");
    expect(splitCommandLine(`run tail\\\\`).args).toEqual(["run", "tail\\"]);
    expect(splitCommandLine(`say "a 'b' c"`).args).toEqual(["say", "a 'b' c"]);
    expect(splitCommandLine(`say 'a "b" c'`).args).toEqual(["say", 'a "b" c']);
    expect(splitCommandLine(`say "line\nnext"`).args).toEqual(["say", "line\nnext"]);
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

describe("MCP form with stored secrets", () => {
  const remote = () =>
    mcpFormFromDefinition("api", { type: "remote", url: `https://mcp.example.test/mcp?api_key=${MASK}&x=${MASK}`, headers: ["Authorization"] });

  it("keeps a masked URL as is so the Daemon keeps the stored values", () => {
    const form = remote();
    expect(validateMcpForm(form, false)).toEqual({});
    expect(mcpPayload(form)).toEqual({ type: "remote", url: `https://mcp.example.test/mcp?api_key=${MASK}&x=${MASK}`, headers: { Authorization: null } });
    // Replacing one value and clearing another stays valid.
    expect(validateMcpForm({ ...form, url: `https://mcp.example.test/mcp?api_key=NEW` }, false)).toEqual({});
  });

  it("requires re-entry when the destination changes", () => {
    const moved = { ...remote(), url: `https://other.example.test/mcp?api_key=${MASK}` };
    const errors = validateMcpForm(moved, false);
    expect(errors.url).toContain("서버 주소가 바뀌어");
    expect(errors.row0).toContain("다시 입력");
    expect(validateMcpForm({ ...remote(), url: "https://other.example.test/mcp", headers: [{ key: "Authorization", value: "Bearer t", stored: true }] }, false)).toEqual({});
    const local = mcpFormFromDefinition("gh", { type: "local", command: ["gh-mcp"], environment: ["TOKEN"] });
    expect(validateMcpForm({ ...local, command: "other-mcp" }, false).row0).toContain("실행 명령이 바뀌어");
    expect(validateMcpForm({ ...local, command: "gh-mcp" }, false)).toEqual({});
    // The launcher alone is not the destination: a new package asks again.
    const npx = mcpFormFromDefinition("pkg", { type: "local", command: ["npx", "-y", "@good/server"], environment: ["TOKEN"] });
    expect(validateMcpForm({ ...npx, command: "npx -y @other/pkg" }, false).row0).toContain("실행 명령이 바뀌어");
    expect(validateMcpForm(npx, false)).toEqual({});
  });

  it("never lets the mask become a value", () => {
    expect(validateMcpForm({ ...emptyMcpForm(), name: "n", type: "remote", url: `https://h.test/mcp?k=${MASK}` }, true).url).toBeTruthy();
    expect(validateMcpForm({ ...remote(), url: `https://mcp.example.test/${MASK}/mcp?api_key=${MASK}` }, false).url).toBeTruthy();
    const form = remote();
    form.headers[0].value = `Bearer ${MASK}`;
    expect(validateMcpForm(form, false).row0).toContain(MASK);
  });
});

describe("skills", () => {
  it("parses a pasted SKILL.md", () => {
    const parsed = parseSkillMarkdown('---\nname: "release-notes"\ndescription: Writes notes: carefully\n---\n\n# Body\n');
    expect(parsed).toEqual({ name: "release-notes", description: "Writes notes: carefully", body: "# Body\n" });
    expect(parseSkillMarkdown("# Only body").body).toBe("# Only body");
  });

  it("accepts a BOM, leading blank lines and YAML block scalars", () => {
    expect(parseSkillMarkdown("\uFEFF\n\n---\nname: a\ndescription: d\n---\nbody")).toEqual({ name: "a", description: "d", body: "body" });
    expect(parseSkillMarkdown("---\nname: a\ndescription: >-\n  Folded over\n  two lines\nlicense: MIT\n---\nbody").description).toBe("Folded over two lines");
    expect(parseSkillMarkdown("---\nname: a\ndescription: |\n  line one\n  line two\n---\nbody").description).toBe("line one\nline two");
    expect(parseSkillMarkdown("---\nname: a\ndescription: starts here\n  and continues\n---\n").description).toBe("starts here and continues");
    expect(parseSkillMarkdown(`---\ndescription: "Use \\_this\\_ \\"well\\""\n---\n`).description).toBe('Use _this_ "well"');
    expect(parseSkillMarkdown("---\r\nname: a\r\ndescription: 'it''s'\r\n---\r\nbody").description).toBe("it's");
  });

  it("flags a multi-line description from a literal block", () => {
    const parsed = parseSkillMarkdown("---\nname: a\ndescription: |\n  one\n  two\n---\n");
    expect(validateSkill("a", parsed.description ?? "", parsed.body, true).description).toContain("한 줄");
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

  it("shortens skill paths", () => {
    expect(skillPathLabel("/tmp/x/profiles/p/config/opencode/skills/release-notes/SKILL.md")).toBe("skills/release-notes/SKILL.md");
    expect(skillPathLabel("/opt/builtin/notes.md")).toBe("builtin/notes.md");
  });

  it("formats fetch times", () => {
    const now = 1_700_000_000_000;
    expect(formatFetchedAt(now - 3_000, now)).toBe("방금");
    expect(formatFetchedAt(now - 30_000, now)).toBe("30초 전");
    expect(formatFetchedAt(now - 5 * 60_000, now)).toBe("5분 전");
    expect(formatFetchedAt(now + 5_000, now)).toBe("방금");
    expect(formatFetchedAt(now - 3 * 3_600_000, now)).toMatch(/\d/);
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
