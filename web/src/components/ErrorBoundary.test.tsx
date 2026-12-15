// @vitest-environment happy-dom
// The boundary in a DOM: a child really throws while rendering, and the retry
// and the reset key are driven through React as the app drives them.
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ErrorBoundary } from "./ErrorBoundary";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const Child = () => <p>자식 화면</p>;

// Throws while `crash.on` is set, like a panel fed data it cannot draw.
const crash = { on: false };
function Fragile() {
  if (crash.on) throw new Error("패널이 깨졌습니다");
  return <p>자식 화면</p>;
}

let host: HTMLDivElement;
let root: Root;
const render = (node: React.ReactNode) => act(() => root.render(node));
const alerts = () => [...host.querySelectorAll('[role="alert"]')];
const button = (name: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === name);

beforeEach(() => {
  crash.on = false;
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  // React and the boundary both log a caught render error.
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
});

describe("ErrorBoundary", () => {
  it("renders its children while nothing throws", () => {
    render(<ErrorBoundary scope="도구"><Child /></ErrorBoundary>);
    expect(host.innerHTML).toBe("<p>자식 화면</p>");
  });

  it("shows the scope, the reason and a retry in place of a child that throws, while a sibling stays", () => {
    crash.on = true;
    render(
      <div>
        <aside>옆 패널</aside>
        <ErrorBoundary scope="파일" compact>
          <Fragile />
        </ErrorBoundary>
      </div>,
    );
    expect(host.textContent).toContain("옆 패널");
    expect(host.textContent).not.toContain("자식 화면");
    expect(alerts()).toHaveLength(1);
    expect(alerts()[0].textContent).toContain("파일 렌더링 중 오류가 발생했습니다");
    expect(alerts()[0].textContent).toContain("패널이 깨졌습니다");
    expect(button("다시 시도")).toBeDefined();
  });

  it("offers 닫기 only for a dialog, and 닫기 calls it", () => {
    crash.on = true;
    render(<ErrorBoundary scope="설정"><Fragile /></ErrorBoundary>);
    expect(button("닫기")).toBeUndefined();
    const onClose = vi.fn();
    render(<ErrorBoundary scope="설정" onClose={onClose}><Fragile /></ErrorBoundary>);
    act(() => button("닫기")!.click());
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("renders the children again once 다시 시도 clears the error", () => {
    crash.on = true;
    render(<ErrorBoundary scope="파일"><Fragile /></ErrorBoundary>);
    expect(alerts()).toHaveLength(1);
    crash.on = false;
    act(() => button("다시 시도")!.click());
    expect(alerts()).toHaveLength(0);
    expect(host.textContent).toBe("자식 화면");
  });

  it("shows the failure again when the retried child still throws", () => {
    crash.on = true;
    render(<ErrorBoundary scope="파일"><Fragile /></ErrorBoundary>);
    act(() => button("다시 시도")!.click());
    expect(alerts()).toHaveLength(1);
  });

  it("clears a crash when the reset key changes, and not when it stays", () => {
    crash.on = true;
    render(<ErrorBoundary resetKey="ws0"><Fragile /></ErrorBoundary>);
    crash.on = false;
    render(<ErrorBoundary resetKey="ws0"><Fragile /></ErrorBoundary>);
    expect(alerts()).toHaveLength(1);
    render(<ErrorBoundary resetKey="ws1"><Fragile /></ErrorBoundary>);
    expect(alerts()).toHaveLength(0);
    expect(host.textContent).toBe("자식 화면");
  });

  it("does not remount a healthy tree when the reset key changes", () => {
    function Counter() {
      const [n, setN] = useState(0);
      return <button type="button" onClick={() => setN(n + 1)}>{`눌림 ${n}`}</button>;
    }
    render(<ErrorBoundary resetKey="ws1"><Counter /></ErrorBoundary>);
    act(() => button("눌림 0")!.click());
    render(<ErrorBoundary resetKey="ws2"><Counter /></ErrorBoundary>);
    expect(button("눌림 1")).toBeDefined();
  });
});

// The call sites cannot be rendered here (they need the whole app), so, like
// SessionActivity.test.tsx, their source is read: a pane's crash must not stick
// to the next session, and tool panels reset with the workspace.
describe("ErrorBoundary call sites", () => {
  const raw = import.meta.glob<string>(["./SessionWorkspace.tsx", "./RightSidebar.tsx", "./AppShell.tsx"], { query: "?raw", import: "default", eager: true });
  const src = (name: string) => raw[`./${name}`]!;

  it("keys the session pane's boundary by the shown session", () => {
    expect(src("SessionWorkspace.tsx")).toMatch(/<ErrorBoundary key=\{shown\.key\}/);
  });

  it("resets the tool panels' boundaries with the focused workspace", () => {
    expect(src("RightSidebar.tsx")).toMatch(/<ErrorBoundary scope=\{label\} resetKey=\{resetKey\}/);
    // The right sidebar on desktop, the tools sheet on a phone, the bottom-docked terminal.
    expect(src("AppShell.tsx").match(/<ErrorBoundary resetKey=\{focusedWorkspaceId\}/g)).toHaveLength(3);
    expect(src("AppShell.tsx")).toMatch(/<ErrorBoundary resetKey=\{focusedWorkspaceId\} scope="하단 터미널" compact>\s*<Suspense fallback=\{[^}]*\}>\s*<TerminalPanel/);
  });

  // A crash outside the conversation stays in its own area: the header and the
  // "전체 프로젝트" button around it keep working. Each centre view is keyed, so
  // a crashed view does not follow the user to the next one.
  it.each([
    ["overview", "전체 프로젝트 화면", "DashboardView"],
    ["draft", "새 세션 화면", "DraftSessionPane"],
    ["usage", "사용량 화면", "UsageView"],
    ["diagnostics", "진단 화면", "DiagnosticsView"],
    ["schedules", "예약 화면", "SchedulesView"],
    ["providers", "Provider 관리 화면", "ProviderManagerView"],
  ])("gives the %s view its own keyed, compact boundary", (key, scope, view) => {
    const re = new RegExp(`<ErrorBoundary key="${key}"(?: resetKey=\\{.*?\\})? scope="${scope}" compact>\\s*(?:<Suspense fallback=\\{[^}]*\\}>\\s*)?<${view} />`);
    expect(src("AppShell.tsx")).toMatch(re);
  });

  it("clears a crash of the overview when the user moves between it and a collection", () => {
    expect(src("AppShell.tsx")).toMatch(/<ErrorBoundary key="overview" resetKey=\{`\$\{mainView\}:\$\{collection\}`\}/);
  });

  it("gives the left sidebar a compact boundary on desktop and inside the phone's drawer", () => {
    expect(src("AppShell.tsx").match(/<ErrorBoundary scope="사이드바" compact>\s*<LeftSidebar( mobile)? \/>/g)).toHaveLength(2);
    // In the drawer the boundary sits below the drawer's own header, so its close button survives.
    expect(src("AppShell.tsx")).toMatch(/aria-label="사이드바 닫기"[\s\S]*?<\/IconButton>[\s\S]*?<ErrorBoundary scope="사이드바" compact>\s*<LeftSidebar mobile \/>/);
  });

  it("keeps the header outside every boundary of the shell", () => {
    const app = src("AppShell.tsx");
    const header = app.indexOf("<header");
    const end = app.indexOf("</header>");
    expect(header).toBeGreaterThan(0);
    expect(app.slice(header, end)).not.toContain("<ErrorBoundary");
    // No boundary of the shell is full-screen: each one outside a dialog is compact.
    for (const tag of app.match(/<ErrorBoundary [^>]*>/g)!) {
      expect(tag.includes("compact") || tag.includes("onClose="), tag).toBe(true);
    }
  });
});
