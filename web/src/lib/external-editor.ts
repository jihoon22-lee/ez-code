export type ExternalEditorPreset = "vscode" | "cursor" | "zed" | "custom";

export interface ExternalEditorOption {
  id: ExternalEditorPreset;
  label: string;
  schemeHint: string;
}

export const EXTERNAL_EDITOR_OPTIONS: ExternalEditorOption[] = [
  { id: "vscode", label: "VS Code", schemeHint: "vscode://file/…" },
  { id: "cursor", label: "Cursor", schemeHint: "cursor://file/…" },
  { id: "zed", label: "Zed", schemeHint: "zed://file/…" },
  { id: "custom", label: "사용자 지정", schemeHint: "예: jetbrains://idea/navigate/reference?path={path}" },
];

const BLOCKED_SCHEME = /^(?:javascript|data|vbscript|blob|about):/i;
const ALLOWED_CUSTOM_SCHEME = /^[a-z][a-z0-9+.-]*:/i;

function encodePathSegments(absPath: string): string {
  const normalized = absPath.replace(/\\/g, "/");
  const leadingSlash = normalized.startsWith("/") ? "/" : "";
  const encoded = normalized
    .replace(/^\/+/, "")
    .split("/")
    .map((seg) => encodeURIComponent(seg))
    .join("/");
  return leadingSlash + encoded;
}

/**
 * Builds an external editor URI (`vscode://`, `cursor://`, `zed://`, or custom template)
 * for an absolute local path and optional 1-based line number. Returns null when the path
 * is empty or a custom template uses a disallowed/missing URL scheme.
 */
export function buildExternalEditorUrl(
  preset: ExternalEditorPreset,
  template: string,
  absPath: string,
  line?: number,
): string | null {
  const trimmedPath = absPath.trim();
  if (!trimmedPath) return null;
  const lineNo = line && Number.isFinite(line) && line > 0 ? Math.floor(line) : undefined;
  const encodedPath = encodePathSegments(trimmedPath);
  const lineSuffix = lineNo ? `:${lineNo}` : "";

  switch (preset) {
    case "vscode":
      return `vscode://file${encodedPath.startsWith("/") ? encodedPath : "/" + encodedPath}${lineSuffix}`;
    case "cursor":
      return `cursor://file${encodedPath.startsWith("/") ? encodedPath : "/" + encodedPath}${lineSuffix}`;
    case "zed":
      return `zed://file${encodedPath.startsWith("/") ? encodedPath : "/" + encodedPath}${lineSuffix}`;
    case "custom": {
      const tpl = template.trim();
      if (!tpl || BLOCKED_SCHEME.test(tpl) || !ALLOWED_CUSTOM_SCHEME.test(tpl)) return null;
      return tpl
        .replaceAll("{path}", encodedPath)
        .replaceAll("{rawPath}", trimmedPath)
        .replaceAll("{line}", lineNo ? String(lineNo) : "1")
        .replaceAll("{col}", "1");
    }
    default:
      return null;
  }
}

export function externalEditorLabel(preset: ExternalEditorPreset): string {
  return EXTERNAL_EDITOR_OPTIONS.find((o) => o.id === preset)?.label ?? "외부 에디터";
}

export function openInExternalEditor(
  preset: ExternalEditorPreset,
  template: string,
  absPath: string,
  line?: number,
): string | null {
  const url = buildExternalEditorUrl(preset, template, absPath, line);
  if (!url) return null;
  if (typeof document !== "undefined") {
    const a = document.createElement("a");
    a.href = url;
    a.rel = "noopener noreferrer";
    a.style.display = "none";
    document.body.appendChild(a);
    a.click();
    a.remove();
  }
  return url;
}
