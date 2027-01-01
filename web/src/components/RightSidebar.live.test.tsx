// @vitest-environment happy-dom
// The tools by name: their row, 더보기, and the line that tells where they work.
// What is inside a tool has its own tests; here each one is a plain mark.
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose, componentFixture, key, openMenu, project, provider, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { SCOPED_SURFACES_FEATURE } from "../lib/scoped-surfaces";
import { TOOLS } from "../lib/tools";
import { useAppStore } from "../store/app-store";
import { editorBuffers } from "../store/editor-buffers";
import { useUI, type RightTab } from "../store/ui-store";
import { workspaceGit } from "../store/workspace-git";
import { RightSidebar } from "./RightSidebar";

const panel = vi.hoisted(() => (id: string) => function Panel() { return <p data-panel={id} />; });
vi.mock("./tools/GitPanel", () => ({ GitPanel: panel("git") }));
vi.mock("./tools/FilesPanel", () => ({ FilesPanel: panel("files") }));
vi.mock("./tools/TerminalPanel", () => ({ TerminalPanel: panel("terminal") }));
vi.mock("./tools/GitHubPanel", () => ({ GitHubPanel: panel("github") }));
vi.mock("./tools/UsageLoadPanel", () => ({ UsageLoadPanel: panel("usage") }));
vi.mock("./tools/ExtensionsPanel", () => ({ ExtensionsPanel: panel("extensions") }));
vi.mock("./tools/SurfacesPanel", () => ({ SurfacesPanel: panel("surfaces") }));
vi.mock("./tools/MediaAssetsPanel", () => ({ MediaAssetsPanel: panel("media") }));

let git: unknown;
const { render, click, get, button } = componentFixture(({ url }) => (url.endsWith("/git") ? git : undefined));
const other = { ...session, key: "plain~ses_2", native: "ses_2", title: "다른 세션", provider: "plain" };
const plain = { ...provider, id: "plain", capabilities: { ...provider.capabilities, sessionAssets: false } };

beforeEach(() => {
  git = undefined;
  workspaceGit.invalidateAll();
  useAppStore.setState({ features: [SCOPED_SURFACES_FEATURE, "opencode-media-v2"], providers: [provider, plain], ...sessionState([session, other]) });
  useUI.getState().openSession(session.key);
});

const ui = () => useUI.getState();
const tabs = () => Array.from(document.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="도구"] [role="tab"]'));
const names = () => tabs().map((t) => t.getAttribute("aria-label"));
const tab = (name: string) => tabs().find((t) => t.getAttribute("aria-label") === name)!;
const shown = () => tabs().filter((t) => t.getAttribute("aria-selected") === "true").map((t) => t.getAttribute("aria-label"));
/** The panels there are, and the one on screen. */
const mounted = () => Array.from(document.querySelectorAll<HTMLElement>("[data-panel]")).map((p) => p.dataset.panel);
const visible = () => Array.from(document.querySelectorAll<HTMLElement>("[data-panel]")).filter((p) => !p.closest(".hidden")).map((p) => p.dataset.panel);
const more = () => button("도구 더보기");
const moreNames = async () => {
  const entries = (await openMenu(more())).map((e) => e.textContent);
  await key(document.activeElement!, "Escape");
  return entries;
};
const settle = () => act(async () => { await new Promise((done) => setTimeout(done, 30)); });
const FOUR = ["변경", "파일", "터미널", "GitHub"];

it("opens all eight tools by name: four in the row, four from 더보기", async () => {
  await render(<RightSidebar />);
  expect(names()).toEqual(FOUR);
  expect(shown()).toEqual(["파일"]);
  for (const t of TOOLS.filter((t) => !("more" in t))) {
    await click(tab(t.label));
    await settle();
    expect(shown()).toEqual([t.label]);
    expect(visible()).toEqual([t.id]);
  }
  expect((await moreNames()).map((n) => n!.replace(/(사용량|확장|Surface|미디어).*/, "$1"))).toEqual(["사용량", "확장", "Surface", "미디어"]);
  // Opened in another order, each has its name in the same place.
  for (const name of ["미디어", "사용량", "Surface", "확장"]) {
    await choose(more(), name);
    await settle();
    expect(shown()).toEqual([name]);
  }
  expect(names()).toEqual(TOOLS.map((t) => t.label));
  expect(visible()).toEqual(["extensions"]);
  // One looked at stays as it was behind the others.
  expect(mounted()).toEqual(TOOLS.map((t) => t.id));
});

