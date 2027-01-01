import { describe, expect, it } from "vitest";
import { callWords, classifyToolPart, filesOf, linesOf, shortPath, stepsSentence } from "./tool-words";
import type { ConversationPart } from "./types";

let made = 0;
const tool = (name: string, over: Partial<ConversationPart> = {}): ConversationPart => ({ id: `p${made++}`, kind: "tool", name, status: "completed", ...over });
const said = (part: ConversationPart, over = true) => {
  const { target, verb } = callWords(part, "/w", over);
  return [target, verb].filter(Boolean).join(" ");
};
const changed = (path: string, added = 1, deleted = 0) => ({ path, what: "change" as const, added, deleted });

describe("classifyToolPart", () => {
  it.each([
    ["read_file", "read"],
    ["fs:read_file", "read"],
    ["mcp__filesystem__read_text_file", "read"],
    ["mcp_read_file", "read"],
    ["functions.exec_command", "shell"],
    ["list_directory", "list"],
    ["fs:grep_search", "search"],
    ["apply_patch", "edit"],
    ["MultiEdit", "edit"],
    ["web_search", "web"],
    ["mcp__paseo__browser_click", "browser"],
    ["TaskCreate", "plan"],
    ["Agent", "agent"],
    ["AskUserQuestion", "ask"],
    ["ez_tasks", "other"],
    ["mcp__github__create_issue", "other"],
  ])("%s is %s", (name, category) => {
    expect(classifyToolPart(tool(name))).toBe(category);
  });

  it("knows a folder that OpenCode's read was given", () => {
    expect(classifyToolPart(tool("read", { path: "/w/src", output: "Read directory /w/src, entries 1-4\na.ts" }))).toBe("list");
    expect(classifyToolPart(tool("read", { path: "/w/a.ts", output: "Read file /w/a.ts, lines 1-3\n…" }))).toBe("read");
  });

  it("knows the parts that are no call", () => {
    for (const [kind, category] of [["reasoning", "reasoning"], ["shell", "shell"], ["patch", "edit"], ["subtask", "agent"], ["error", "note"], ["retry", "note"], ["compaction", "note"], ["file", "note"]]) {
      expect(classifyToolPart({ id: "p", kind }), kind).toBe(category);
    }
  });
});

describe("shortPath", () => {
  it("leaves the Workspace's folder out, and a folder beside it with a longer name whole", () => {
    expect(shortPath("/home/u/app/src/x.ts", "/home/u/app")).toBe("src/x.ts");
    expect(shortPath("/home/u/app/src/x.ts", "/home/u/app/")).toBe("src/x.ts");
    expect(shortPath("/home/u/app2/x.ts", "/home/u/app")).toBe("/home/u/app2/x.ts");
    expect(shortPath("src/x.ts", "/home/u/app")).toBe("src/x.ts");
    expect(shortPath(undefined, "/home/u/app")).toBe("");
  });
});

describe("the files of a call", () => {
  it("are those the Provider lists", () => {
    const files = [changed("a.go"), { path: "b.go", what: "add" as const, added: 4, deleted: 0 }];
    expect(filesOf(tool("apply_patch", { files, path: "a.go" }))).toBe(files);
  });

  it("are the places of a call that has no list, each once", () => {
    const locations = [{ path: "/w/a.go", line: 3 }, { path: "/w/a.go", line: 9 }, { path: "/w/b.go", line: 0 }];
    expect(filesOf(tool("read", { locations }))).toEqual([{ path: "/w/a.go", what: "read" }, { path: "/w/b.go", what: "read" }]);
    expect(filesOf(tool("delete", { locations: [{ path: "/w/a.go", line: 0 }], path: "a.go" }))).toEqual([{ path: "a.go", what: "delete" }]);
  });

  it("are not known when there is neither, when the list of places is cut, and for a search", () => {
    expect(filesOf(tool("edit"))).toBeUndefined();
    expect(filesOf(tool("read", { locations: Array.from({ length: 16 }, (_, i) => ({ path: `/w/${i}`, line: 0 })) }))).toBeUndefined();
    expect(filesOf(tool("grep", { path: "/w/src" }))).toBeUndefined();
  });
});

