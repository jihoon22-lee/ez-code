// @vitest-environment happy-dom
import { EditorView } from "@codemirror/view";
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, session } from "../../../tests/component-fixture";
import { streamBus } from "../../store/app-store";
import { editorBuffers } from "../../store/editor-buffers";
import { FilesPanel } from "./FilesPanel";

const files: Record<string, string> = {
  "script.sh": "#!/bin/bash\necho hello\necho world\n",
  "query.sql": "SELECT id, name FROM users WHERE name = 'hello';\n",
};

const { button, get, render, click } = componentFixture((r) => {
  const { pathname, searchParams } = new URL(r.url, "http://localhost");
  if (pathname.endsWith("/tree")) {
    return {
      entries: [
        { name: "script.sh", path: "script.sh", kind: "file" },
        { name: "query.sql", path: "query.sql", kind: "file" },
      ],
    };
  }
  if (pathname.endsWith("/file")) {
    const p = searchParams.get("path") || "";
    const content = files[p] ?? "";
    return { path: p, content, size: content.length, etag: `etag-${p}` };
  }
  return {};
});

beforeEach(() => {
  editorBuffers.retain(["other"]);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(400);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(34);
  vi.spyOn(streamBus, "onWorkspaceChanged").mockReturnValue(() => {});
});

async function waitEditor() {
  await vi.waitFor(() => expect(document.querySelector(".cm-content")).toBeTruthy(), { timeout: 3000 });
  return EditorView.findFromDOM(get(".cm-content"))!;
}

it("keeps multiple open tabs with independent unsaved buffers and supports in-file search", async () => {
  await render(<FilesPanel key="w" workspaceId="w" quoteSessionKey={session.key} />);
  await click("script.sh");
  const view1 = await waitEditor();
  await act(async () => {
    view1.dispatch({ changes: { from: 0, to: view1.state.doc.length, insert: "#!/bin/bash\necho edited\necho echo\n" } });
  });

  // Open second tab: script.sh stays open & dirty!
  await click("query.sql");
  const view2 = await waitEditor();
  expect(view2.state.doc.toString()).toContain("SELECT id");
  expect(document.querySelectorAll('[role="tab"]')).toHaveLength(2);
  expect(editorBuffers.dirty()).toEqual([{ workspace: "w", path: "script.sh" }]);

  // Switch back to script.sh tab: unsaved edit is restored intact!
  await click(get('[role="tab"][title^="script.sh"]'));
  const restored = await waitEditor();
  expect(restored.state.doc.toString()).toContain("echo edited");

  // Open in-file search and verify match count + stepping!
  await click(button("파일 내 검색"));
  const findBox = get<HTMLInputElement>('input[aria-label="파일 내 검색어"]');
  await input(findBox, "echo");
  expect(document.body.textContent).toContain("1/3");
  await click(button("다음 찾기"));
  expect(document.body.textContent).toContain("2/3");
  await click(button("파일 내 검색 닫기"));
  expect(document.querySelector('input[aria-label="파일 내 검색어"]')).toBeNull();
});
