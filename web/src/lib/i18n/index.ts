import { useCallback, useEffect, useSyncExternalStore } from "react";
import { koMessages, type MessageCatalog, type MessageKey } from "./ko";

export type LocalePreference = "auto" | "ko" | "en";
export type ResolvedLocale = "ko" | "en";

export const LOCALE_OPTIONS: readonly LocalePreference[] = ["auto", "ko", "en"];

const catalogs: Partial<Record<ResolvedLocale, MessageCatalog>> = {
  ko: koMessages,
};

let loadingEn: Promise<MessageCatalog> | null = null;
let catalogVersion = 0;
const listeners = new Set<() => void>();

function notifyListeners() {
  catalogVersion += 1;
  for (const fn of listeners) fn();
}

function subscribeCatalogs(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

function getCatalogVersion() {
  return catalogVersion;
}

/** Detects Korean vs English from a BCP-47 language tag (or navigator.language). */
export function detectBrowserLocale(tag?: string): ResolvedLocale {
  let raw = tag;
  if (raw === undefined && typeof navigator !== "undefined") {
    raw = navigator.language || navigator.languages?.[0] || "";
  }
  const normalized = (raw ?? "").trim().toLowerCase();
  if (!normalized || normalized.startsWith("ko")) return "ko";
  return "en";
}

export function resolveLocale(pref: LocalePreference | undefined, browserTag?: string): ResolvedLocale {
  if (pref === "ko" || pref === "en") return pref;
  return detectBrowserLocale(browserTag);
}

/** Dynamically loads the English catalog chunk on demand so Korean users pay zero bundle cost. */
export async function ensureLocaleLoaded(locale: ResolvedLocale): Promise<MessageCatalog> {
  const cached = catalogs[locale];
  if (cached) return cached;
  if (!loadingEn) {
    loadingEn = import("./en").then((mod) => {
      catalogs.en = mod.enMessages;
      loadingEn = null;
      notifyListeners();
      return mod.enMessages;
    });
  }
  return loadingEn;
}

/** Synchronously registers a preloaded catalog (useful in tests). */
export function registerLocaleCatalog(locale: ResolvedLocale, catalog: MessageCatalog) {
  catalogs[locale] = catalog;
  notifyListeners();
}

export function interpolate(template: string, params?: Record<string, string | number>): string {
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (_, k: string) =>
    params[k] !== undefined ? String(params[k]) : `{${k}}`,
  );
}

export function translate(
  locale: ResolvedLocale,
  key: MessageKey,
  params?: Record<string, string | number>,
): string {
  const table = catalogs[locale] ?? koMessages;
  const template = table[key] ?? koMessages[key] ?? key;
  return interpolate(template, params);
}

export function intlTag(locale: ResolvedLocale): string {
  return locale === "en" ? "en-US" : "ko-KR";
}

export function formatLocaleDateTime(ms: number, locale: ResolvedLocale): string {
  if (!Number.isFinite(ms)) return "";
  return new Intl.DateTimeFormat(intlTag(locale), {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  }).format(new Date(ms));
}

export function formatLocaleDate(ms: number, locale: ResolvedLocale): string {
  if (!Number.isFinite(ms)) return "";
  return new Intl.DateTimeFormat(intlTag(locale), {
    year: "numeric",
    month: "short",
    day: "numeric",
  }).format(new Date(ms));
}

export function formatLocaleNumber(n: number, locale: ResolvedLocale): string {
  return new Intl.NumberFormat(intlTag(locale)).format(n);
}

export function formatLocaleUSD(usd: number, locale: ResolvedLocale): string {
  return new Intl.NumberFormat(intlTag(locale), {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: usd > 0 && usd < 0.01 ? 4 : 2,
  }).format(usd);
}

export function useResolvedLocale(pref: LocalePreference): ResolvedLocale {
  const resolved = resolveLocale(pref);
  useSyncExternalStore(subscribeCatalogs, getCatalogVersion, getCatalogVersion);
  useEffect(() => {
    if (resolved === "en" && !catalogs.en) {
      void ensureLocaleLoaded("en");
    }
  }, [resolved]);
  return resolved;
}

export function useTranslator(pref: LocalePreference) {
  const locale = useResolvedLocale(pref);
  useSyncExternalStore(subscribeCatalogs, getCatalogVersion, getCatalogVersion);
  const t = useCallback(
    (key: MessageKey, params?: Record<string, string | number>) => translate(locale, key, params),
    [locale],
  );
  return { locale, t };
}

export type { MessageCatalog, MessageKey } from "./ko";
