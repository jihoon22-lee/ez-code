import "./theme.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { AppShell } from "./components/AppShell";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { installUnsavedChangesGuard } from "./store/editor-buffers";

installUnsavedChangesGuard(window);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary scope="ez-code">
      <AppShell />
    </ErrorBoundary>
  </StrictMode>,
);
