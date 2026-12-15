import { describe, expect, it } from "vitest";
import { createCommitDrafts, createGitOperations } from "./git-panel-state";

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

describe("Git operations of a workspace", () => {
  const deferred = () => {
    let resolve!: () => void;
    let reject!: (err: Error) => void;
    const promise = new Promise<void>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  };

  it("shows a push as running whichever panel asks, and does not start a second one", async () => {
    const ops = createGitOperations();
    let heard = 0;
    ops.subscribe(() => heard++);
    const push = deferred();
    const first = ops.run("w", "push", () => push.promise);
    // The panel went and came back: a new mount reads the same state.
    expect(ops.get("w")).toEqual({ commit: false, remote: "push" });
    expect(ops.get("other")).toEqual({ commit: false, remote: "" });
    let again = 0;
    expect(await ops.run("w", "pull", async () => void again++)).toBe(false);
    expect(again).toBe(0);
    // A commit in the same workspace and a push in another are not held back.
    expect(await ops.run("w", "commit", async () => {})).toBe(true);
    expect(await ops.run("other", "push", async () => {})).toBe(true);
    push.resolve();
    expect(await first).toBe(true);
    expect(ops.get("w")).toEqual({ commit: false, remote: "" });
    expect(heard).toBeGreaterThanOrEqual(6);
  });

  it("ends a failed commit as not running and passes the failure on", async () => {
    const ops = createGitOperations();
    const commit = deferred();
    const run = ops.run("w", "commit", () => commit.promise);
    expect(ops.get("w").commit).toBe(true);
    commit.reject(new Error("refused"));
    await expect(run).rejects.toThrow("refused");
    expect(ops.get("w")).toEqual({ commit: false, remote: "" });
    // Unchanged state is the same object, so a subscribed panel does not re-render for nothing.
    expect(ops.get("w")).toBe(ops.get("x"));
  });

  it("tells a mounted panel when the message is cleared after a commit that ended elsewhere", () => {
    const drafts = createCommitDrafts();
    let heard = 0;
    drafts.subscribe(() => heard++);
    drafts.set("w", "fix: x");
    drafts.set("w", "");
    expect(heard).toBe(2);
  });
});
