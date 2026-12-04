import {
  api,
  providerOnline,
  scopedReviewAvailable,
  type Message,
  type Provider,
  type Session,
} from "./state";
import type { Destination, Draft, GraphNode } from "./workflow-contract";

export const quickActions = {
  review: "다른 Provider에게 변경 리뷰 요청",
  handoff: "다른 Provider로 이어가기",
  ask: "같은 질문 다시 묻기",
  delegate: "작업 위임",
  parallel: "병렬 분석",
} as const;
export type QuickAction = keyof typeof quickActions;
export function fitContext(text: string, bytes: number) {
  const encoder = new TextEncoder();
  if (encoder.encode(text).length <= bytes) return text;
  let result = "",
    used = 3;
  for (const char of text) {
    used += encoder.encode(char).length;
    if (used > bytes) break;
    result += char;
  }
  return result + "…";
}
export function availableTargets(
  action: QuickAction,
  source: Session,
  providers: Provider[],
) {
  return providers.filter(
    (p) =>
      providerOnline(p) &&
      p.agents?.length &&
      p.models?.length &&
      (action === "parallel" || p.id !== source.provider || (action==="ask" && p.models?.some(model=>model!==source.model))) &&
      (!(action === "review" || action === "parallel") ||
        scopedReviewAvailable(p)),
  );
}
function destination(provider: Provider, source: Session): Destination {
  return {
    workspace: source.workspace,
    provider: provider.id,
    model: provider.models!.includes(source.model ?? "")
      ? source.model!
      : provider.models![0],
    agent: provider.agents!.includes(source.agent)
      ? source.agent
      : provider.agents![0],
  };
}
export function quickDraft(
  action: QuickAction,
  source: Session,
  providers: Provider[],
  messages: Message[],
  target?: string,
) {
  const choices = availableTargets(action, source, providers);
  const selected =
    action === "parallel"
      ? choices.slice(0, 4)
      : choices.filter((p) => p.id === (target ?? choices.find(p=>p.id!==source.provider)?.id ?? choices[0]?.id));
  const steps = selected.map(p=>{
    const step=destination(p,source);
    if(action==="ask" && p.id===source.provider)step.model=p.models!.find(m=>m!==source.model)!;
    return step;
  });
  const question =
    [...messages].reverse().find((m) => m.role === "user")?.text ?? "";
  const answer =
    [...messages].reverse().find((m) => m.role === "assistant" && !m.unverified)
      ?.text ?? "";
  const goal =
    action === "ask"
      ? question
      : action === "review"
        ? "표시된 Git 변경을 검토하고 수정이 필요한 위치와 이유를 알려주세요."
        : action === "handoff"
          ? question || "이 세션의 작업을 이어서 진행해 주세요."
          : action === "parallel"
            ? question || "작업 현황을 각각 분석하고 결과를 비교해 주세요."
            : "";
  const summary =
    action === "ask" || action === "review"
      ? ""
      : fitContext([question, answer].filter(Boolean).join("\n\n"), 4096);
  const draft: Draft = {
    source: source.key,
    goal: fitContext(goal, 900),
    summary,
    files: [],
    steps,
  };
  const nodes: GraphNode[] = steps.map((step, i) => ({
    ...step,
    key: "step-" + (i + 1),
    mode: action === "review" || action === "parallel" ? "review" : "write",
    after: [],
    delegates: [],
  }));
  return { draft, nodes };
}
export async function reviewChanges(workspace: string, signal: AbortSignal) {
  const base = "/api/workspaces/" + encodeURIComponent(workspace);
  const git = await api<{
    available: boolean;
    changes: { path: string; staged?: string; unstaged?: string }[];
    truncated?: boolean;
  }>(base + "/git", undefined, signal);
  if (!git.available) throw Error("이 작업 경로에는 Git 저장소가 없습니다.");
  let text = "";
  const paths = git.changes.flatMap((row) =>
    (["staged", "unstaged"] as const)
      .filter((side) => row[side])
      .map((side) => ({ path: row.path, side })),
  );
  for (const item of paths.slice(0, 6)) {
    const diff = await api<{
      path: string;
      side: string;
      diff: string;
      binary?: boolean;
      truncated?: boolean;
    }>(base + "/diff?" + new URLSearchParams(item), undefined, signal);
    if (diff.path !== item.path || diff.side !== item.side)
      throw Error("변경 경로가 바뀌었습니다.");
    text +=
      item.path +
      " · " +
      (item.side === "staged" ? "스테이징됨" : "작업 트리") +
      "\n" +
      (diff.binary ? "바이너리 파일" : diff.diff) +
      (diff.truncated ? "\n(일부 표시)" : "") +
      "\n";
    if (new TextEncoder().encode(text).length >= 4000) break;
  }
  if (git.truncated || paths.length > 6)
    text += "\n변경 목록 일부만 포함됩니다.";
  return fitContext(text.trim() || "현재 변경된 파일이 없습니다.", 4096);
}
