import { describeApiError, type ErrorActionKind } from "./i18n/error-codes";
import { resolveLocale, useTranslator } from "./i18n";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";

export function useT() {
  const pref = useUI((s) => s.locale);
  return useTranslator(pref);
}

/** Displays a localized, actionable error toast for an ApiError or generic failure. */
export function toastApiError(
  err: unknown,
  fallbackTitle?: string,
  extra?: { onRetry?: () => void },
) {
  const ui = useUI.getState();
  const locale = resolveLocale(ui.locale);
  const info = describeApiError(err, locale, fallbackTitle);
  const runAction = (kind: ErrorActionKind) => {
    switch (kind) {
      case "providers":
        ui.openProviders();
        break;
      case "settings":
        ui.setSettingsOpen(true);
        break;
      case "usage":
        ui.openUsage();
        break;
      case "refresh":
        if (typeof window !== "undefined") window.location.reload();
        break;
      case "retry":
        extra?.onRetry?.();
        break;
    }
  };
  const action =
    info.action && (info.action.kind !== "retry" || extra?.onRetry)
      ? { label: info.action.label, run: () => runAction(info.action!.kind) }
      : undefined;
  toast(info.title, "error", info.detail, action);
}
