// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MediaAssetsPanel } from "./MediaAssetsPanel";
import { providerOfSessionKey, selectSessionStores } from "../../store/session-storage";

const media = vi.hoisted(() => ({ change: (_: { key: string }) => {}, unsubscribe: vi.fn() }));
vi.mock("../../store/app-store", () => ({
  streamBus: { onSessionAsset: (cb: typeof media.change) => { media.change = cb; return media.unsubscribe; } },
}));
const send = vi.fn();
let host: HTMLDivElement;
let root: Root;
const image = { id: "a", type: "image", name: "sample.png", contentUrl: "/api/local", bytes: 2048, width: 120, height: 45 };
const response = (assets: unknown[], next = "") => Response.json({ supported: true, assets, next });
beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  send.mockReset();
  media.unsubscribe.mockReset();
  vi.stubGlobal("fetch", send);
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  selectSessionStores([{ id: "oc" }]);
  vi.unstubAllGlobals();
});

function render(sessionKey = "oc~ses_1", storageScope = "original") {
  selectSessionStores([{ id: providerOfSessionKey(sessionKey), storageScope }]);
  return act(async () => root.render(<MediaAssetsPanel key={sessionKey + storageScope} sessionKey={sessionKey} storageScope={storageScope} />));
}

async function click(text: string) {
  const button = Array.from(document.querySelectorAll("button")).find((b) => b.getAttribute("aria-label") === text || b.textContent?.trim() === text)!;
  await act(async () => button.click());
}

it("opens only available content, appends the next page once and filters by type", async () => {
  send.mockResolvedValueOnce(response([image, { id: "b", type: "audio", name: "track.mp3", unavailableReason: "원본 없음" }], "two/next"))
      .mockResolvedValueOnce(response([image, { id: "c", type: "document", name: "guide.pdf", contentUrl: "/api/local2", bytes: 2500000 }]));
  await render();
  expect(send.mock.calls[0][1].headers["X-Ez-Session-Store"]).toBe("v1:original");
  expect(host.textContent).toContain("120×45");
  expect(host.textContent).toContain("2.0 KB");
  expect(host.textContent).toContain("원본 없음");
  expect(host.querySelector<HTMLButtonElement>('button[aria-label="track.mp3 미리보기"]')!.disabled).toBe(true);
  await click("sample.png 미리보기");
  const preview = document.querySelector('[role="dialog"]')!;
  expect(preview.querySelector('img[alt="sample.png"]')).not.toBeNull();
  expect(preview.querySelector("a[download]")?.getAttribute("download")).toBe("sample.png");
  expect(preview.contains(document.activeElement)).toBe(true);
  await click("닫기");
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  await click("미디어 더 보기");
  expect(send.mock.calls[1][0]).toContain("?cursor=two%2Fnext");
  expect(host.textContent).toContain("2.4 MB");
  expect(host.querySelectorAll("a[download]")).toHaveLength(2);
  await click("문서");
  expect(host.textContent).not.toContain(image.name);
  expect(host.querySelector("a[download]")?.getAttribute("download")).toBe("guide.pdf");
  await click("전체");
  await act(async () => { host.querySelector("img")!.dispatchEvent(new Event("error")); });
  expect(host.textContent).toContain("원본 파일을 읽지 못했습니다");
  expect(host.querySelectorAll("a[download]")).toHaveLength(1);
});

it("shows the disabled flag separately from a temporary error and an empty page", async () => {
  send.mockResolvedValueOnce(Response.json({ supported: false, assets: [], reason: "session_asset 꺼짐" }))
      .mockResolvedValueOnce(new Response("읽기 실패", { status: 502 }))
      .mockResolvedValueOnce(response([]));
  await render();
  expect(host.textContent).toContain("session_asset 꺼짐");
  await click("미디어 새로고침");
  expect(host.querySelector('[role="alert"]')?.textContent).toContain("읽기 실패");
  expect(host.textContent).not.toContain("session_asset 꺼짐");
  expect(host.textContent).not.toContain("미디어 에셋이 없습니다");
  await click("미디어 새로고침");
  expect(host.textContent).toContain("미디어 에셋이 없습니다");
});

it("ignores a delayed response from a previous store or a superseded SSE refresh", async () => {
  let complete!: (res: Response) => void;
  send.mockReturnValueOnce(new Promise((resolve) => { complete = resolve; }));
  await render();
  send.mockResolvedValueOnce(response([{ ...image, name: "new.png" }]));
  await render("oc~ses_1", "replacement");
  expect(media.unsubscribe).toHaveBeenCalledTimes(1);
  expect(send.mock.calls[0][1].signal.aborted).toBe(true);
  await act(async () => complete(response([image])));
  expect(host.textContent).toContain("new.png");
  expect(host.textContent).not.toContain("sample.png");
  await act(async () => media.change({ key: "oc~other" }));
  expect(send).toHaveBeenCalledTimes(2);
  send.mockReturnValueOnce(new Promise((resolve) => { complete = resolve; })).mockResolvedValueOnce(response([{ ...image, name: "latest.png" }]));
  await act(async () => media.change({ key: "oc~ses_1" }));
  await act(async () => media.change({ key: "oc~ses_1" }));
  await act(async () => complete(response([image])));
  expect(host.textContent).toContain("latest.png");
  expect(host.textContent).not.toContain("sample.png");
});
