import { hasScopedSurfaces } from "../lib/scoped-surfaces";
import { claimSessionLink } from "../lib/session-link";
import { useAppStore } from "./app-store";
import { preloadStatusSurface } from "./scoped-surfaces";
import { useUI } from "./ui-store";

/**
 * Start the first state read before React mounts. Wait for the authenticated
 * snapshot to decide which conversation to open (including a sub-agent in
 * its parent's tab). Pairing and bootstrap retries share this one listener.
 */
export function startInitialView(loadWorkspace: () => Promise<unknown>) {
  const linked = claimSessionLink();
  const stop = useAppStore.subscribe((state) => {
    if (state.authState !== "authenticated") return;
    stop();
    const ui = useUI.getState();
    ui.settleRestoredDraft(state.projects);
    if (linked) ui.openSession(linked);
    if (useUI.getState().mainView === "overview" && hasScopedSurfaces(state.features)) {
      void preloadStatusSurface();
    }
  });

  const ready = useAppStore.getState().bootstrap();
  if (linked || useUI.getState().mainView === "session") {
    // SessionView reports any load error when mounted. Only the local JS
    // chunk loads early. Session data still waits for authentication.
    void loadWorkspace().catch(() => undefined);
  }
  return ready;
}
