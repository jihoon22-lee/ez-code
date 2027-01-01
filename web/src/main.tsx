import "./theme.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { startInitialView } from "./store/initial-view";
import { AppShell, loadSessionWorkspace } from "./components/AppShell";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { installPreloadErrorHandler, showReloadOffer } from "./lib/preload-error";
import { safeStorage } from "./lib/safe-storage";
import { editorBuffers, installUnsavedChangesGuard } from "./store/editor-buffers";
import { settleAddress } from "./store/navigation";
import { hasUnsentTransfers } from "./store/pending-prompts";
import { parseRoute } from "./store/route";
import { startSharedState } from "./store/shared-state";

installUnsavedChangesGuard(window, hasUnsentTransfers);
// After a deploy the open page asks for chunk files that are gone.
installPreloadErrorHandler({
  target: window,
  storage: safeStorage(window, "sessionStorage"),
  hasUnsavedEdits: () => editorBuffers.dirty().length > 0 || hasUnsentTransfers(),
  reload: () => {
    // The file of a screen that was just opened can be missed before its address is written.
    settleAddress();
    window.location.reload();
  },
  offer: () => showReloadOffer(document, () => window.location.reload()),
});

// Pins and drafts follow the user to their other devices.
startSharedState();
void startInitialView(loadSessionWorkspace, parseRoute(window.location.href));

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary scope="ez-code">
      <AppShell />
    </ErrorBoundary>
  </StrictMode>,
);
