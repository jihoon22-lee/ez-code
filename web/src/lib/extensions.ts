// Pure helpers for the 확장 (extensions) tab. Kept free of React so Vitest covers them.

export type McpStatus = "connected" | "pending" | "disabled" | "failed" | "needs_auth" | "";
export type McpOrigin = "managed" | "config" | "runtime";
export type SkillOrigin = "builtin" | "managed" | "profile" | "other";
export type ApplyState = "live" | "pending" | "saved" | "failed";

export interface McpDefinitionView {
  type: "local" | "remote" | string;
  command?: string[];
  environment?: string[];
  url?: string;
  headers?: string[];
  oauth?: boolean;
  disabled?: boolean;
  cwd?: string;
  protocol?: string;
}

export interface McpTool {
  name: string;
  title?: string;
  description?: string;
  inputSchema?: unknown;
}

export interface McpToolList {
  name: string;
  tools: McpTool[];
  serverInfo?: { name?: string; title?: string; version?: string };
  protocolVersion?: string;
  truncated?: boolean;
  fetchedAt: number;
  cached?: boolean;
}

export interface ImpactItem {
  project?: string;
  title: string;
  key?: string;
  reason: string;
}

export interface ApplyResult {
  state: ApplyState;
  message?: string;
  affected?: ImpactItem[];
  confirmation?: string;
}

export interface SkillDetail {
  id: string;
  name: string;
  description?: string;
  path?: string;
  origin: SkillOrigin;
  editable: boolean;
  content?: string;
}

const MCP_STATUS: Record<string, { label: string; tone: Tone }> = {
  connected: { label: "연결됨", tone: "success" },
  pending: { label: "연결 중", tone: "accent" },
  disabled: { label: "꺼짐", tone: "muted" },
  failed: { label: "실패", tone: "danger" },
  needs_auth: { label: "인증 필요", tone: "warning" },
};

export type Tone = "success" | "accent" | "muted" | "danger" | "warning";

export function mcpStatusMeta(status: string | undefined, online: boolean): { label: string; tone: Tone } {
  if (status && MCP_STATUS[status]) return MCP_STATUS[status];
  if (!online) return { label: "Provider 꺼짐", tone: "muted" };
  return { label: "적용 전", tone: "warning" };
}

export const toneClass: Record<Tone, string> = {
  success: "text-success border-success/30 bg-success/10",
  accent: "text-accent border-accent/30 bg-accent/10",
  muted: "text-faint border-border bg-panel2",
  danger: "text-danger border-danger/30 bg-danger/10",
  warning: "text-warning border-warning/35 bg-warning/10",
};

export const toneDot: Record<Tone, string> = {
  success: "bg-success",
  accent: "bg-accent",
  muted: "bg-faint/60",
  danger: "bg-danger",
  warning: "bg-warning",
};

export function mcpOriginLabel(origin?: string): string {
  switch (origin) {
    case "managed":
      return "ez-code 관리";
    case "config":
      return "설정 파일";
    case "runtime":
      return "실행 중 추가";
    default:
      return "알 수 없음";
  }
}

export function skillOriginLabel(origin?: string): string {
  switch (origin) {
    case "builtin":
      return "기본 제공";
    case "managed":
      return "ez-code 관리";
    case "profile":
      return "프로필";
    default:
      return "외부";
  }
}

/** A short, useful form of a skill's file path: skills/<name>/SKILL.md. */
export function skillPathLabel(path: string): string {
  const parts = path.split("/").filter(Boolean);
  const at = parts.lastIndexOf("skills");
  return at >= 0 ? parts.slice(at).join("/") : parts.slice(-2).join("/");
}

export function pluginSourceLabel(source?: string): string {
  switch (source) {
    case "builtin":
      return "기본 제공";
    case "local":
      return "로컬";
    case "package":
      return "패키지";
    case "sdk":
      return "SDK";
    default:
      return source || "";
  }
}

/**
 * Split a command line like a POSIX shell would for words and quotes, without
 * expansion: 'single', "double" with \" \\ escapes, and backslash escapes.
 */
