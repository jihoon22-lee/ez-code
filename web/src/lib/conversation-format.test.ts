import { describe, expect, test } from "vitest";
import fixtureSource from "./export-fixture/conversation.json?raw";
import expectedPlain from "./export-fixture/expected.md?raw";
import expectedTools from "./export-fixture/expected-tools.md?raw";
import {
  balanceMarkdown,
  conversationDocument,
  UNFINISHED,
  exportFilename,
  fenced,
  inlineCode,
  isExportableTurn,
  isInterruptPart,
  markdownToPlainText,
  partFailed,
  turnMarkdown,
  turnPlainText,
  turnsMarkdown,
  turnsPlainText,
  type DocumentMeta,
  type SurfaceSummary,
} from "./conversation-format";
import { groupMessagesIntoTurns, type GroupedTurn } from "./turn-grouping";
import type { Message } from "./types";

const fixture = JSON.parse(fixtureSource) as {
  workspaceDir: string;
  meta: DocumentMeta;
  surfaces: SurfaceSummary[];
  messages: Message[];
};
const utc = (ms: number) => new Date(ms).toISOString().slice(0, 16).replace("T", " ");
const turns = groupMessagesIntoTurns(fixture.messages);
const opts = { workspaceDir: fixture.workspaceDir, surfaces: fixture.surfaces, formatTime: utc };
fixture.meta.zone = "UTC+00:00";

function assistant(text: string, parts?: Message["parts"]): GroupedTurn {
  return groupMessagesIntoTurns([{ id: "a1", role: "assistant", text, parts }])[0];
}

describe("conversation document (shared golden fixture with the Daemon)", () => {
  test("matches the Markdown export without tools", () => {
    expect(conversationDocument(fixture.meta, turns, opts)).toBe(expectedPlain);
  });

  test("matches the Markdown export with tool steps", () => {
    expect(conversationDocument(fixture.meta, turns, { ...opts, tools: true })).toBe(expectedTools);
  });

  test("leaves out reasoning and UI chrome", () => {
    const doc = conversationDocument(fixture.meta, turns, { ...opts, tools: true });
    expect(doc).not.toContain("사용자는 설치 절차를 원한다");
    expect(doc).not.toMatch(/&amp;|&lt;|&gt;|&quot;/);
    expect(doc).not.toMatch(/^복사$|실행 중|Diff 열기|파일 열기/m);
    expect(doc).not.toContain("/work/demo");
  });

  test("notes older messages left out by the cap", () => {
    const doc = conversationDocument({ ...fixture.meta, omittedOlder: 5000 }, [], opts);
    expect(doc).toContain("> 최근 메시지 5,000개만 포함했습니다. 이전 기록은 생략되었습니다.");
  });
});

