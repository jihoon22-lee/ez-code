import { describe, expect, it } from "vitest";
import { APPROVAL_LIFE_MS, approvedGrants, hasApprovals, rememberApproval } from "./boundary-transfers";

describe("approvals of content from another Project", () => {
  it("are named by the session's prompts that carry what they approve", () => {
    rememberApproval({ id: "bt_1", session: "pv~a", kind: "file", value: "b.ts", sourceWorkspace: "wB" }, 1000);
    rememberApproval({ id: "bt_2", session: "pv~a", kind: "session", value: "pv~s", sourceWorkspace: "wB" }, 1000);
    const refs = [
      { kind: "file", value: "b.ts", workspace: "wB" },
      { kind: "session", value: "pv~s", workspace: "wB" },
    ];
    expect(approvedGrants("pv~a", refs, 2000)).toEqual(["bt_1", "bt_2"]);
    // Another session's prompt names none of them.
    expect(approvedGrants("pv~other", refs, 2000)).toEqual([]);
    // Nor does a reference to the same path in another Workspace.
    expect(approvedGrants("pv~a", [{ kind: "file", value: "b.ts", workspace: "wC" }], 2000)).toEqual([]);
  });

  it("are dropped when the Daemon would have dropped them", () => {
    rememberApproval({ id: "bt_old", session: "pv~b", kind: "file", value: "b.ts", sourceWorkspace: "wB" }, 0);
    expect(hasApprovals("pv~b", APPROVAL_LIFE_MS - 1)).toBe(true);
    expect(approvedGrants("pv~b", [{ kind: "file", value: "b.ts", workspace: "wB" }], APPROVAL_LIFE_MS)).toEqual([]);
    expect(hasApprovals("pv~b", APPROVAL_LIFE_MS)).toBe(false);
  });
});
