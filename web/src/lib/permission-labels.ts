import type { MessageKey } from "./i18n";
import { classifyTool, type ToolCategory } from "./tool-grouping";
import type { AttentionItem } from "./types";

const repeat = {
  persistent: {
    label: "항상 허용",
    confirm: "항상 허용 저장",
    help: "다음 범위의 요청은 앞으로 묻지 않고 허용됩니다.",
    hint: "항상 허용 검토",
  },
  session: {
    label: "이 세션에서 허용",
    confirm: "이 세션에서만 허용",
    help: "이 세션에만 적용됩니다. 새 세션에서는 다시 확인합니다.",
    hint: "세션 허용 검토",
  },
  provider: {
    label: "CLI 규칙으로 허용",
    confirm: "CLI에 허용 전달",
    help: "CLI가 제시한 범위로 허용합니다. 유지 기간은 해당 CLI가 정합니다.",
    hint: "CLI 허용 검토",
  },
};

const actions: Partial<Record<ToolCategory, MessageKey>> = {
  shell: "approval.action.shell",
  read: "approval.action.read",
  edit: "approval.action.edit",
};

/** What a request wants to do, if there are words for it: its Provider asks for a folder, a tool reads or changes a file in it. */
export function requestAction({ title, called }: Pick<AttentionItem, "title" | "called">): MessageKey | undefined {
  if (!called && title === "external_directory") return "approval.action.folder";
  return actions[classifyTool(called?.tool ?? title)];
}

// The wire verb "always" maps to different reply contracts. An older
// response may omit the scope, in which case use the registered adapter.
export function permissionLabels(item: AttentionItem, protocol?: string) {
  const duration = item.saveScope ?? (
    protocol === "codex-app-server" || protocol === "claude-code" ? "session" :
    protocol && !["v1", "v2"].includes(protocol) ? "provider" : "persistent"
  );
  const once = item.onceScope === "turn" ? "이번 실행 동안 허용" : "이번만 허용";
  // What is allowed for another Project is remembered for the Project. The
  // Daemon offers the narrower answers there for a page of before v0.15.0.
  const decisions = (item.decisions?.length ? item.decisions : ["once", "always", "reject"])
    .filter((d) => d !== "project" && (d !== "session" || !item.boundaryTargets?.length));
  return { once, decisions, repeat: repeat[duration], duration };
}

export function permissionHint(item: AttentionItem | undefined, protocol?: string): string {
  if (!item || item.kind !== "permission") return "";
  const { once, decisions, repeat } = permissionLabels(item, protocol);
  const shortcuts = [
    decisions.includes("once") && `Y(${once})`,
    decisions.includes("access") && "A(허용하고 기억)",
    decisions.includes("unknown") && "A(앞으로 묻지 않기)",
    decisions.includes("session") && "S(이 세션에서 허용)",
    decisions.includes("always") && `A(${repeat.hint})`,
    decisions.includes("reject") && "N(거절)",
  ].filter(Boolean);
  return shortcuts.length ? " 첫 권한 요청 단축키 · " + shortcuts.join(" · ") : "";
}
