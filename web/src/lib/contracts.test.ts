import { describe, expect, it } from "vitest";
import {
  buildFormReply,
  buildImportApplyBody,
  buildNativePromptBody,
  buildPermissionReply,
  buildQueueMutation,
  buildSessionControlBody,
  buildSurfaceAnswerBody,
  parseQueueResponse,
} from "./contracts";

describe("M1 backend strict JSON contracts (DisallowUnknownFields)", () => {
  it("builds permission replies using action (never decision)", () => {
    const body = buildPermissionReply({ epoch: "e1", version: "v1" }, "once");
    expect(body).toEqual({ epoch: "e1", version: "v1", action: "once" });
    expect("decision" in body).toBe(false);
  });

  it("builds form/question replies using action=answer + answers (never values)", () => {
    const answer = buildFormReply({ epoch: "e1", version: "v2" }, "answer", { q0: "yes" });
    expect(answer).toEqual({ epoch: "e1", version: "v2", action: "answer", answers: { q0: "yes" } });
    expect("values" in answer).toBe(false);

    const reject = buildFormReply({ epoch: "e1", version: "v2" }, "reject");
    expect(reject).toEqual({ epoch: "e1", version: "v2", action: "reject" });
    expect("answers" in reject).toBe(false);
  });

  it("builds queue mutations matching prompt_queue.go fields", () => {
    const add = buildQueueMutation({
      id: "0123456789abcdef0123456789abcdef",
      session: { project: "p1", workspace: "w1" },
      epoch: "e1",
      generation: "g1",
      action: "add",
      text: "next step",
    });
    expect(add).toEqual({
      id: "0123456789abcdef0123456789abcdef",
      project: "p1",
      workspace: "w1",
      epoch: "e1",
      generation: "g1",
      action: "add",
      text: "next step",
    });
    expect("requestId" in add).toBe(false);

    const rem = buildQueueMutation({
      id: "0123456789abcdef0123456789abcdef",
      session: { project: "p1", workspace: "w1" },
      epoch: "e1",
      generation: "g1",
      action: "remove",
      revision: 3,
    });
    expect(rem).toEqual({
      id: "0123456789abcdef0123456789abcdef",
      project: "p1",
      workspace: "w1",
      epoch: "e1",
      generation: "g1",
      action: "remove",
      revision: 3,
    });
  });

  it("parses raw array queue responses from GET /api/sessions/{key}/queue", () => {
    const rows = [
      { id: "a", session: "s", project: "p", workspace: "w", epoch: "e", generation: "g", text: "hi", state: "waiting", revision: 1 },
    ];
    expect(parseQueueResponse(rows)).toEqual(rows);
    expect(parseQueueResponse({ items: rows })).toEqual(rows);
    expect(parseQueueResponse(null)).toEqual([]);
  });

  it("attaches workspace to every native reference including slash commands", () => {
    const body = buildNativePromptBody({
      text: "run check",
      requestId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      session: { project: "p1", workspace: "ws-42" },
      epoch: "e1",
      generation: "g1",
      references: [
        { kind: "file", value: "README.md" },
        { kind: "command", value: "compact" },
      ],
      delivery: "steer",
    });
    expect(body.native).toEqual({
      delivery: "steer",
      references: [
        { kind: "file", value: "README.md", workspace: "ws-42" },
        { kind: "command", value: "compact", workspace: "ws-42" },
      ],
    });
  });

  it("says that the user wrote the command, and nothing when they did not", () => {
    const body = (typed?: boolean) => buildNativePromptBody({
      text: "all", requestId: "a", session: { project: "p", workspace: "w" }, epoch: "e", generation: "g",
      references: [{ kind: "command", value: "review" }], typed,
    }).native;
    const references = [{ kind: "command", value: "review", workspace: "w" }];
    expect(body(true)).toEqual({ references, typed: true });
    expect(body()).toEqual({ references });
    expect(body(false)).toEqual({ references });
  });

  it("names another Workspace on its references and the approvals they need", () => {
    const body = buildNativePromptBody({
      text: "비교해 줘",
      requestId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      session: { project: "p1", workspace: "ws-42" },
      epoch: "e1",
      generation: "g1",
      references: [
        { kind: "file", value: "README.md" },
        { kind: "file", value: "src/b.ts", workspace: "ws-b" },
        { kind: "session", value: "pv~s9", workspace: "ws-b" },
      ],
      grants: ["bt_1", "bt_2"],
    });
    expect(body.native).toEqual({
      references: [
        { kind: "file", value: "README.md", workspace: "ws-42" },
        { kind: "file", value: "src/b.ts", workspace: "ws-b" },
        { kind: "session", value: "pv~s9", workspace: "ws-b" },
      ],
      grants: ["bt_1", "bt_2"],
    });
  });

  it("sends no grants field without approvals, as an older Daemon expects", () => {
    const body = buildNativePromptBody({
      text: "x",
      requestId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      session: { project: "p1", workspace: "ws-42" },
      epoch: "e1",
      generation: "g1",
      references: [{ kind: "file", value: "README.md" }],
      grants: [],
    });
    expect(body.native).toEqual({ references: [{ kind: "file", value: "README.md", workspace: "ws-42" }] });
    expect(buildNativePromptBody({ text: "x", requestId: "a", session: { project: "p", workspace: "w" }, epoch: "e", generation: "g" }).native).toBeUndefined();
  });

  it("builds the session control body (interrupt, compact, background) with only epoch and generation", () => {
    // sessionControl decodes struct{ Epoch, Generation string } with DisallowUnknownFields.
    expect(buildSessionControlBody("ep-1", "gen-7")).toEqual({ epoch: "ep-1", generation: "gen-7" });
    expect(Object.keys(buildSessionControlBody("", ""))).toEqual(["epoch", "generation"]);
  });

  it("builds surface answer and import apply payloads matching Go structs", () => {
    expect(buildSurfaceAnswerBody("ver-1", { env: "prod" })).toEqual({
      action: "submit",
      version: "ver-1",
      values: { env: "prod" },
    });
    expect(
      buildImportApplyBody("provider-v2", "ep-1", [
        { directory: "/tmp/a", native: "ses_1" },
        { directory: "/tmp/b" },
      ]),
    ).toEqual({
      provider: "provider-v2",
      epoch: "ep-1",
      items: [
        { directory: "/tmp/a", native: "ses_1" },
        { directory: "/tmp/b" },
      ],
    });
  });
});