describe("the lines of several changes", () => {
  it("are added up, and are not told when one of them is not known", () => {
    const known = tool("edit", { files: [changed("a.go", 4, 2), changed("b.go", 1, 0)] });
    expect(linesOf([tool("read", { path: "a.go" }), known, known])).toEqual({ added: 10, deleted: 4 });
    expect(linesOf([known, tool("edit", { path: "c.go" })])).toBeUndefined();
    expect(linesOf([known, tool("edit", { files: [{ path: "c.go", what: "change" }] })])).toBeUndefined();
    expect(linesOf([tool("read", { path: "a.go" })])).toBeUndefined();
  });
});

describe("the sentence of several steps", () => {
  const sentence = (...parts: ConversationPart[]) => stepsSentence(parts, "/w");

  it("counts each kind in the order in which it came up, and each file once", () => {
    expect(
      sentence(
        { id: "r", kind: "reasoning", detail: "…" },
        tool("read", { path: "/w/a.go" }),
        tool("read", { path: "a.go" }),
        tool("read", { path: "/w/b.go" }),
        tool("edit", { files: [changed("/w/a.go")] }),
      ),
    ).toBe("파일 2개를 확인하고 1개를 고쳤습니다");
    expect(
      sentence(
        tool("grep", { input: { pattern: "x" } }),
        tool("glob", { input: { pattern: "*.go" } }),
        tool("read", { path: "a.go" }),
        tool("bash", { input: { command: "go test" } }),
        tool("bash", { input: { command: "go vet" } }),
      ),
    ).toBe("2번 검색하고 파일 1개를 확인하고 명령 2개를 실행했습니다");
  });

  it("has a word for every kind", () => {
    const sentences: [string, ConversationPart[]][] = [
      ["폴더 1개를 확인했습니다", [tool("ls", { path: "src" }), tool("ls", { path: "src" })]],
      ["폴더를 2번 확인했습니다", [tool("ls"), tool("ls", { path: "src" })]],
      ["파일 1개와 폴더 2개를 확인했습니다", [tool("read", { path: "a" }), tool("ls", { path: "x" }), tool("ls", { path: "y" })]],
      ["파일 2개를 추가했습니다", [tool("patch", { files: [{ path: "a", what: "add" }, { path: "b", what: "add" }] })]],
      ["파일 2개를 썼습니다", [tool("write", { path: "a" }), tool("write", { path: "b" })]],
      ["파일 1개를 삭제했습니다", [tool("delete", { path: "a" }), tool("delete", { path: "a" })]],
      ["웹을 2번 조회했습니다", [tool("webfetch"), tool("websearch")]],
      ["브라우저를 2번 사용했습니다", [tool("browser_click"), tool("browser_snapshot")]],
      ["서브에이전트를 2번 불렀습니다", [tool("subagent"), tool("Agent")]],
      ["계획을 2번 갱신했습니다", [tool("todowrite"), tool("todowrite")]],
      ["2번 질문했습니다", [tool("question"), tool("ask")]],
      ["도구를 2번 사용했습니다", [tool("x"), tool("y")]],
      ["계획을 갱신하고 다른 도구를 1번 사용했습니다", [tool("todowrite"), tool("x")]],
    ];
    for (const [text, parts] of sentences) expect(sentence(...parts)).toBe(text);
  });

  it("counts the calls when one of them does not say which files", () => {
    expect(sentence(tool("edit", { path: "a.go" }), tool("edit"), tool("edit", { path: "b.go" }))).toBe("파일을 3번 고쳤습니다");
    // The files before it are still known, and "1개" alone would read as one more of "3번".
    expect(sentence(tool("read"), tool("read", { path: "a.go" }), tool("edit", { files: [changed("a.go")] }))).toBe("파일을 2번 확인하고 파일 1개를 고쳤습니다");
  });

  it("counts all files of one call", () => {
    const files = [changed("a"), changed("b"), { path: "c", what: "add" as const, added: 1, deleted: 0 }, { path: "d", what: "delete" as const, added: 0, deleted: 1 }];
    expect(sentence(tool("apply_patch", { files }))).toBe("파일 2개를 고치고 1개를 추가하고 1개를 삭제했습니다");
  });

  it("does not count a file that was made here a second time when it is worked on", () => {
    const add = tool("write", { files: [{ path: "a.go", what: "add", added: 3, deleted: 0 }] });
    expect(sentence(add, tool("edit", { files: [changed("/w/a.go")] }), tool("read", { path: "b.go" }))).toBe("파일 1개를 추가하고 1개를 확인했습니다");
    expect(sentence(tool("edit", { files: [changed("a.go")] }), add)).toBe("파일 1개를 고치고 1개를 추가했습니다");
  });

  it("speaks of thoughts only when there is nothing else", () => {
    const thought: ConversationPart = { id: "r", kind: "reasoning", detail: "…" };
    expect(sentence(thought, thought)).toBe("생각 2번");
    expect(sentence(thought, tool("read", { path: "a" }))).toBe("파일 1개를 확인했습니다");
  });
});

