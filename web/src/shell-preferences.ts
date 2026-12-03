import { useEffect, useState, useSyncExternalStore } from "react";

function subscribe(listener: () => void) {
  window.addEventListener("storage", listener);
  window.addEventListener("ez-preference", listener);
  return () => {
    window.removeEventListener("storage", listener);
    window.removeEventListener("ez-preference", listener);
  };
}

export function usePreference(key: string, fallback = "") {
  const value = useSyncExternalStore(subscribe, () => localStorage.getItem(key) ?? fallback);
  function save(next: string) {
    if (localStorage.getItem(key) === next) return;
    localStorage.setItem(key, next);
    window.dispatchEvent(new Event("ez-preference"));
  }
  return [value, save] as const;
}

export function readNumbers(raw: string): Record<string, number> {
  try {
    const value = JSON.parse(raw);
    return Object.fromEntries(Object.entries(value).filter(([, n]) => typeof n === "number")) as Record<string, number>;
  } catch {
    return {};
  }
}

export function useTheme() {
  const [theme, setTheme] = usePreference("ez.theme", "system");
  useEffect(() => {
    document.documentElement.dataset.theme = theme;
  }, [theme]);
  return [theme, setTheme] as const;
}

export function useSeenSession(key: string, updated?: number) {
  const [raw, save] = usePreference("ez.seen");
  const [visible, setVisible] = useState(!document.hidden);
  useEffect(() => {
    const change = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", change);
    return () => document.removeEventListener("visibilitychange", change);
  }, []);
  useEffect(() => {
    if (!visible || !key || updated === undefined) return;
    const seen = readNumbers(localStorage.getItem("ez.seen") ?? "");
    if (seen[key] >= updated) return;
    delete seen[key];
    seen[key] = updated;
    save(JSON.stringify(Object.fromEntries(Object.entries(seen).slice(-10000))));
  }, [key, updated, visible]);
  return raw;
}
