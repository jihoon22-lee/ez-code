// What an approval card says of a request: what it wants to do, which answers
// it has and what they are called.
import type { PermissionDecision } from "./contracts";
import type { MessageKey } from "./i18n";
import { alwaysScope, DECISION_KEYS } from "./permission-hotkeys";
import type { AttentionItem } from "./types";

type Translate = (key: MessageKey, params?: Record<string, string | number>) => string;

export type RequestKind = "shell" | "read" | "edit" | "web" | "folder";

// What OpenCode calls its own actions and tools, and what the adapters of Codex
// and Claude Code call theirs. Anyone can name an MCP tool or write a title, so
// everything else stays in view as it is, however much it looks like these.
const KINDS: ReadonlyMap<string, RequestKind> = new Map([
  ["shell", "shell"],
  ["bash", "shell"],
  ["명령 실행", "shell"],
  ["read", "read"],
  ["glob", "read"],
  ["grep", "read"],
  ["파일 읽기", "read"],
  ["edit", "edit"],
  ["write", "edit"],
  ["patch", "edit"],
  ["apply_patch", "edit"],
  ["파일 변경", "edit"],
  ["webfetch", "web"],
  ["websearch", "web"],
  ["웹 페이지 읽기", "web"],
  ["웹 검색", "web"],
  ["네트워크 접근", "web"],
  ["external_directory", "folder"],
]);

/** What a request wants to do, if there are words for it: its Provider asks for a folder, a tool reads or changes a file in it. */
export function requestKind({ title, called }: Pick<AttentionItem, "title" | "called">): RequestKind | undefined {
  return KINDS.get(called?.tool ?? title);
}

/**
 * How long "always" holds: for good, for the session, or as long as rules of
 * the CLI's own say. An older response may leave it out; the adapter tells then.
 */
export function saveDuration({ saveScope }: Pick<AttentionItem, "saveScope">, protocol?: string): "persistent" | "session" | "provider" {
  if (saveScope) return saveScope;
  if (protocol === "codex-app-server" || protocol === "claude-code") return "session";
  return protocol && !["v1", "v2"].includes(protocol) ? "provider" : "persistent";
}

/** The longest scope a button has room for, in characters. */
const BUTTON_SCOPE = 24;

// Commands whose first words tell what they do, however they go on: they read,
// or they build and check the project. Which others run whatever they are given
// ("env *", "docker run *", "/usr/bin/python3 *", "X=1 make *") no list can
// name, so all of them are read in full and confirmed.
const PLAIN = new RegExp(`^(?:${[
  "cat|cd|cut|df|diff|du|echo|file|grep|head|jq|ls|pwd|stat|tail|tree|wc|which",
  "git (?:blame|branch|diff|log|ls-files|rev-parse|show|status)",
  "go (?:build|doc|fmt|list|test|vet)",
  "cargo (?:bench|build|check|clippy|doc|fmt|test)",
  "(?:npm|pnpm|yarn|bun)(?: run)? (?:build|check|format|lint|test|typecheck)(?:[:.-][\\w:.-]+)?",
  "(?:make|mvn|gradle|\\./gradlew|\\./mvnw|dotnet) (?:build|check|compile|fmt|lint|test)",
  "(?:python[\\d.]* -m )?(?:mypy|pytest|ruff)",
  "eslint|gofmt|golangci-lint|jest|prettier|shellcheck|staticcheck|tsc|vitest",
].join("|")})$`);

/**
 * What "always" allows, if a button can say all of it: one command as it is, or
 * those that begin with a few plain words. Everything else is read before it is
 * confirmed.
 */
export function buttonScope(item: Pick<AttentionItem, "saveScope" | "saveResources" | "resources">, protocol?: string): string | undefined {
  if (saveDuration(item, protocol) !== "persistent") return undefined;
  const patterns = alwaysScope(item);
  const names = patterns.map((pattern) => pattern.replace(/ \*$/, ""));
  if (!names.length || names.some((name, i) => name !== patterns[i] && !PLAIN.test(name))) return undefined;
  if (names.some((name) => !name.trim() || /[*?\\\p{C}]|[^\S ]/u.test(name))) return undefined;
  const scope = names.join(", ");
  return scope.length <= BUTTON_SCOPE ? scope : undefined;
}

const ORDER: readonly PermissionDecision[] = ["access", "unknown", "once", "session", "always", "reject"];

/**
 * The answers to a request, in the order of their buttons. What is allowed for
 * another Project is remembered for the Project: the Daemon offers the narrower
 * answers there for a page of before v0.15.0.
 */
export function cardAnswers(item: Pick<AttentionItem, "decisions" | "boundaryTargets">): PermissionDecision[] {
  return ORDER.filter((d) => item.decisions.includes(d) && (d !== "session" || !item.boundaryTargets?.length));
}

/** What an answer is called, on its button and beside its key. */
export function answerLabel(item: AttentionItem, decision: PermissionDecision, protocol: string | undefined, t: Translate): string {
  switch (decision) {
    case "access": return t("approval.project.remember");
    case "unknown": return t("approval.unknown.remember");
    case "once": return t(item.onceScope === "turn" ? "approval.once.turn" : "approval.once");
    case "session": return t("approval.session");
    case "reject": return t("approval.reject");
    case "always": {
      const scope = buttonScope(item, protocol);
      if (scope) return t("approval.always.scope", { scope });
      return t(({ persistent: "approval.always", session: "approval.session", provider: "approval.always.cli" } as const)[saveDuration(item, protocol)]);
    }
  }
}

/** The shortcuts of the card that has them, for the dialog it stands in. */
export function permissionHint(item: AttentionItem | undefined, protocol: string | undefined, t: Translate): string {
  if (item?.kind !== "permission") return "";
  const keys = cardAnswers(item).map((d) => `${DECISION_KEYS[d]}(${answerLabel(item, d, protocol, t)})`);
  return keys.length ? t("approval.keys", { keys: keys.join(" · ") }) : "";
}
