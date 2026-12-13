import { describe, expect, it } from "vitest";
import { lifecycleToast } from "./provider-lifecycle";

const UNSAVED = "Provider를 종료했지만 저장소에 기록하지 못했습니다. 기록되기 전에 Daemon이 다시 시작되면 이 Provider도 다시 시작될 수 있습니다.";

describe("lifecycleToast", () => {
  it("reports a plain stop, start and restart as done", () => {
    expect(lifecycleToast("OpenCode", "stop", { lifecycle: "stopped" })).toEqual({ title: "OpenCode 종료 완료", kind: "success" });
    expect(lifecycleToast("OpenCode", "start", undefined)).toEqual({ title: "OpenCode 시작 완료", kind: "success" });
    expect(lifecycleToast("OpenCode", "restart", "")).toEqual({ title: "OpenCode 재시작 완료", kind: "success" });
  });

  it("shows the Daemon's sentence as a warning when the stop was not saved", () => {
    const t = lifecycleToast("OpenCode", "stop", { lifecycle: "stopped", unsaved: true, message: UNSAVED });
    expect(t.kind).toBe("error");
    expect(t.title).toBe("OpenCode 종료됨 · 저장소에 기록하지 못함");
    expect(t.detail).toBe(UNSAVED);
  });

  it("still warns when an unsaved stop comes without a message", () => {
    expect(lifecycleToast("OpenCode", "stop", { unsaved: true }).detail).toBe("종료 결정을 저장소에 기록하지 못했습니다.");
  });

  it("ignores unsaved on anything but a stop", () => {
    expect(lifecycleToast("OpenCode", "restart", { unsaved: true, message: UNSAVED }).kind).toBe("success");
  });
});
