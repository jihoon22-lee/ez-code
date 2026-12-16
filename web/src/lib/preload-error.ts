import type { StorageLike } from "./safe-storage";
import { trySetItem } from "./safe-storage";

// After a deploy the page that is open still points at chunk files that are
// gone. Vite reports that as `vite:preloadError`; unhandled, the screen
// stays blank or a panel never appears.

export const PRELOAD_RELOAD_KEY = "ez-code-preload-reload";
/** sessionStorage outlives a reload, so a reload counts as "just tried" only for this long. */
export const PRELOAD_RELOAD_WINDOW_MS = 60_000;

/**
 * One automatic reload per page load, and never over unsaved edits. After
 * that the user is offered the reload, so a deploy that is really broken
 * cannot loop.
 */
export function preloadErrorAction(state: { reloadedBefore: boolean; unsavedEdits: boolean }): "reload" | "offer" {
  return state.reloadedBefore || state.unsavedEdits ? "offer" : "reload";
}

export function installPreloadErrorHandler(deps: {
  target: { addEventListener: (type: string, listener: (event: { preventDefault: () => void }) => void) => void };
  /** sessionStorage; null when it cannot remember anything, which means no automatic reload. */
  storage: StorageLike | null;
  hasUnsavedEdits: () => boolean;
  reload: () => void;
  offer: () => void;
  now?: () => number;
}) {
  const now = deps.now ?? Date.now;
  deps.target.addEventListener("vite:preloadError", (event) => {
    let reloadedBefore = false;
    try {
      const at = Number(deps.storage?.getItem(PRELOAD_RELOAD_KEY));
      reloadedBefore = Number.isFinite(at) && at > 0 && now() - at < PRELOAD_RELOAD_WINDOW_MS;
    } catch {
      reloadedBefore = true;
    }
    const remembered = !reloadedBefore && trySetItem(deps.storage, PRELOAD_RELOAD_KEY, String(now()));
    const action = remembered ? preloadErrorAction({ reloadedBefore, unsavedEdits: deps.hasUnsavedEdits() }) : "offer";
    // Cancelling the event makes Vite resolve the failed import to undefined
    // instead of rejecting it. That is fine only when the page is about to
    // reload. When the reload is just offered, the import must still reject,
    // so the code that asked for it (a lazy panel, the editor) sees a chunk
    // load error and can say so.
    if (action === "reload") {
      event.preventDefault();
      deps.reload();
    } else {
      deps.offer();
    }
  });
}

/**
 * A banner the page can show without React, which may be the thing that failed
 * to load. It lies over the top of the page, header included, so it can be
 * closed: the area that failed says the same, and the header's way back to
 * 전체 프로젝트 must stay reachable.
 */
export function showReloadOffer(doc: Document, reload: () => void) {
  if (doc.getElementById("ez-code-reload-offer")) return;
  const bar = doc.createElement("div");
  bar.id = "ez-code-reload-offer";
  bar.setAttribute("role", "alert");
  bar.style.cssText =
    "position:fixed;left:0;right:0;top:0;z-index:2147483647;display:flex;gap:12px;align-items:center;justify-content:center;" +
    "padding:10px 16px;background:#7f1d1d;color:#fff;font:13px system-ui,sans-serif";
  const text = doc.createElement("span");
  text.textContent = "앱 일부를 불러오지 못했습니다. 새 버전으로 업데이트되었을 수 있습니다.";
  const button = doc.createElement("button");
  button.type = "button";
  button.textContent = "새로고침";
  button.style.cssText = "padding:4px 12px;border-radius:6px;border:0;cursor:pointer";
  button.addEventListener("click", reload);
  const close = doc.createElement("button");
  close.type = "button";
  close.textContent = "닫기";
  close.style.cssText = "padding:4px 12px;border-radius:6px;border:1px solid rgba(255,255,255,.5);background:transparent;color:inherit;cursor:pointer";
  close.addEventListener("click", () => bar.remove());
  bar.append(text, button, close);
  doc.body.append(bar);
}
