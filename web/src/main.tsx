import "./theme.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { startInitialView } from "./store/initial-view";
import { AppShell, loadSessionWorkspace } from "./components/AppShell";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { installPreloadErrorHandler, showReloadOffer } from "./lib/preload-error";
import { safeStorage } from "./lib/safe-storage";
import { captureSessionLink } from "./lib/session-link";
import { editorBuffers, installUnsavedChangesGuard } from "./store/editor-buffers";
import { hasUnsentTransfers } from "./store/pending-prompts";
import { startSharedState } from "./store/shared-state";

// A push notification's link (?session=<key>): off the address now, opened
// once the first authenticated snapshot is in.
captureSessionLink(window.location, window.history);
installUnsavedChangesGuard(window, hasUnsentTransfers);
// After a deploy the open page asks for chunk files that are gone.
installPreloadErrorHandler({
  target: window,
  storage: safeStorage(window, "sessionStorage"),
  hasUnsavedEdits: () => editorBuffers.dirty().length > 0 || hasUnsentTransfers(),
  reload: () => window.location.reload(),
  offer: () => showReloadOffer(document, () => window.location.reload()),
});

// Pins and drafts follow the user to their other devices.
startSharedState();
void startInitialView(loadSessionWorkspace);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary scope="ez-code">
      <AppShell />
    </ErrorBoundary>
  </StrictMode>,
);
