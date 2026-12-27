import { describe, expect, it } from "vitest";
import { buildExternalEditorUrl } from "./external-editor";

describe("external-editor", () => {
  it("builds preset URIs with encoded path segments and optional line", () => {
    expect(buildExternalEditorUrl("vscode", "", "/home/dev/my app/src/main.ts", 42)).toBe(
      "vscode://file/home/dev/my%20app/src/main.ts:42",
    );
    expect(buildExternalEditorUrl("cursor", "", "/repo/file.go")).toBe("cursor://file/repo/file.go");
    expect(buildExternalEditorUrl("zed", "", "/repo/a b.rs", 7)).toBe("zed://file/repo/a%20b.rs:7");
  });

  it("supports custom templates and rejects dangerous or invalid schemes", () => {
    expect(
      buildExternalEditorUrl("custom", "subl://open?url=file://{path}&line={line}", "/work/a.py", 15),
    ).toBe("subl://open?url=file:///work/a.py&line=15");
    expect(buildExternalEditorUrl("custom", "javascript:alert(1)", "/work/a.py")).toBeNull();
    expect(buildExternalEditorUrl("custom", "data:text/html,hi", "/work/a.py")).toBeNull();
    expect(buildExternalEditorUrl("custom", "not-a-scheme/{path}", "/work/a.py")).toBeNull();
    expect(buildExternalEditorUrl("vscode", "", "")).toBeNull();
  });
});
