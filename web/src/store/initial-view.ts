import { hasScopedSurfaces } from "../lib/scoped-surfaces";
import { useAppStore } from "./app-store";
import { showRoute, startNavigation } from "./navigation";
import type { Route } from "./route";
import { preloadStatusSurface } from "./scoped-surfaces";
import { useUI } from "./ui-store";

/**
 * Start the first state read before React mounts. The screen `asked` for by the
 * address waits for the authenticated snapshot: it says which Projects and
 * sessions there are, and in whose tab a sub-agent opens. Without one, the
 * stored screen stays. Pairing and bootstrap retries share this one listener.
 */
export function startInitialView(loadWorkspace: () => Promise<unknown>, asked: Route | null = null) {
  const stop = useAppStore.subscribe((state) => {
    if (state.authState !== "authenticated") return;
    stop();
    useUI.getState().settleRestoredDraft(state.projects);
    if (asked) showRoute(asked);
    startNavigation();
    if (useUI.getState().mainView === "overview" && hasScopedSurfaces(state.features)) {
      void preloadStatusSurface();
    }
  });

  const ready = useAppStore.getState().bootstrap();
  if ((asked?.view ?? useUI.getState().mainView) === "session") {
    // SessionView reports any load error when mounted. Only the local JS
    // chunk loads early. Session data still waits for authentication.
    void loadWorkspace().catch(() => undefined);
  }
  return ready;
}
