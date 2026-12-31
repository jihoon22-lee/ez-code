import { expect, it } from "vitest";
import { translate, type MessageKey } from "./i18n";
import { answerLabel, buttonScope, cardAnswers, permissionHint, requestKind, saveDuration } from "./permission-labels";
import type { AttentionItem } from "./types";

const t = (key: MessageKey, params?: Record<string, string | number>) => translate("ko", key, params);
const request = { kind: "permission", title: "shell", resources: ["git status"], decisions: ["once", "always", "reject"] } as unknown as AttentionItem;

it.each([
  ["bash", "shell"], ["shell", "shell"], ["명령 실행", "shell"],
  ["read", "read"], ["glob", "read"], ["파일 읽기", "read"],
  ["edit", "edit"], ["파일 변경", "edit"],
  ["webfetch", "web"], ["웹 검색", "web"], ["네트워크 접근", "web"],
  ["external_directory", "folder"],
  ["task", undefined], ["Deploy?", undefined], ["constructor", undefined], ["", undefined],
  // The names of others stay in view, also where they look like OpenCode's own.
  ["mcp__payments__read", undefined], ["files_read", undefined], ["Delete it and/shell", undefined], ["search", undefined], ["Read", undefined],
])("knows what %s wants to do", (title, kind) => {
  expect(requestKind({ title })).toBe(kind);
});

it("goes by the tool that is about to run, where that is known", () => {
  expect(requestKind({ title: "external_directory", called: { tool: "write", input: "/tmp/a" } })).toBe("edit");
  expect(requestKind({ title: "external_directory", called: { tool: "jira", input: "" } })).toBeUndefined();
});

it.each([
  [["go test *"], "go test"],
  [["git status"], "git status"],
  [["npm test *", "go test *"], "npm test, go test"],
  [["x".repeat(24)], "x".repeat(24)],
  [["npm run test:unit *"], "npm run test:unit"], [["python3 -m pytest *"], "python3 -m pytest"], [["./gradlew test *"], "./gradlew test"],
  // Not all of it can be read on a button.
  [["x".repeat(25)], undefined],
  [["*"], undefined], [[" *"], undefined], [["src/*"], undefined], [["git ? *"], undefined], [["a\\*b"], undefined], [["a\nb"], undefined],
  [["go test *", "*"], undefined],
  // The Daemon writes out what cannot be seen, with a backslash.
  [["ls \\u{202e}x"], undefined], [["ls \u202ex"], undefined], [["ls\u200b"], undefined], [["ls\u00a0x"], undefined],
  // Their first words do not tell all that would be allowed: these can write files,
  [["echo *"], undefined], [["cat *"], undefined], [["ls *"], undefined], [["cd *", "go test *"], undefined],
  [["git diff *"], undefined], [["git status *"], undefined], [["git branch *"], undefined], [["go build *"], undefined],
  // and these run whatever they are given.
  [["bash *"], undefined], [["python3 -c *"], undefined], [["go test *", "sudo *"], undefined], [["env *"], undefined],
  [["/usr/bin/python3 *"], undefined], [["/usr/bin/git status *"], undefined], [["X=1 go test *"], undefined], [["busybox *"], undefined],
  [["docker run *"], undefined], [["find *"], undefined], [["make *"], undefined], [["git *"], undefined], [["git -c *"], undefined],
  [["npm run *"], undefined], [["npm exec *"], undefined], [["go run *"], undefined], [["deploy.sh *"], undefined], [["catnip *"], undefined],
  // This one command and no other.
  [["bash build.sh"], "bash build.sh"], [["docker compose ps"], "docker compose ps"],
])("names %j on the button as %s", (saveResources, scope) => {
  expect(buttonScope({ saveResources, resources: [] }, "v2")).toBe(scope);
});

it("names a scope only where it holds for good", () => {
  expect(buttonScope({ saveResources: [], resources: ["ls"] }, "v2")).toBe("ls");
  expect(buttonScope({ saveResources: [], resources: [] }, "v2")).toBeUndefined();
  expect(buttonScope({ saveResources: ["ls"], resources: [] }, "codex-app-server")).toBeUndefined();
  expect(buttonScope({ saveResources: ["ls"], resources: [], saveScope: "provider" }, "v2")).toBeUndefined();
});

it.each([
  ["v2", undefined, "persistent"], [undefined, undefined, "persistent"], ["codex-app-server", undefined, "session"],
  ["claude-code", undefined, "session"], ["acp", undefined, "provider"], ["pi-rpc", "session", "session"],
] as const)("tells how long %s remembers", (protocol, saveScope, duration) => {
  expect(saveDuration({ saveScope }, protocol)).toBe(duration);
});

it("keeps one order and leaves out what only an older page asks for", () => {
  const targets = [{ id: "b", name: "B" }];
  expect(cardAnswers({ decisions: ["reject", "project", "session", "once", "access"], boundaryTargets: targets })).toEqual(["access", "once", "reject"]);
  expect(cardAnswers({ decisions: ["reject", "always", "session", "once"] })).toEqual(["once", "session", "always", "reject"]);
});

it("calls an answer the same on its button and beside its key", () => {
  const of = (patch: Partial<AttentionItem>, protocol = "v2") => permissionHint({ ...request, ...patch }, protocol, t);
  expect(of({})).toBe(" 첫 권한 요청 단축키 · Y(이번만 허용) · A(git status 계속 허용) · N(거절)");
  expect(of({}, "claude-code")).toContain("A(이 세션에서 허용)");
  expect(of({ saveResources: ["*"] })).toContain("A(계속 허용)");
  expect(of({ saveScope: "provider" })).toContain("A(CLI 규칙으로 허용)");
  expect(of({ decisions: ["access", "once", "reject"] })).toBe(" 첫 권한 요청 단축키 · A(허용하고 기억) · Y(이번만 허용) · N(거절)");
  expect(of({ boundary: "project", decisions: ["unknown", "once", "reject"] })).toContain("A(앞으로 묻지 않기)");
  expect(of({ decisions: ["reject"] })).toBe(" 첫 권한 요청 단축키 · N(거절)");
  expect(of({ decisions: ["project"] })).toBe("");
  expect(of({ kind: "form" })).toBe("");
  expect(permissionHint(undefined, "v2", t)).toBe("");
  expect(answerLabel({ ...request, onceScope: "turn" }, "once", "v2", t)).toBe("이번 실행 동안 허용");
});
