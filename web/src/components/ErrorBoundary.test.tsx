// The web suite has no DOM and React's server renderer does not run error
// boundaries, so the crash is put in by hand: a subclass starts in the failed
// state (what getDerivedStateFromError produces, checked below), and the
// retry and reset paths are driven on an instance.
import type { ReactElement, ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { ErrorBoundary } from "./ErrorBoundary";

class Crashed extends ErrorBoundary {
  state = { error: new Error("패널이 깨졌습니다") as Error | null };
}

const Child = () => <p>자식 화면</p>;

/** Every element in a tree of plain elements, depth first. */
function walk(node: ReactNode, out: ReactElement<{ onClick?: () => void; children?: ReactNode }>[] = []) {
  if (node && typeof node === "object" && "props" in node) {
    const el = node as ReactElement<{ onClick?: () => void; children?: ReactNode }>;
    out.push(el);
    const kids = el.props.children;
    for (const k of Array.isArray(kids) ? kids : [kids]) walk(k as ReactNode, out);
  }
  return out;
}

const instance = (props: ConstructorParameters<typeof ErrorBoundary>[0]) => new ErrorBoundary(props);

describe("ErrorBoundary", () => {
  it("renders its children while nothing throws", () => {
    expect(renderToStaticMarkup(<ErrorBoundary scope="도구"><Child /></ErrorBoundary>)).toBe("<p>자식 화면</p>");
  });

  it("turns a thrown error into the failed state", () => {
    const err = new Error("boom");
    expect(ErrorBoundary.getDerivedStateFromError(err)).toEqual({ error: err });
  });

  it("shows the scope, the reason and a retry in place of the crashed part while a sibling stays", () => {
    const html = renderToStaticMarkup(
      <div>
        <aside>옆 패널</aside>
        <Crashed scope="파일" compact>
          <Child />
        </Crashed>
      </div>,
    );
    expect(html).toContain("옆 패널");
    expect(html).not.toContain("자식 화면");
    expect(html).toContain('role="alert"');
    expect(html).toContain("파일 렌더링 중 오류가 발생했습니다");
    expect(html).toContain("패널이 깨졌습니다");
    expect(html).toContain("다시 시도");
  });

  it("offers 닫기 only for a dialog", () => {
    expect(renderToStaticMarkup(<Crashed scope="설정"><Child /></Crashed>)).not.toContain("닫기");
    expect(renderToStaticMarkup(<Crashed scope="설정" onClose={() => {}}><Child /></Crashed>)).toContain("닫기");
  });

  it("renders the children again once 다시 시도 clears the error", () => {
    const b = instance({ scope: "파일", children: <Child /> });
    b.state = { error: new Error("boom") };
    const setState = vi.spyOn(b, "setState").mockImplementation((s) => { b.state = s as { error: Error | null }; });
    const retry = walk(b.render() as ReactNode).find((el) => el.type === "button" && JSON.stringify(el.props.children).includes("다시 시도"));
    expect(retry).toBeDefined();
    retry!.props.onClick!();
    expect(setState).toHaveBeenCalledWith({ error: null });
    expect(b.render()).toEqual(<Child />);
  });

  it("clears a crash when the reset key changes, and not when it stays", () => {
    const b = instance({ resetKey: "ws1", children: <Child /> });
    b.state = { error: new Error("boom") };
    const setState = vi.spyOn(b, "setState").mockImplementation(() => {});
    b.componentDidUpdate({ resetKey: "ws1", children: null });
    expect(setState).not.toHaveBeenCalled();
    b.componentDidUpdate({ resetKey: "ws0", children: null });
    expect(setState).toHaveBeenCalledWith({ error: null });
  });

  it("does not touch a healthy tree when the reset key changes", () => {
    const b = instance({ resetKey: "ws2", children: <Child /> });
    const setState = vi.spyOn(b, "setState").mockImplementation(() => {});
    b.componentDidUpdate({ resetKey: "ws1", children: null });
    expect(setState).not.toHaveBeenCalled();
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
    expect(src("AppShell.tsx").match(/<ErrorBoundary resetKey=\{focusedWorkspaceId\}/g)).toHaveLength(2);
  });
});