describe("single turn", () => {
  test("Markdown copy is the turn's source text without a heading", () => {
    const md = turnMarkdown(turns[1], opts);
    expect(md.startsWith("먼저 README를 읽어 볼게요 🔍\n\n## 설치 절차")).toBe(true);
    expect(md).toContain("   ```bash\n   pnpm install\n   ```");
    expect(md).not.toContain("**도구**");
  });

  test("tool steps are interleaved at the text offsets", () => {
    const md = turnMarkdown(turns[1], { ...opts, tools: true });
    const read = md.indexOf("`read`");
    expect(read).toBeGreaterThan(md.indexOf("🔍"));
    expect(read).toBeLessThan(md.indexOf("## 설치 절차"));
    expect(md.indexOf("`edit`")).toBeLessThan(md.indexOf("설정 파일도 고쳤습니다"));
  });

  test("plain text drops Markdown markers but keeps code, lists and tables readable", () => {
    const text = turnPlainText(turns[1], opts);
    expect(text).toBe(
      [
        "먼저 README를 읽어 볼게요 🔍",
        "",
        "설치 절차",
        "",
        "1. 의존성 설치",
        "   pnpm install",
        "2. 빌드",
        "   - make build",
        "   - 결과: bin/ez-code",
        "",
        "단계 | 명령",
        "설치 | pnpm install",
        "빌드 | make build",
        "",
        "> 참고: 관리자 권한이 필요 없습니다. 자세한 내용은 문서 (https://example.com/docs)를 보세요.",
        "",
        "설정 파일도 고쳤습니다 ✅ config/app.json을 확인하세요.",
      ].join("\n"),
    );
  });

  test("user turn plain text lists attachments by name", () => {
    expect(turnPlainText(turns[0], opts)).toBe(
      "README의 설치 절차를 정리해 줘 🙏\n`make install` 대신 쓸 방법도 알려 줘.\n\n첨부: README.md",
    );
  });

  test("a stopped reply reads 중단됨, not as an error and without naming who stopped it", () => {
    const stop = (name: string) =>
      assistant("작업 중", [
        { id: "body", kind: "text", end: 4 },
        { id: "error", kind: "error", name, detail: "Step interrupted", error: "Step interrupted" },
      ]);
    for (const name of ["aborted", "MessageAbortedError"]) {
      expect(turnMarkdown(stop(name))).toBe("작업 중\n\n> **중단됨** 응답이 끝나기 전에 멈췄습니다");
      expect(turnMarkdown(stop(name), { tools: true })).toBe("작업 중\n\n> **중단됨** 응답이 끝나기 전에 멈췄습니다");
      expect(turnPlainText(stop(name))).toBe("작업 중\n\n> 중단됨 응답이 끝나기 전에 멈췄습니다");
    }
    // Exact names only: any other error stays an error.
    for (const name of ["provider_error", "AbortedByProvider", "aborted_tool", ""]) {
      expect(turnMarkdown(stop(name))).toContain("> **오류** ");
      expect(turnMarkdown(stop(name))).toContain("Step interrupted");
    }
    expect(isInterruptPart({ id: "e", kind: "error", name: "aborted" })).toBe(true);
    // A tool that failed with the same words is a failed tool, not a stop.
    const tool = { id: "t", kind: "tool", name: "aborted", status: "error", error: "Step interrupted" };
    expect(isInterruptPart(tool)).toBe(false);
    expect(turnMarkdown(assistant("", [tool]), { tools: true })).toContain("오류: Step interrupted");
  });

  test("the transcript counts a stop as no failure, and every real error as one", () => {
    const stopped = { id: "error", kind: "error", name: "aborted", detail: "Step interrupted", error: "Step interrupted" };
    expect(partFailed(stopped)).toBe(false);
    expect(partFailed({ ...stopped, name: "MessageAbortedError" })).toBe(false);
    expect(partFailed({ ...stopped, name: "provider_error" })).toBe(true);
    expect(partFailed({ id: "e", kind: "error" })).toBe(true);
    expect(partFailed({ id: "t", kind: "tool", name: "aborted", status: "error", error: "Step interrupted" })).toBe(true);
    expect(partFailed({ id: "t", kind: "tool", name: "bash", status: "failed" })).toBe(true);
    expect(partFailed({ id: "t", kind: "tool", name: "bash", status: "completed" })).toBe(false);
  });

  test("a streaming turn copies the text on screen", () => {
    const live = assistant("부분 응답", [{ id: "t", kind: "text", end: 2 }]);
    expect(turnMarkdown(live)).toBe("부분\n\n응답");
    expect(turnMarkdown(assistant("아직 진행 중인 문장"))).toBe("아직 진행 중인 문장");
  });
});

describe("ranges", () => {
  test("Markdown sections carry role headings and times", () => {
    const md = turnsMarkdown(turns.slice(2, 4), opts);
    expect(md).toBe("## 사용자 · 2025-12-09 06:01\n\n고마워요 & <감사> 합니다\n\n## 어시스턴트 (demo/demo) · 2025-12-09 06:01\n\n천만에요! 😀\n\n> **오류** provider_error: rate limited\n\n> 생성된 화면 · 표: 설치 요약");
  });

  test("plain text sections start with the heading line", () => {
    expect(turnsPlainText(turns.slice(2, 4), opts)).toBe(
      "사용자 · 2025-12-09 06:01\n고마워요 & <감사> 합니다\n\n어시스턴트 (demo/demo) · 2025-12-09 06:01\n천만에요! 😀\n\n> 오류 provider_error: rate limited\n\n> 생성된 화면 · 표: 설치 요약",
    );
  });

  test("shell-only turns appear only with tool steps", () => {
    const shell = groupMessagesIntoTurns([
      { id: "u", role: "user", text: "hi" },
      { id: "e", role: "event", text: "", parts: [{ id: "e", kind: "shell", name: "ls", output: "a" }] },
    ]);
    expect(turnsMarkdown(shell)).toBe("## 사용자\n\nhi");
    expect(turnsMarkdown(shell, { tools: true })).toContain("## 어시스턴트\n\n> **셸** `ls` · 완료");
  });

  test("undelivered prompts are not exportable", () => {
    const user = (m: Partial<Message>) => groupMessagesIntoTurns([{ id: "u", role: "user", text: "x", ...m }])[0];
    expect(isExportableTurn(user({}))).toBe(true);
    expect(isExportableTurn(user({ pending: "accepted" }))).toBe(true);
    expect(isExportableTurn(user({ pending: "accepted", pendingStale: true }))).toBe(false);
    expect(isExportableTurn(user({ pending: "failed" }))).toBe(false);
    expect(isExportableTurn(user({ pending: "sending" }))).toBe(false);
    expect(isExportableTurn(assistant("y"))).toBe(true);
  });
});

