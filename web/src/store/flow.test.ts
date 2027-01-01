// What the Daemon tells of a Workspace has those that show its flow read it again.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { flowOf, forgetFlows } from "../../tests/flow-fixture";
import { connectEventStream, disconnectEventStream } from "./app-store";
import { workspaceFlow } from "./flow";

let heard: Record<string, (ev: { data: string }) => void>;
const reads: string[] = [];

beforeEach(() => {
  vi.useFakeTimers();
  heard = {};
  reads.length = 0;
  vi.stubGlobal("EventSource", class {
    addEventListener(name: string, fn: (ev: { data: string }) => void) {
      heard[name] = fn;
    }
    close() {}
  });
  vi.stubGlobal("fetch", async (url: string) => {
    if (url.endsWith("/flow")) reads.push(url);
    return Response.json(flowOf());
  });
  forgetFlows();
  connectEventStream([]);
});
afterEach(() => {
  disconnectEventStream();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const told = async (name: string, data: unknown) => {
  heard[name]({ data: JSON.stringify(data) });
  await vi.advanceTimersByTimeAsync(200);
};

it.each([
  ["flow", { workspace: "w" }],
  ["command", { id: "r", project: "p", workspace: "w", command: "c", kind: "check", name: "시험", state: "failed", exit: 1, created: 1 }],
  ["workspace-changed", { workspace: "w" }],
])("after %s", async (name, data) => {
  const stop = workspaceFlow.subscribe("w", () => {});
  await vi.advanceTimersByTimeAsync(0);
  expect(reads).toEqual(["/api/workspaces/w/flow"]);
  await told(name, { ...data, workspace: "elsewhere" });
  expect(reads).toHaveLength(1);
  await told(name, data);
  expect(reads).toHaveLength(2);
  stop();
});
