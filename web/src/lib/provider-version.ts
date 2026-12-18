import type { Provider } from "./types";

/**
 * Returns true when the Provider is an OpenCode v2 server running 2.6.3 or newer
 * (detected directly or applied via distribution.treatAs).
 */
export function isOpenCode263Provider(provider?: Provider): boolean {
  if (!provider) return false;
  if (provider.protocol && provider.protocol !== "v2") return false;
  const rawVer = provider.distribution?.applied || provider.version || "";
  const parts = rawVer.split(".").map((x) => Number.parseInt(x, 10));
  if (parts.length < 3 || parts.some((n) => Number.isNaN(n))) return false;
  const [maj, min, pat] = parts;
  return maj > 2 || (maj === 2 && (min > 6 || (min === 6 && pat >= 3)));
}