describe("Markdown helpers", () => {
  test("an unclosed fence or a line-initial HTML comment stays inside its message", () => {
    expect(balanceMarkdown("a\n```python\nx = 1")).toBe("a\n```python\nx = 1\n```");
    expect(balanceMarkdown("~~~~\n```\nstill code")).toBe("~~~~\n```\nstill code\n~~~~");
    expect(balanceMarkdown("```\ncode\n```\n<!-- note")).toBe("```\ncode\n```\n\\<!-- note");
    expect(balanceMarkdown("```\n<!-- in code\n```")).toBe("```\n<!-- in code\n```");
    expect(balanceMarkdown("``` a`b\nnot a fence")).toBe("``` a`b\nnot a fence");
    // The closer goes into the opener's container: a list item keeps its indent, a quote its markers.
    expect(balanceMarkdown("1. 설치\n   ```bash\n   pnpm install")).toBe("1. 설치\n   ```bash\n   pnpm install\n   ```");
    expect(balanceMarkdown("> 예시\n> > ~~~\n> > x")).toBe("> 예시\n> > ~~~\n> > x\n> > ~~~");
    // A quote that ended took its fence with it; a shorter closer does not close; a longer one does.
    expect(balanceMarkdown("> ```\n> x\n\nafter")).toBe("> ```\n> x\n\nafter");
    expect(balanceMarkdown("~~~~\nx\n~~~")).toBe("~~~~\nx\n~~~\n~~~~");
    expect(balanceMarkdown("```\nx\n`````")).toBe("```\nx\n`````");
    // Inside a top-level fence a quoted line is code, not a closer.
    expect(balanceMarkdown("```\n> ```\nx")).toBe("```\n> ```\nx\n```");
    const doc = conversationDocument(fixture.meta, turns, opts);
    expect(doc).toContain("```python\nprint('unfinished')\n```\n\n## 사용자");
    expect(doc).toContain("   pnpm install\n   ```\n\n## 사용자");
    expect(doc).toContain("> x = 1\n> ```\n\n> **하위 작업**");
  });

  test("durations round half up, carriage returns become line breaks, long lines say they were cut", () => {
    const doc = conversationDocument(fixture.meta, turns, { ...opts, tools: true });
    expect(doc).toContain("`bash` · 완료 · 1.3s");
    expect(doc).toContain("> 10%\n> 20%\n> 100%");
    expect(doc).toContain("> ```\n> … 이후 생략");
    expect(doc).toContain("입력: `echo a\u3000 b`");
  });

  test("a document whose last reply has no finish reason says so", () => {
    expect(conversationDocument(fixture.meta, turns, opts).trimEnd().endsWith(UNFINISHED)).toBe(true);
    const done = turns.slice(0, 4);
    expect(conversationDocument(fixture.meta, done, opts)).not.toContain(UNFINISHED);
    expect(conversationDocument({ ...fixture.meta, running: true }, done, opts)).toContain(UNFINISHED);
  });

  test("fences outgrow backtick runs in the body", () => {
    expect(fenced("a\n```\nb")).toBe("````\na\n```\nb\n````");
    expect(fenced("x", "diff")).toBe("```diff\nx\n```");
  });

  test("inline code survives backticks and newlines", () => {
    expect(inlineCode("ls")).toBe("`ls`");
    expect(inlineCode("a `b` c")).toBe("`` a `b` c ``");
    expect(inlineCode("one\ntwo")).toBe("`one two`");
  });

  test("plain text of nested lists, fences in lists and Korean emphasis", () => {
    const md = "- 하나\n  - 둘\n    ```go\n    x := 1\n    ```\n- **방법 3 (반복문)**이 가장 빠름\n\n1. a\n2. b";
    expect(markdownToPlainText(md)).toBe("- 하나\n  - 둘\n    x := 1\n- 방법 3 (반복문)이 가장 빠름\n\n1. a\n2. b");
  });

  test("plain text decodes entities instead of leaking them", () => {
    expect(markdownToPlainText("a &amp; b &lt;c&gt; `<d>`")).toBe("a & b <c> <d>");
  });

  test("bare links are not repeated", () => {
    expect(markdownToPlainText("see https://example.com now")).toBe("see https://example.com now");
  });
});

describe("export filename", () => {
  const at = new Date(2026, 11, 9, 14, 3).getTime();

  test("keeps Korean titles and stamps the local time", () => {
    expect(exportFilename("설치 절차 정리", at)).toBe("설치 절차 정리-20261209-1403.md");
  });

  test("removes path separators, reserved characters and control characters", () => {
    expect(exportFilename("../a/b:c*?\u0007 \"d\"", at, "json")).toBe("a b c d-20261209-1403.json");
    expect(exportFilename("   ", at)).toBe("대화-20261209-1403.md");
    // 180 UTF-8 bytes at most, cut on a character boundary (filesystems allow 255).
    expect(exportFilename("가".repeat(200), at)).toBe(`${"가".repeat(60)}-20261209-1403.md`);
    expect(exportFilename("😀".repeat(50), at)).toBe(`${"😀".repeat(45)}-20261209-1403.md`);
    expect(exportFilename("전각\u3000공백", at)).toBe("전각\u3000공백-20261209-1403.md");
  });
});
