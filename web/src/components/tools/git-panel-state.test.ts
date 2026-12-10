import { describe, expect, it } from "vitest";
import { createCommitDrafts } from "./git-panel-state";

describe("commit message drafts", () => {
  it("keeps an unfinished message with the workspace it was typed for", () => {
    const drafts = createCommitDrafts();
    drafts.set("worktree-a", "fix: half written");
    // The panel now shows another worktree: it starts with its own (empty) message.
    expect(drafts.get("worktree-b")).toBe("");
    drafts.set("worktree-b", "feat: other work");
    // Back on the first one, its message is there and the other's is not.
    expect(drafts.get("worktree-a")).toBe("fix: half written");
    expect(drafts.get("worktree-b")).toBe("feat: other work");
  });

  it("forgets a message once it is committed or cleared", () => {
    const drafts = createCommitDrafts();
    drafts.set("w", "message");
    drafts.set("w", "");
    expect(drafts.get("w")).toBe("");
  });

  it("is bounded and drops the workspace written longest ago", () => {
    const drafts = createCommitDrafts(2);
    drafts.set("a", "1");
    drafts.set("b", "2");
    drafts.set("a", "1 again");
    drafts.set("c", "3");
    expect(drafts.get("b")).toBe("");
    expect(drafts.get("a")).toBe("1 again");
    expect(drafts.get("c")).toBe("3");
  });

  it("keeps nothing without a workspace", () => {
    const drafts = createCommitDrafts();
    drafts.set("", "orphan");
    expect(drafts.get("")).toBe("");
  });
});