describe("the line of one call", () => {
  it("names what it is about, then what was done", () => {
    const lines: [string, ConversationPart][] = [
      ["src/a.go 확인", tool("read", { path: "/w/src/a.go" })],
      ["retry_test.go 추가", tool("write", { path: "/w/retry_test.go", files: [{ path: "/w/retry_test.go", what: "add", added: 3, deleted: 0 }] })],
      ["a.go 수정", tool("edit", { files: [changed("/w/a.go")], path: "a.go" })],
      // Whether the file was there before, its Provider does not say.
      ["a.go 작성", tool("write", { path: "a.go" })],
      ["a.go 삭제", tool("delete", { path: "a.go" })],
      ["파일 2개를 고쳤습니다", tool("edit", { files: [changed("a"), changed("b")] })],
      ["파일 수정", tool("edit")],
      ["go test ./... 실행", tool("bash", { input: { command: "go test ./..." } })],
      ["make 실행", tool("run_command", { input: { CommandLine: "make" } })],
      ["sleep 6 실행", tool("shell", { title: "sleep 6" })],
      ["git status 실행", { id: "s", kind: "shell", name: "git status" }],
      ["명령 실행", tool("bash")],
      ["src 폴더 확인", tool("ls", { path: "/w/src" })],
      ["w 폴더 확인", tool("ls", { path: "/w" })],
      ["foo.*bar 검색", tool("grep", { input: { pattern: "foo.*bar", path: "/w" } })],
      ["https://example.com 조회", tool("webfetch", { input: { url: "https://example.com", query: "what" } })],
      ["react 19 웹 검색", tool("websearch", { input: { query: "react 19" } })],
      ["웹 조회", tool("webfetch")],
      ["Find the cause 서브에이전트 실행", tool("Agent", { input: { description: "Find the cause", prompt: "Look at\neverything" } })],
      ["Look at 서브에이전트 실행", { id: "t", kind: "subtask", detail: "Look at\neverything" }],
      ["계획 갱신", tool("todowrite", { input: { todos: "[4 items]" } })],
      ["질문", tool("question", { input: { questions: "[1 items]" } })],
      ["github/create_issue 사용", tool("mcp__github__create_issue")],
      ["browser_click 사용", tool("browser_click")],
      ["#4 작업 확인", tool("ez_tasks", { input: { task: 4 } })],
      ["재시도 작업 확인", tool("ez_tasks", { input: { query: "재시도" } })],
      ["작업 확인", tool("ez_tasks")],
      ["배포 순서 메모 작성", tool("ez_note_write", { input: { title: "배포 순서", text: "…" } })],
      ["brainstorming 스킬 사용", tool("skill", { input: { name: "brainstorming" } })],
      ["생각", { id: "r", kind: "reasoning", detail: "…" }],
      ["모델 요청 다시 시도", { id: "n", kind: "retry", detail: "429" }],
      ["대화 압축", { id: "n", kind: "compaction", detail: "…" }],
      ["ProviderError", { id: "n", kind: "error", name: "ProviderError", error: "…" }],
      ["shot.png 첨부", { id: "n", kind: "file", name: "/w/shot.png" }],
    ];
    for (const [text, part] of lines) expect(said(part), text).toBe(text);
  });

  it("does not say of several files that they are done while the call runs", () => {
    const edit = tool("edit", { locations: [{ path: "a", line: 0 }, { path: "b", line: 0 }], status: "running" });
    expect(said(edit, false)).toBe("파일 2개 수정");
  });
});