it("keeps a tool of 더보기 by its name until it is closed, and shows the one seen before it then", async () => {
  await render(<RightSidebar />);
  await click(tab("변경"));
  await choose(more(), "사용량");
  await choose(more(), "확장");
  await click(tab("파일"));
  expect(names()).toEqual([...FOUR, "사용량", "확장"]);
  // Closed from the menu while another is shown.
  expect(await moreNames()).toEqual(["Surface에이전트가 만든 화면", "미디어이미지, 영상, 소리, 문서", "사용량 닫기", "확장 닫기"]);
  await choose(more(), "확장 닫기");
  expect(names()).toEqual([...FOUR, "사용량"]);
  expect(shown()).toEqual(["파일"]);
  await settle();
  expect(mounted()).not.toContain("extensions");
  // With its ×, which takes no focus.
  await click(tab("사용량"));
  await click(get('[title="사용량 닫기"]'));
  expect(names()).toEqual(FOUR);
  expect(shown()).toEqual(["파일"]);
  // With the keyboard: the tool shown now has the focus.
  await choose(more(), "사용량");
  tab("사용량").focus();
  await key(tab("사용량"), "Delete");
  await settle();
  expect(names()).toEqual(FOUR);
  expect(document.activeElement).toBe(tab("파일"));
  // The four stay, whatever is pressed on them.
  await key(tab("파일"), "Delete");
  expect(names()).toEqual(FOUR);
});

it("names a tool that is opened from elsewhere", async () => {
  await render(<RightSidebar />);
  act(() => ui().openToolFor("p", "w", "surfaces"));
  expect(names()).toEqual([...FOUR, "Surface"]);
  act(() => ui().jumpToFile("w", "a.txt"));
  expect(shown()).toEqual(["파일"]);
  expect(names()).toEqual([...FOUR, "Surface"]);
  await click(get('[title="Surface 닫기"]'));
  expect(shown()).toEqual(["파일"]);
});

it("has Surface only with a Daemon that has it, and 미디어 only for a session that can have some", async () => {
  await render(<RightSidebar />);
  await choose(more(), "미디어");
  await settle();
  expect(visible()).toEqual(["media"]);
  act(() => ui().openSession(other.key));
  await settle();
  expect(names()).toEqual(FOUR);
  expect(shown()).toEqual(["파일"]);
  expect(mounted()).not.toContain("media");
  expect(await moreNames()).toEqual(["사용량토큰과 서버 부하", "확장MCP, 스킬, 플러그인", "Surface에이전트가 만든 화면"]);
  // Back with the session, as it was left.
  act(() => ui().openSession(session.key));
  await settle();
  expect(shown()).toEqual(["미디어"]);
  act(() => useAppStore.setState({ features: [] }));
  expect(shown()).toEqual(["파일"]);
  expect(await moreNames()).toEqual(["사용량토큰과 서버 부하", "확장MCP, 스킬, 플러그인"]);
});

it("has no terminal while one is docked at the bottom, except in the sheet of a phone", async () => {
  await render(<RightSidebar />);
  await click(tab("변경"));
  await click(tab("터미널"));
  act(() => ui().toggleTerminalDockedBottom());
  expect(names()).toEqual(["변경", "파일", "GitHub"]);
  expect(shown()).toEqual(["변경"]);
  act(() => ui().toggleTerminalDockedBottom());
  expect(shown()).toEqual(["터미널"]);
  // A browser that had it shown when it was docked elsewhere (another window).
  act(() => ui().setTerminalDockedBottom(true));
  expect(shown()).toEqual(["변경"]);
  await render(<RightSidebar mobile onClose={() => {}} />);
  expect(shown()).toEqual(["터미널"]);
});

it("moves the focus along the names without opening what it passes", async () => {
  await render(<RightSidebar />);
  await settle();
  tab("파일").focus();
  for (const [press, name] of [["ArrowRight", "터미널"], ["ArrowRight", "GitHub"], ["ArrowRight", "변경"], ["End", "GitHub"], ["Home", "변경"], ["ArrowLeft", "GitHub"]] as const) {
    await key(document.activeElement!, press);
    expect(document.activeElement, press).toBe(tab(name));
  }
  expect(shown()).toEqual(["파일"]);
  expect(mounted()).toEqual(["files"]);
  // Tab enters the row at the one shown.
  expect(tabs().filter((t) => t.tabIndex === 0)).toEqual([tab("파일")]);
});

