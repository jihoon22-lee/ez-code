// Static render tests of the Project boundary's pieces. The web suite has no
// DOM (see ProjectTrust.test.tsx): what is shown is read from the markup.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

import type { AttentionItem } from "../lib/types";
import { AttentionCard } from "./AttentionCard";

function request(patch: Partial<AttentionItem> = {}): AttentionItem {
  return {
    id: "per_1",
    native: "s1",
    kind: "permission",
    session: "pv~s1",
    project: "a",
    workspace: "w1",
    provider: "pv",
    epoch: "e1",
    version: "v1",
    status: "pending",
    since: 1,
    title: "external_directory",
    resources: ["/home/u/b/*"],
    saveResources: ["/home/u/b/*"],
    decisions: ["once", "always", "reject"],
    fields: [],
    ...patch,
  };
}

describe("a request that names another Project", () => {
  const boundary = request({ title: "shell", boundary: "project", boundaryReason: "명령에 ‘B’ 프로젝트의 폴더 이름이 들어 있어 확인합니다.",
    decisions: ["once", "session", "reject"] });

  it("says why it asks and offers once, this session and reject with Y, S and N", () => {
    const html = renderToStaticMarkup(<AttentionCard item={boundary} inline hotkeyEnabled />);
    expect(html).toContain('data-boundary="project"');
    expect(html).toContain("명령에 ‘B’ 프로젝트의 폴더 이름이 들어 있어 확인합니다.");
    expect(html).toContain("이번만 허용");
    expect(html).toContain("이 세션에서 허용");
    expect(html).toContain('aria-keyshortcuts="S"');
    expect(html).toContain("거절");
    expect(html).not.toContain("계속 허용");
  });

  it("leaves every other request as it was", () => {
    const html = renderToStaticMarkup(<AttentionCard item={request()} inline hotkeyEnabled />);
    expect(html).not.toContain("data-boundary");
    expect(html).not.toContain("이 세션에서 허용");
    expect(html).toContain("계속 허용");
  });
});