export function splitCommandLine(input: string): { args: string[]; error?: string } {
  const args: string[] = [];
  let current = "";
  let inWord = false;
  let quote: "'" | '"' | null = null;
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (quote === "'") {
      if (ch === "'") quote = null;
      else current += ch;
      continue;
    }
    if (quote === '"') {
      if (ch === '"') quote = null;
      else if (ch === "\\" && i + 1 < input.length && ['"', "\\", "$", "`"].includes(input[i + 1])) current += input[++i];
      else current += ch;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      inWord = true;
    } else if (ch === "\\") {
      if (i + 1 < input.length) {
        current += input[++i];
        inWord = true;
      }
    } else if (/\s/.test(ch)) {
      if (inWord) args.push(current);
      current = "";
      inWord = false;
    } else {
      current += ch;
      inWord = true;
    }
  }
  if (quote) return { args: [], error: "따옴표가 닫히지 않았습니다." };
  if (/(^|[^\\])(\\\\)*\\$/.test(input)) return { args: [], error: "명령이 \\로 끝났습니다. 문자 \\를 쓰려면 \\\\로 입력하세요." };
  if (inWord) args.push(current);
  return { args };
}

/** Inverse of splitCommandLine for editing a stored argument array. */
export function joinCommandLine(args: string[]): string {
  return args
    .map((arg) => (arg !== "" && /^[A-Za-z0-9_@%+=:,./-]+$/.test(arg) ? arg : `'${arg.replace(/'/g, `'\\''`)}'`))
    .join(" ");
}

export const MCP_NAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
export const SKILL_NAME_PATTERN = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const ENV_NAME_PATTERN = /^[A-Za-z_][A-Za-z0-9_]{0,127}$/;
const HEADER_NAME_PATTERN = /^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,128}$/;

export interface KeyValueRow {
  key: string;
  value: string;
  /** The server already stores a value; empty input keeps it. */
  stored: boolean;
}

export interface McpForm {
  name: string;
  type: "local" | "remote";
  command: string;
  url: string;
  env: KeyValueRow[];
  headers: KeyValueRow[];
  /** The stored server being edited: stored secrets stay with its destination. */
  baseline?: { type: "local" | "remote"; url: string; command: string[] };
}

/** How the Daemon shows a stored secret. In a URL query it means "keep the stored value". */
export const MASK = "•••";

export function emptyMcpForm(): McpForm {
  return { name: "", type: "local", command: "", url: "", env: [], headers: [] };
}

export function mcpFormFromDefinition(name: string, def: McpDefinitionView): McpForm {
  const type = def.type === "remote" ? "remote" : "local";
  return {
    name,
    type,
    command: joinCommandLine(def.command ?? []),
    url: def.url ?? "",
    env: (def.environment ?? []).map((key) => ({ key, value: "", stored: true })),
    headers: (def.headers ?? []).map((key) => ({ key, value: "", stored: true })),
    baseline: { type, url: def.url ?? "", command: def.command ?? [] },
  };
}

function urlOrigin(raw: string): string {
  try {
    return new URL(raw).origin.toLowerCase();
  } catch {
    return "";
  }
}

/** True when the URL still carries stored query values shown as •••. */
export function urlKeepsStoredValues(url: string): boolean {
  return url.includes(MASK);
}

/**
 * Why stored secrets cannot be kept: the server moved to another origin or
 * program. Mirrors the Daemon, which refuses to send them elsewhere.
 */
export function retargetReason(form: McpForm): string {
  const base = form.baseline;
  if (!base || base.type !== form.type) return form.type === "local" ? "실행 명령이 바뀌어" : "서버 주소가 바뀌어";
  if (form.type === "local") {
    // The whole command, not just the launcher (npx, uvx …) that usually comes first.
    const args = splitCommandLine(form.command).args;
    return args.length === base.command.length && args.every((arg, i) => arg === base.command[i]) ? "" : "실행 명령이 바뀌어";
  }
  return urlOrigin(form.url) === urlOrigin(base.url) ? "" : "서버 주소가 바뀌어";
}

/** Korean validation messages keyed by field; empty when the form can be sent. */
export function validateMcpForm(form: McpForm, creating: boolean): Record<string, string> {
  const errors: Record<string, string> = {};
  if (creating && !MCP_NAME_PATTERN.test(form.name)) {
    errors.name = "영문·숫자로 시작하고 영문·숫자·_- 조합 64자 이하로 입력하세요.";
  }
  if (form.type === "local") {
    const parsed = splitCommandLine(form.command);
    if (parsed.error) errors.command = parsed.error;
    else if (parsed.args.length === 0) errors.command = "실행할 명령을 입력하세요.";
  } else {
    try {
      const url = new URL(form.url);
      if (url.protocol !== "http:" && url.protocol !== "https:") errors.url = "http:// 또는 https:// 주소를 입력하세요.";
      else if (url.username || url.password) errors.url = "URL에 계정 정보를 넣지 말고 헤더로 입력하세요.";
      else if (urlKeepsStoredValues(form.url)) {
        const query = form.url.indexOf("?");
        const beforeQuery = query < 0 ? form.url : form.url.slice(0, query);
        if (!form.baseline?.url.includes(MASK)) errors.url = `${MASK}는 저장된 값을 유지할 때만 쓸 수 있습니다. 값을 입력하세요.`;
        else if (beforeQuery.includes(MASK)) errors.url = `${MASK}는 쿼리 값 자리에만 쓸 수 있습니다.`;
        else if (retargetReason(form)) errors.url = `서버 주소가 바뀌어 ${MASK}로 표시된 저장 값을 쓸 수 없습니다. 값을 입력하세요.`;
      }
    } catch {
      errors.url = "http:// 또는 https:// 로 시작하는 서버 URL을 입력하세요.";
    }
  }
  const rows = form.type === "local" ? form.env : form.headers;
  const pattern = form.type === "local" ? ENV_NAME_PATTERN : HEADER_NAME_PATTERN;
  const label = form.type === "local" ? "환경 변수" : "헤더";
  const moved = retargetReason(form);
  const seen = new Set<string>();
  rows.forEach((row, i) => {
    if (!row.key && !row.value) return;
    if (!pattern.test(row.key)) errors[`row${i}`] = `${label} 이름 형식을 확인하세요.`;
    else if (seen.has(row.key)) errors[`row${i}`] = `같은 ${label} 이름이 두 번 있습니다.`;
    else if (!row.stored && row.value === "") errors[`row${i}`] = "값을 입력하세요.";
    else if (row.stored && row.value === "" && moved) errors[`row${i}`] = `${moved} 저장된 값을 다시 입력하세요.`;
    else if (/[\r\n\0]/.test(row.value)) errors[`row${i}`] = "값에 줄바꿈을 넣을 수 없습니다.";
    else if (row.value.includes(MASK)) errors[`row${i}`] = `값에 ${MASK}를 쓸 수 없습니다. 저장된 값을 유지하려면 비워 두세요.`;
    seen.add(row.key);
  });
  return errors;
}

/** Request body for PUT /mcp/{name} or the connection test. A null value keeps the stored secret. */
export function mcpPayload(form: McpForm): Record<string, unknown> {
  const secrets = (rows: KeyValueRow[]) => {
    const out: Record<string, string | null> = {};
    for (const row of rows) {
      if (!row.key) continue;
      out[row.key] = row.stored && row.value === "" ? null : row.value;
    }
    return out;
  };
  if (form.type === "local") {
    const body: Record<string, unknown> = { type: "local", command: splitCommandLine(form.command).args };
    const env = secrets(form.env);
    if (Object.keys(env).length) body.environment = env;
    return body;
  }
  const body: Record<string, unknown> = { type: "remote", url: form.url.trim() };
  const headers = secrets(form.headers);
  if (Object.keys(headers).length) body.headers = headers;
  return body;
}

/**
 * Split a pasted SKILL.md into its frontmatter fields and body. Accepts a BOM
 * and leading blank lines, YAML block scalars (">", ">-", "|", "|-") and
 * plain values continued on indented lines. A literal block keeps its line
 * breaks, which the one-line description check then reports.
 */
export function parseSkillMarkdown(source: string): { name?: string; description?: string; body: string } {
  const text = source.replace(/^\uFEFF/, "").replace(/\r\n/g, "\n");
  const start = text.replace(/^(?:[ \t]*\n)+/, "");
  const match = /^---[ \t]*\n([\s\S]*?)\n---[ \t]*(?:\n|$)/.exec(start);
  if (!match) return { body: text };
  const fields: Record<string, string> = {};
  const lines = match[1].split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (/^\s/.test(line) || line.trim().startsWith("#")) continue;
    const idx = line.indexOf(":");
    if (idx <= 0) continue;
    const key = line.slice(0, idx).trim();
    let value = line.slice(idx + 1).trim();
    const continued: string[] = [];
    while (i + 1 < lines.length && (/^\s+\S/.test(lines[i + 1]) || (lines[i + 1].trim() === "" && /^\s+\S/.test(lines[i + 2] ?? "")))) {
      continued.push(lines[++i].trim());
    }
    const block = /^([>|])([+-]?)\s*(?:#.*)?$/.exec(value);
    if (block) {
      value = block[1] === "|" ? continued.join("\n") : continued.join(" ").replace(/ {2,}/g, " ");
      if (block[2] === "+") value += "\n";
    } else {
      if (continued.length) value = [value, ...continued].join(" ");
      if (value.startsWith('"')) {
        try {
          value = JSON.parse(value) as string;
        } catch {
          value = value
            .replace(/^"|"$/g, "")
            .replace(/\\(["\\/])/g, "$1")
            .replace(/\\([^nt])/g, "$1");
        }
      } else if (value.startsWith("'") && value.endsWith("'") && value.length >= 2) {
        value = value.slice(1, -1).replace(/''/g, "'");
      }
    }
    fields[key] = value;
  }
  return { name: fields.name, description: fields.description, body: start.slice(match[0].length).replace(/^\n+/, "") };
}

export function validateSkill(name: string, description: string, body: string, creating: boolean): Record<string, string> {
  const errors: Record<string, string> = {};
  if (creating && (!SKILL_NAME_PATTERN.test(name) || name.length > 64)) {
    errors.name = "영문 소문자·숫자·하이픈(-) 조합, 64자 이하로 입력하세요.";
  }
  const desc = description.trim();
  if (!desc) errors.description = "에이전트가 언제 이 스킬을 쓸지 알 수 있게 설명을 입력하세요.";
  else if (desc.length > 1024 || /[\n\r]/.test(desc)) errors.description = "설명은 한 줄, 1024자 이하로 입력하세요.";
  if (new TextEncoder().encode(body).length > 64 * 1024) errors.body = "본문은 64KB 이하로 입력하세요.";
  return errors;
}

export interface SchemaField {
  name: string;
  type: string;
  required: boolean;
  description?: string;
}

/** Top-level properties of a tool's JSON Schema, for a compact summary. */
export function schemaFields(schema: unknown): SchemaField[] {
  if (!schema || typeof schema !== "object") return [];
  const s = schema as { properties?: Record<string, unknown>; required?: unknown };
  const required = new Set(Array.isArray(s.required) ? s.required.filter((v): v is string => typeof v === "string") : []);
  return Object.entries(s.properties ?? {}).map(([name, raw]) => {
    const prop = (raw && typeof raw === "object" ? raw : {}) as { type?: unknown; enum?: unknown; items?: { type?: unknown }; description?: unknown };
    let type = Array.isArray(prop.type) ? prop.type.join(" | ") : typeof prop.type === "string" ? prop.type : Array.isArray(prop.enum) ? "enum" : "any";
    if (type === "array" && prop.items && typeof prop.items.type === "string") type = `${prop.items.type}[]`;
    return { name, type, required: required.has(name), description: typeof prop.description === "string" ? prop.description : undefined };
  });
}

/** Case-insensitive match on name, id and description. */
export function matchesQuery(item: { name: string; id?: string; description?: string; error?: string }, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return [item.name, item.id, item.description, item.error].some((v) => v?.toLowerCase().includes(q));
}

export function formatFetchedAt(ms: number, now = Date.now()): string {
  const seconds = Math.max(0, Math.round((now - ms) / 1000));
  if (seconds < 10) return "방금";
  if (seconds < 60) return `${seconds}초 전`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}분 전`;
  return new Date(ms).toLocaleTimeString("ko-KR", { hour: "2-digit", minute: "2-digit" });
}

/** Toast copy for an apply result after a successful save. */
export function applySummary(apply: ApplyResult | undefined, saved: string): { kind: "success" | "info" | "error"; title: string; detail?: string } {
  switch (apply?.state) {
    case "live":
      // A server still starting is worth saying; the plain confirmation is not.
      return { kind: "success", title: `${saved} 적용했습니다`, detail: apply.message && apply.message !== "적용했습니다." ? apply.message : undefined };
    case "pending":
      return { kind: "info", title: `${saved} 저장했습니다 — 적용 대기`, detail: apply.message };
    case "saved":
      return { kind: "info", title: `${saved} 저장했습니다`, detail: apply.message };
    case "failed":
      return { kind: "error", title: `${saved} 저장했지만 적용하지 못했습니다`, detail: apply.message };
    default:
      return { kind: "success", title: `${saved} 저장했습니다` };
  }
}
