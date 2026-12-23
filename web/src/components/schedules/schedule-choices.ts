// What a schedule can be set to: the sessions it can go to, and the Provider,
// model and agent of a new one, kept to what the Daemon reports.
import type { ScheduleForm } from "../../lib/schedules";
import type { Project, Provider, Session } from "../../lib/types";

/** Sessions a schedule can target: root sessions that are not archived or read-only reviews. */
export function schedulableSessions(sessions: readonly Session[]): Session[] {
  return sessions.filter((s) => !s.parentNative && !s.archived && !s.readOnlyReview);
}

const variantsOf = (provider: Provider | undefined, model: string) => provider?.variants?.[model] ?? [];

/** Keeps the new-session choices to what the chosen Provider reports. */
export function settleChoices(form: ScheduleForm, providers: readonly Provider[], projects: readonly Project[]): ScheduleForm {
  const next = { ...form };
  const project = projects.find((p) => p.id === next.project) ?? projects[0];
  next.project = project?.id ?? "";
  if (!project?.workspaces.some((w) => w.id === next.workspace)) next.workspace = project?.workspaces[0]?.id ?? "";
  next.worktree &&= Boolean(project?.workspaces.find((w) => w.id === next.workspace)?.branch);
  const provider =
    providers.find((p) => p.id === next.provider) ?? providers.find((p) => p.id === project?.defaultProvider) ?? providers[0];
  next.provider = provider?.id ?? "";
  if (!provider?.models.includes(next.model)) {
    next.model =
      (project?.defaultModel && provider?.models.includes(project.defaultModel) && project.defaultModel) ||
      (provider?.defaultModel && provider.models.includes(provider.defaultModel) && provider.defaultModel) ||
      provider?.models[0] ||
      "";
  }
  if (!provider?.agents.includes(next.agent)) {
    next.agent = (project?.defaultAgent && provider?.agents.includes(project.defaultAgent) && project.defaultAgent) || provider?.agents[0] || "";
  }
  if (!variantsOf(provider, next.model).includes(next.variant)) next.variant = "";
  return next;
}

export interface Unavailable {
  provider: boolean;
  model: boolean;
  agent: boolean;
  variant: boolean;
}

export const ALL_AVAILABLE: Unavailable = { provider: false, model: false, agent: false, variant: false };

/**
 * Like settleChoices, but when `stored` (the schedule being edited) names a
 * Provider, model, agent or effort the user has not changed, that value is
 * kept as it is even if it is not online or not listed; `unavailable` says
 * which ones.
 */
export function settleEdit(
  form: ScheduleForm,
  providers: readonly Provider[],
  projects: readonly Project[],
  stored?: ScheduleForm,
): { shown: ScheduleForm; unavailable: Unavailable } {
  const shown = settleChoices(form, providers, projects);
  if (!stored || stored.target !== "new" || !stored.provider || form.provider !== stored.provider) return { shown, unavailable: ALL_AVAILABLE };
  shown.provider = stored.provider;
  const online = providers.find((p) => p.id === stored.provider);
  if (form.model === stored.model) shown.model = stored.model;
  if (form.agent === stored.agent) shown.agent = stored.agent;
  const sameVariant = form.model === stored.model && form.variant === stored.variant;
  if (sameVariant) shown.variant = stored.variant;
  return {
    shown,
    unavailable: {
      provider: !online,
      model: Boolean(shown.model) && form.model === stored.model && !online?.models.includes(shown.model),
      agent: Boolean(shown.agent) && form.agent === stored.agent && !online?.agents.includes(shown.agent),
      variant: Boolean(shown.variant) && sameVariant && !variantsOf(online, shown.model).includes(shown.variant),
    },
  };
}

export const GONE = " (지금 사용할 수 없음)";

/**
 * How the stored Provider of a schedule reads when it cannot be chosen now:
 * by its name while the Daemon still lists it (stopped, failed), by its ID
 * only once it is no longer registered.
 */
export function unavailableProviderLabel(id: string, registered: readonly Pick<Provider, "id" | "name">[]): string {
  return (registered.find((p) => p.id === id)?.name || id) + GONE;
}

export function unavailableNotes(u: Unavailable): string[] {
  if (u.provider) return ["이 예약의 Provider가 지금 실행 중이 아닙니다. 그대로 저장하면 Provider·모델·에이전트 설정은 바뀌지 않습니다."];
  const notes: string[] = [];
  if (u.model) notes.push("이 예약의 모델이 Provider의 목록에 더 이상 없습니다. 그대로 저장하면 모델 설정은 바뀌지 않습니다.");
  else if (u.variant) notes.push("이 예약의 추론 강도가 모델의 목록에 더 이상 없습니다. 그대로 저장하면 추론 강도는 바뀌지 않습니다.");
  if (u.agent) notes.push("이 예약의 에이전트 모드가 Provider의 목록에 더 이상 없습니다. 그대로 저장하면 에이전트 설정은 바뀌지 않습니다.");
  return notes;
}