it("counts the changed files beside 변경, each once, and marks files that are not saved", async () => {
  git = { available: true, staged: [{ path: "a" }, { path: "b" }], unstaged: [{ path: "b" }], changes: [{ path: "a" }, { path: "b" }, { path: "b" }] };
  await render(<RightSidebar />);
  await settle();
  const described = (name: string) => document.getElementById(tab(name).getAttribute("aria-describedby") ?? "")?.textContent;
  expect(tab("변경").textContent).toContain("2");
  expect(described("변경")).toBe("바뀐 파일 2개");
  git = { available: true, changes: Array.from({ length: 2000 }, (_, i) => ({ path: String(i) })), truncated: true };
  await act(() => workspaceGit.reload("w"));
  expect(described("변경")).toBe("바뀐 파일 2,000개 이상");
  git = { available: true, changes: [] };
  await act(() => workspaceGit.reload("w"));
  expect(tab("변경").textContent).toBe("변경");
  expect(tab("파일").hasAttribute("aria-describedby")).toBe(false);
  act(() => {
    editorBuffers.openTab("w", "a.txt");
    editorBuffers.loaded("w", { path: "a.txt", content: "a", size: 1 });
    editorBuffers.edit("w", "a.txt", "b");
  });
  expect(described("파일")).toBe("저장 안 됨 (1)");
  expect(tab("파일").title).toBe("저장 안 됨: a.txt (main · fixture)");
  editorBuffers.close("w");
});

const two = { ...project, workspaces: [...project.workspaces, { id: "t", host: "h", directory: "/fixture-t", branch: "feat" }] };
const second = { ...project, id: "q", name: "문서 포털", directory: "/docs", workspaces: [{ id: "z", host: "h", directory: "/docs", branch: "main" }] };
const place = () => document.querySelector<HTMLElement>("[data-tools-place]");

it("tells where the tools work only where the session beside them does not", async () => {
  useAppStore.setState({ projects: [project, second] });
  await render(<RightSidebar />);
  expect(place()).toBeNull();
  // Several worktrees: which one.
  act(() => useAppStore.setState({ projects: [two, second] }));
  const choice = () => get<HTMLSelectElement>('[aria-label="도구 작업 경로"]');
  expect(choice().value).toBe("w");
  expect(place()!.textContent).not.toContain("팀 노트");
  expect(place()!.textContent).not.toContain("세션 경로로");
  await act(async () => {
    choice().value = "t";
    choice().dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(choice().value).toBe("t");
  await click("지금 보는 세션의 작업 경로로 돌아갑니다");
  expect(choice().value).toBe("w");
  // Another Project, by its name.
  act(() => ui().openToolFor("q", "z", "git"));
  expect(place()!.textContent).toContain("문서 포털main · docs");
  await click("지금 보는 세션의 작업 경로로 돌아갑니다");
  expect(choice().value).toBe("w");
  // No session on screen.
  act(() => { useAppStore.setState({ projects: [project, second] }); ui().openOverview(); });
  expect(place()!.textContent).toBe("팀 노트main · fixture");
});

it("says so without a way back when the session's own folder is no longer registered", async () => {
  useAppStore.setState({ projects: [{ ...project, workspaces: [two.workspaces[1]] }] });
  await render(<RightSidebar />);
  expect(place()!.textContent).toBe("feat · fixture-t");
});

it("closes the sheet of a phone from the row of names", async () => {
  const onClose = vi.fn();
  await render(<RightSidebar mobile onClose={onClose} />);
  await click("우측 도구 닫기");
  expect(onClose).toHaveBeenCalledOnce();
});

it("shows the tools that were open when the page is loaded again", async () => {
  const stored: { rightTab: RightTab; toolsBefore: RightTab[] } = { rightTab: "git", toolsBefore: ["usage"] };
  useUI.setState(stored);
  await render(<RightSidebar />);
  await settle();
  expect(names()).toEqual([...FOUR, "사용량"]);
  // Named, and read only once it is looked at.
  expect(mounted()).toEqual(["git"]);
});
