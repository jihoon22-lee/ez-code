import { describe, expect, test } from "vitest";
import fixtureSource from "./export-fixture/conversation.json?raw";
import expectedPlain from "./export-fixture/expected.md?raw";
import expectedTools from "./export-fixture/expected-tools.md?raw";
import {
  attachmentName,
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
  stoppedCall,
  stoppedCalls,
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
      "README의 설치 절차를 정리해 줘 🙏\n`make install` 대신 쓸 방법도 알려 줘.\n\n첨부: README.md, 고정 메모",
    );
  });

  test("names what ez-code sent along by what it is, and a file of the user's by its path", () => {
    const named = (name: string) => attachmentName({ id: "p1", kind: "file", name }, "/w");
    expect([named("project-notes.md"), named("role-instructions.md"), named("docs/project-notes.md"), named("/w/a.md")]).toEqual(["고정 메모", "역할 지침", "docs/project-notes.md", "a.md"]);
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

  // What the pinned versions send for the call that ran when its reply was
  // stopped (journey step o) or cut (journey step m): Native closes it as an
  // error and puts the stop part after it, in the same message.
  const stopPart = { id: "error", kind: "error", name: "aborted", detail: "Step interrupted", error: "Step interrupted" };
  const closed243 = {
    id: "t2",
    kind: "tool",
    name: "shell",
    status: "error",
    input: { command: "echo started; sleep 300" },
    detail: "echo started; sleep 300\nstarted\n\n[full output saved to /srv/x/sh_1.out]\n\nCommand interrupted by the user (shell ID: sh_1).",
    error: "started\n\n[full output saved to /srv/x/sh_1.out]\n\nCommand interrupted by the user (shell ID: sh_1).",
  };
  const closedEmpty = { ...closed243, id: "t3", error: "[no output; output file: /srv/x/sh_2.out]\n\nCommand interrupted by the user (shell ID: sh_2)." };
  const closed225 = { id: "t4", kind: "tool", name: "write", status: "error", detail: "Tool execution interrupted", error: "Tool execution interrupted" };
  const failed = { id: "t1", kind: "tool", name: "bash", status: "error", error: "exit status 2", input: { command: "make lint" } };
  const reply = (parts: Message["parts"], text = ""): Message => ({ id: "a1", role: "assistant", text, parts });

  test("the call that ran when its reply was stopped is that call, and nothing else is", () => {
    for (const call of [closed243, closedEmpty, closed225]) {
      expect(stoppedCall(reply([call, stopPart]))).toBe(call);
      // An earlier failed call of the same message stays a failure.
      expect(stoppedCall(reply([failed, call, stopPart]))).toBe(call);
    }
    // A failed call followed by more of the reply had ended before the stop.
    expect(stoppedCall(reply([failed, { id: "x", kind: "text", end: 4 }, stopPart], "실패함"))).toBeUndefined();
    expect(stoppedCall(reply([failed, { id: "r", kind: "reasoning", detail: "…" }, stopPart]))).toBeUndefined();
    expect(stoppedCall(reply([failed, { id: "ok", kind: "tool", name: "read", status: "completed" }, stopPart]))).toBeUndefined();
    // A reply that was neither stopped nor cut keeps its failure.
    expect(stoppedCall(reply([closed243]))).toBeUndefined();
    // Without the stop part nothing says the call ran at the stop: a run cut
    // with a call Native left open beside a failed one keeps the failure.
    expect(stoppedCall(reply([{ ...closed225, status: "running", error: undefined }, failed]))).toBeUndefined();
    // A call that ended well is not a stopped one.
    expect(stoppedCall(reply([{ id: "ok", kind: "tool", name: "read", status: "completed" }, stopPart]))).toBeUndefined();
  });

  test("a turn's stopped call reads as stopped, or as unfinished when the run was cut, in its last message only", () => {
    const earlier: Message = { id: "m1", role: "assistant", text: "", parts: [failed] };
    const last: Message = { id: "m2", role: "assistant", text: "", parts: [closed243, stopPart] };
    const [turn] = groupMessagesIntoTurns([earlier, last]);
    expect([...stoppedCalls(turn, false)]).toEqual([["m2:t2", "stopped"]]);
    expect([...stoppedCalls(turn, true)]).toEqual([["m2:t2", "cut"]]);
    // The cut reaches only the message the run ended in.
    const stoppedEarlier: Message = { id: "m1", role: "assistant", text: "", parts: [closed225, stopPart] };
    const [both] = groupMessagesIntoTurns([stoppedEarlier, last]);
    expect([...stoppedCalls(both, true)]).toEqual([["m1:t4", "stopped"], ["m2:t2", "cut"]]);
  });

  test("a call Native closed before its process was gone did not finish, though nothing closed the reply", () => {
    const calls = (message: Partial<Message>, cut: boolean, live = false) =>
      [...stoppedCalls(groupMessagesIntoTurns([{ id: "m1", role: "assistant", text: "", ...message }])[0]!, cut, live)];
    for (const call of [closed225, closed243, closedEmpty]) {
      expect(calls({ parts: [failed, call] }, true)).toEqual([[`m1:${call.id}`, "cut"]]);
      // Once another run has followed, it reads like every older call that was stopped.
      expect(calls({ parts: [failed, call] }, false)).toEqual([[`m1:${call.id}`, "stopped"]]);
      // While the run is at this message the words are about that one command.
      expect(calls({ parts: [failed, call] }, false, true)).toEqual([]);
      // The reply went on after that call, or ended by itself.
      expect(calls({ parts: [call, { id: "x", kind: "text", end: 4 }], text: "다음은" }, true)).toEqual([]);
      expect(calls({ parts: [call], completed: 5 }, true)).toEqual([]);
    }
    // A command that failed by itself keeps its failure, also one that printed those words.
    expect(calls({ parts: [failed] }, true)).toEqual([]);
    expect(calls({ parts: [{ ...failed, error: "Tool execution interrupted\nexit status 2" }] }, true)).toEqual([]);
  });

  test("such a call is copied as 중단됨 too, without Native's closing words", () => {
    const open = (message: Partial<Message>) =>
      turnMarkdown(groupMessagesIntoTurns([{ id: "m1", role: "assistant", text: "", ...message }])[0]!, { tools: true });
    const md = open({ parts: [failed, closed243] });
    expect(md).toContain("**도구** `bash` · 오류");
    expect(md).toContain("**도구** `shell` · 중단됨");
    expect(md).toContain("started");
    expect(md).not.toContain("interrupted");
    // In a reply that ended by itself the same call is a failure, with Native's words.
    expect(open({ parts: [closed225], completed: 5 })).toContain("오류: Tool execution interrupted");
  });

  test("a stopped call is copied as 중단됨 with what it printed, without Native's closing words or the output file", () => {
    const md = turnMarkdown(assistant("", [failed, closed243, stopPart]), { tools: true });
    expect(md).toContain("**도구** `bash` · 오류");
    expect(md).toContain("오류: exit status 2");
    expect(md).toContain("**도구** `shell` · 중단됨");
    expect(md).toContain("> started");
    for (const words of ["full output saved", "/srv/x", "Command interrupted", "오류: started"]) expect(md).not.toContain(words);
    for (const call of [closedEmpty, closed225]) {
      const only = turnMarkdown(assistant("", [call, stopPart]), { tools: true });
      expect(only).toContain("· 중단됨");
      expect(only).not.toContain("오류");
      for (const words of ["output file", "/srv/x", "Tool execution interrupted", "Command interrupted"]) expect(only).not.toContain(words);
    }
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

  test("durations round half up, a failed command tells its code, carriage returns become line breaks, long lines say they were cut", () => {
    const doc = conversationDocument(fixture.meta, turns, { ...opts, tools: true });
    expect(doc).toContain("`bash` · 완료 · 종료 코드 2 · 1.3s");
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
