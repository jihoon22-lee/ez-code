// @vitest-environment happy-dom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Provider, Session } from "../lib/types";
import { useSessionAudio } from "../lib/session-audio";
import { VoiceControls } from "./VoiceControls";
import { baseProvider } from "../lib/wire-fixtures";

const notify = vi.hoisted(() => vi.fn());
vi.mock("../store/toast-store", () => ({ toast: notify }));

const provider: Provider = {
  ...baseProvider, id: "oc", protocol: "v2", name: "local", version: "2.6.3", epoch: "a",
  capabilities: { ...baseProvider.capabilities, audioGeneration: true },
  models: [], agents: [], lifecycle: "running", health: { process: true, api: true, stream: false }, storageScope: "one",
};
const session: Session = {
  key: "oc~ses_a", native: "ses_a", provider: "oc", project: "a", workspace: "main", title: "audio",
  storageScope: "one", updated: 1, status: "idle", agent: "", attention: { known: true, permissions: 0, questions: 0 },
};
const send = vi.fn();
const text = vi.fn();
const stop = vi.fn();
const stream = { getTracks: () => [{ stop }] };
const listen = vi.fn();
const single = { speech: ["fixture/voice"], transcription: ["fixture/listen"] };
let recorder: Recorder;
class Recorder {
  state = "inactive";
  mimeType = "audio/webm; codecs=opus";
  onstop?: () => void;
  ondataavailable?: (event: { data: Blob }) => void;
  onerror?: () => void;
  stream = stream;
  constructor() { recorder = this; }
  static isTypeSupported(type: string) { return type === "audio/webm"; }
  start() { this.state = "recording"; }
  stop() {
    this.state = "inactive";
    this.ondataavailable?.({ data: new Blob(["sample"]) });
    this.onstop?.();
  }
}
function Harness({ row, enabled = true }: { row: Session; enabled?: boolean }) {
  const audio = useSessionAudio(row, provider, enabled);
  const [settings, setSettings] = useState(false);
  return audio && (
    <>
      <button type="button" aria-label="음성 모델" onClick={() => setSettings(true)} />
      <VoiceControls key={audio.scope} audio={audio} session={row} onText={text} settings={settings} onSettings={setSettings} />
    </>
  );
}
let root: Root;
let host: HTMLElement;
const button = (label: string) => document.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`);
const click = async (label: string) => act(async () => { button(label)!.click(); });
async function render(row: Session = session, enabled = true) {
  await act(async () => root.render(<Harness row={row} enabled={enabled} />));
}

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  send.mockReset().mockImplementation(async () => Response.json(single));
  text.mockReset();
  stop.mockReset();
  notify.mockReset();
  listen.mockReset().mockResolvedValue(stream);
  vi.stubGlobal("fetch", send);
  vi.stubGlobal("MediaRecorder", Recorder);
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia: listen } });
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("queries only a supported daemon, retries an empty startup catalog and names unavailable features", async () => {
  vi.useFakeTimers();
  await render(session, false);
  expect(send).not.toHaveBeenCalled();
  send.mockImplementation(async () => Response.json({ speech: [], transcription: [] }));
  await render();
  expect(send).toHaveBeenCalledOnce();
  await act(async () => { await vi.advanceTimersByTimeAsync(1900); });
  expect(send).toHaveBeenCalledTimes(2);
  expect(button("음성 입력")).toBeNull();
  await click("음성 모델");
  expect(document.body.textContent).toContain("사용할 수 있는 모델이 없습니다");
  const reload = Array.from(document.querySelectorAll("button")).find((b) => b.textContent === "다시 확인");
  send.mockImplementation(async () => new Response("단절", { status: 502 }));
  await act(async () => { reload!.click(); });
  expect(document.querySelector('[role="alert"]')?.textContent).toContain("단절");
  expect(listen).not.toHaveBeenCalled();
});

it("requires a choice when there is more than one model and scopes it to the current store", async () => {
  send.mockImplementation(async () => Response.json({ speech: [], transcription: ["a/one", "b/two"] }));
  await render();
  expect(button("음성 입력")).toBeNull();
  await click("음성 모델");
  const select = document.querySelector<HTMLSelectElement>('select[aria-label="음성 입력 모델"]')!;
  await act(async () => {
    select.value = "b/two";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(button("음성 입력")?.title).toContain("b/two");
  await render({ ...session, storageScope: "other" });
  expect(button("음성 입력")).toBeNull();
  expect(send.mock.calls.at(-1)?.[1].headers["X-Ez-Session-Store"]).toBe("v1:other");
});

it("sends just the recording with its model, scope and MIME after stop, then inserts its transcript", async () => {
  await render();
  await click("음성 입력");
  expect(button("녹음 중지")).not.toBeNull();
  expect(send).toHaveBeenCalledTimes(1);
  send.mockResolvedValueOnce(Response.json({ text: " 인식 결과 " }));
  await click("녹음 중지");
  await act(async () => {
    await vi.waitFor(() => expect(text).toHaveBeenCalledOnce(), { timeout: 3000 });
  });
  const [path, request] = send.mock.calls[1];
  expect(path).toBe("/api/providers/oc/audio/transcription");
  expect(request.headers["X-Ez-Session-Store"]).toBe("v1:one");
  expect(JSON.parse(request.body)).toEqual({
    project: "a", workspace: "main", model: "fixture/listen", audio: "c2FtcGxl", mime: "audio/webm",
  });
  expect(text).toHaveBeenCalledWith("인식 결과");
  expect(stop).toHaveBeenCalledOnce();
});

it("can end a recording whose model was taken away meanwhile", async () => {
  send.mockImplementation(async () => Response.json({ speech: [], transcription: ["a/one", "b/two"] }));
  await render();
  const pick = async (model: string) => {
    const select = document.querySelector<HTMLSelectElement>('select[aria-label="음성 입력 모델"]')!;
    await act(async () => {
      select.value = model;
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
  };
  await click("음성 모델");
  await pick("a/one");
  await click("음성 입력");
  await pick("");
  expect(recorder.state).toBe("recording");
  send.mockResolvedValueOnce(Response.json({ text: "끝까지" }));
  await click("녹음 중지");
  await act(async () => { await vi.waitFor(() => expect(text).toHaveBeenCalledExactlyOnceWith("끝까지"), { timeout: 3000 }); });
  expect(JSON.parse(send.mock.calls.at(-1)![1].body).model).toBe("a/one");
  expect(button("음성 입력")).toBeNull();
});

it("disposes the microphone on switch without sending buffered chunks", async () => {
  await render();
  await click("음성 입력");
  expect(recorder.state).toBe("recording");
  await render({ ...session, key: "oc~ses_b", native: "ses_b", readOnlyReview: true });
  expect(stop).toHaveBeenCalledOnce();
  expect(text).not.toHaveBeenCalled();
  expect(send.mock.calls.every(([, options]) => options.method === "GET")).toBe(true);
  expect(button("음성 입력")).toBeNull();
  await click("음성 모델");
  expect(document.querySelector('[aria-label="음성 입력 모델"]')).toBeNull();
});

it("stops a device granted after leaving the session", async () => {
  let grant!: (value: typeof stream) => void;
  const promise = new Promise<typeof stream>((resolve) => { grant = resolve; });
  listen.mockReturnValue(promise);
  await render();
  await click("음성 입력");
  await render(session, false);
  await act(async () => { grant(stream); });
  expect(stop).toHaveBeenCalledOnce();
  expect(send).toHaveBeenCalledOnce();
});

it("reports a denied microphone, stream interruption and size limit without posting", async () => {
  await render();
  listen.mockRejectedValueOnce(new Error("denied"));
  await click("음성 입력");
  expect(notify).toHaveBeenLastCalledWith(expect.stringContaining("마이크 권한"), "error");
  await click("음성 입력");
  await act(async () => recorder.onerror?.());
  expect(stop).toHaveBeenCalledOnce();
  await click("음성 입력");
  await act(async () => recorder.ondataavailable?.({ data: { size: 10 * 1024 * 1024 + 1 } as Blob }));
  expect(stop).toHaveBeenCalledTimes(2);
  expect(notify).toHaveBeenLastCalledWith(expect.stringContaining("10MB"), "error");
  expect(send).toHaveBeenCalledOnce();
});
