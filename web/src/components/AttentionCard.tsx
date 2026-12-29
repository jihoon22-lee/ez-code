import { useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { AlertTriangle, ArrowRight, Check, HelpCircle, ShieldAlert, ShieldCheck, X } from "lucide-react";
import { api, ApiError } from "../lib/api";
import { buildFormReply, buildPermissionReply, buildProjectReply } from "../lib/contracts";
import type { AttentionCondition, AttentionField, AttentionItem } from "../lib/types";
import { permissionLabels } from "../lib/permission-labels";
import { ALWAYS_CONFIRM_DELAY_MS, alwaysGrantAllowed, alwaysScope, permissionHotkey } from "../lib/permission-hotkeys";
import { BOUNDARY_TERMS, PROJECT_GRANTS_FEATURE, boundaryMessage, isProjectBoundary, reachesEverywhere } from "../lib/project-boundary";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { Elapsed } from "../ui/elapsed";
import { Badge, Button, Input } from "../ui/primitives";
import { useSessionTitle } from "./SessionRow";
import {
  attentionDraftKey,
  clearAttentionDraft,
  readAttentionDraft,
  reconcileValues,
  writeAttentionDraft,
} from "../store/attention-drafts";

function conditionMatches(actual: unknown, cond: AttentionCondition): boolean {
  let match = false;
  if (Array.isArray(actual)) {
    match = typeof cond.value === "string" && actual.includes(cond.value);
  } else {
    match = actual === cond.value;
  }
  return cond.op === "eq" ? match : !match;
}

function isFieldVisible(field: AttentionField, values: Record<string, unknown>): boolean {
  if (field.hidden) return false;
  if (!field.when || field.when.length === 0) return true;
  return field.when.every((cond) => {
    if (!(cond.key in values)) return false;
    return conditionMatches(values[cond.key], cond);
  });
}

/** Beyond this the text of a request scrolls in a box of its own. */
const LONG_PROMPT_LINES = 24;

/** How many answers a question with several takes. */
function choiceCount({ minItems = 0, maxItems }: AttentionField): string {
  if (maxItems !== undefined) return minItems === maxItems ? `${maxItems}개 선택` : `${minItems || 1}~${maxItems}개 선택`;
  return minItems > 1 ? `${minItems}개 이상 선택` : "여러 개 선택 가능";
}

/** The text as it is, with the lines a change adds and removes in their colours. */
function ChangedLines({ text }: { text: string }) {
  return text.split("\n").map((line, i) => {
    const sign = /^\s+([+-])(?!\1\1)/.exec(line)?.[1];
    return (
      <span key={i} className={sign === "+" ? "text-success" : sign === "-" ? "text-danger" : undefined}>
        {i > 0 && "\n"}
        {line}
      </span>
    );
  });
}

function AttentionSessionBadge({ project, session }: { project: string; session: string }) {
  const projectName = useAppStore((s) => s.projects.find((p) => p.id === project)?.name ?? project);
  const sessionTitle = useSessionTitle(session);
  return (
    <Badge className="text-[12px]">
      {projectName} · {sessionTitle}
    </Badge>
  );
}

function ProjectPermissionScope({ item, both, setBoth, busy }: {
  item: AttentionItem; both: boolean; setBoth: (value: boolean) => void; busy: boolean;
}) {
  const source = useAppStore((s) => s.projects.find((p) => p.id === item.project)?.name ?? item.project);
  const provider = useAppStore((s) => s.providers.find((p) => p.id === item.provider)?.name ?? item.provider);
  const target = item.boundaryTarget;
  if (!target) return null;
  return (
    <div className="space-y-2 text-[13px]" data-boundary="confirm-project">
      <div className="flex flex-wrap items-center gap-1.5 font-medium text-text break-all">
        <ShieldCheck size={15} className="text-warning" />
        <span>{source}</span><ArrowRight size={14} className="text-dim" aria-label="에서" /><span>{item.boundaryProject}</span>
        <Badge>{provider}</Badge>
      </div>
      <code className="block rounded border border-border bg-code-bg px-2 py-1.5 font-mono text-[12px] whitespace-pre-wrap break-all">{target.directory}</code>
      <fieldset className="flex flex-wrap gap-x-4 gap-y-1">
        <legend className="sr-only">계속 허용할 작업</legend>
        {(["files", "shell"] as const).map((action) => {
          const required = action === target.action;
          const existing = item.boundaryExisting === action;
          return (
            <label key={action} className="flex min-h-8 items-center gap-1.5">
              <input type="checkbox" className="size-4 accent-accent" disabled={busy || required || existing}
                checked={required || existing || both} onChange={(event) => setBoth(event.currentTarget.checked)} />
              {BOUNDARY_TERMS[action]}
              {required && <span className="text-[12px] text-dim">(이번 요청)</span>}
              {existing && <span className="text-[12px] text-dim">(이미 허용)</span>}
            </label>
          );
        })}
      </fieldset>
      <p className="text-[12px] leading-relaxed text-dim break-keep">
        새 세션에도 같은 방향과 경로에 적용됩니다. 프로젝트 설정에서 철회할 수 있습니다.
      </p>
    </div>
  );
}

export function AttentionCard({
  item,
  inline,
  hotkeyEnabled,
  onOpenSession,
}: {
  item: AttentionItem;
  inline?: boolean;
  hotkeyEnabled?: boolean;
  onOpenSession?: () => void;
}) {
  const refreshAttention = useAppStore((s) => s.refreshAttention);
  const hasProjectGrants = useAppStore((s) => s.features.includes(PROJECT_GRANTS_FEATURE));
  const [both, setBoth] = useState(false);
  const protocol = useAppStore((s) => s.providers.find((p) => p.id === item.provider)?.protocol);
  const { once, repeat, decisions, duration } = permissionLabels(item, protocol);

  // What was typed lives in attention-drafts, not only here: this card
  // unmounts when it scrolls out of the list, when the session changes and
  // when the same request is opened from the dashboard or the inbox.
  const draftKey = attentionDraftKey(item);
  const [values, setValues] = useState<Record<string, unknown>>(() => reconcileValues(item.fields, readAttentionDraft(draftKey)?.values));
  const [customInput, setCustomInput] = useState<Record<string, string>>(() => readAttentionDraft(draftKey)?.custom ?? {});
  const valuesRef = useRef(values);
  const customRef = useRef(customInput);
  valuesRef.current = values;
  customRef.current = customInput;
  function editValues(update: (prev: Record<string, unknown>) => Record<string, unknown>) {
    const next = update(valuesRef.current);
    valuesRef.current = next;
    setValues(next);
    writeAttentionDraft(draftKey, { values: next, custom: customRef.current });
  }
  function editCustom(update: (prev: Record<string, string>) => Record<string, string>) {
    const next = update(customRef.current);
    customRef.current = next;
    setCustomInput(next);
    writeAttentionDraft(draftKey, { values: valuesRef.current, custom: next });
  }
  const [busy, setBusy] = useState(false);
  const sending = useRef(false);
  // "Always allow" saves a rule beyond this request: both the button and the
  // A key first show the scope and wait for an explicit confirmation.
  const [alwaysArmed, setAlwaysArmedState] = useState(false);
  const armedAt = useRef(0);
  const cardRef = useRef<HTMLDivElement>(null);
  const refocusArm = useRef(false);
  function setAlwaysArmed(next: boolean, returnFocus = false) {
    setBoth(false);
    if (next) armedAt.current = performance.now();
    refocusArm.current = !next && returnFocus;
    setAlwaysArmedState(next);
  }
  // The confirm button shows itself unavailable for the short guard window,
  // so a too-fast confirm is visibly not taken rather than silently dropped.
  const [confirmReady, setConfirmReady] = useState(false);
  useEffect(() => {
    setConfirmReady(false);
    if (!alwaysArmed) return;
    const timer = window.setTimeout(() => setConfirmReady(true), ALWAYS_CONFIRM_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [alwaysArmed]);
  useEffect(() => {
    if (alwaysArmed || !refocusArm.current) return;
    refocusArm.current = false;
    cardRef.current?.querySelector<HTMLButtonElement>("[data-always-arm]")?.focus();
  }, [alwaysArmed]);
  // Esc while armed and focused in this card cancels only the confirmation:
  // handled on window in the capture phase, before a surrounding dialog would
  // close on it. Esc elsewhere (a menu, the composer popup, another dialog)
  // is left alone.
  useEffect(() => {
    if (!alwaysArmed) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.isComposing) return;
      if (!(e.target instanceof Node) || !cardRef.current?.contains(e.target)) return;
      e.preventDefault();
      e.stopPropagation();
      setAlwaysArmed(false, true);
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [alwaysArmed]);
  function grantAlways() {
    if (!alwaysGrantAllowed(performance.now() - armedAt.current)) return;
    if (projectOption && item.boundaryTarget) {
      const { action } = item.boundaryTarget;
      void submitReply({ ...buildProjectReply(item, both || action === "files", both || action === "shell") });
    } else if (decisions.includes("always")) {
      void submitReply({ ...buildPermissionReply(item, "always") });
    }
  }

  // A new version of the request (a Provider restart changes it) may offer
  // other options: choices that no longer exist are dropped, free text stays.
  // Only a new version restores: the same request read again keeps what is typed.
  const restoreDraft = useEffectEvent(() => {
    const saved = readAttentionDraft(draftKey);
    setValues(reconcileValues(item.fields, saved?.values));
    setCustomInput(saved?.custom ?? {});
    setAlwaysArmed(false);
  });
  useEffect(() => restoreDraft(), [draftKey, item.version, item.boundaryExisting, duration]);

  const visibleFields = useMemo(
    () => (item.fields ?? []).filter((f) => isFieldVisible(f, values)),
    [item.fields, values],
  );
  const hasExternalField = useMemo(
    () => visibleFields.some((f) => f.type === "external"),
    [visibleFields],
  );

  async function submitReply(body: Record<string, unknown>) {
    if (sending.current) return;
    sending.current = true;
    const submitted = readAttentionDraft(draftKey);
    setBusy(true);
    try {
      await api(
        `/api/sessions/${encodeURIComponent(item.session)}/attention/${encodeURIComponent(item.kind)}/${encodeURIComponent(item.id)}`,
        { method: "POST", body },
      );
      if (body.action === "always" && duration === "session") toast("이 세션에서만 허용했습니다.", "success");
      if (body.action === "once" && item.onceScope === "turn") toast("이번 실행 동안 허용했습니다.", "success");
      // A newer version of the question may already have its own edits.
      if (readAttentionDraft(draftKey) === submitted) clearAttentionDraft(draftKey);
      await refreshAttention();
    } catch (err) {
      toast("응답 전송 실패", "error", err instanceof ApiError ? err.message : undefined);
      await refreshAttention();
    } finally {
      sending.current = false;
      setBusy(false);
    }
  }

  function submitFormAnswers() {
    const answers: Record<string, unknown> = {};
    for (const field of visibleFields) {
      if (field.type === "external") continue;
      let val = values[field.key];
      const custom = field.custom ? customInput[field.key]?.trim() : undefined;
      if (field.type === "multiselect" || field.multiple) {
        const list = Array.isArray(val) ? [...(val as string[])] : [];
        if (custom && !list.includes(custom)) list.push(custom);
        if (list.length > 0 || field.required) {
          answers[field.key] = list;
        }
        continue;
      }
      if (field.type === "number" || field.type === "integer") {
        if (val === undefined || val === "") continue;
        const parsed = Number(val);
        if (Number.isNaN(parsed)) {
          toast(`${field.title}: 올바른 숫자를 입력하세요`, "error");
          return;
        }
        answers[field.key] = field.type === "integer" ? Math.trunc(parsed) : parsed;
        continue;
      }
      if (field.type === "boolean") {
        answers[field.key] = Boolean(val);
        continue;
      }
      const strVal = custom || (val !== undefined && val !== null ? String(val) : "");
      if (strVal !== "" || field.required) {
        answers[field.key] = strVal;
      }
    }
    void submitReply(buildFormReply(item, "answer", answers) as unknown as Record<string, unknown>);
  }

  // Project consent is a separate, directed grant. It never sends a
  // Native "always", even when both file and shell access are selected.
  const boundary = isProjectBoundary(item);
  const projectOption = boundary && hasProjectGrants && !!item.boundaryTarget && decisions.includes("project");

  // Keyboard triage shortcuts (Y = once, A = arm "always", S = this session, N = reject) for the top active permission card
  // The key press reads the card as it is then (decisions, armed, busy).
  const onHotkey = useEffectEvent((e: KeyboardEvent) => {
    const target = e.target as HTMLElement | null;
    if (
      target &&
      (target.tagName === "INPUT" ||
        target.tagName === "TEXTAREA" ||
        target.tagName === "SELECT" ||
        target.isContentEditable)
    ) {
      return;
    }
    const action = permissionHotkey(e, decisions, alwaysArmed);
    if (!action) return;
    e.preventDefault();
    if (action.kind === "arm-always") setAlwaysArmed(true);
    else if (action.kind === "cancel-always") setAlwaysArmed(false);
    else void submitReply(buildPermissionReply(item, action.decision) as unknown as Record<string, unknown>);
  });
  useEffect(() => {
    if (!hotkeyEnabled || item.kind !== "permission") return;
    const onKeyDown = (e: KeyboardEvent) => onHotkey(e);
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [hotkeyEnabled, item.kind]);

  const scope = alwaysScope(item);
  const promptLines = item.prompt?.split("\n").length ?? 0;
  const long = promptLines > LONG_PROMPT_LINES || (item.prompt?.length ?? 0) > LONG_PROMPT_LINES * 80;

  return (
    <div ref={cardRef} className="rounded-lg bg-panel border border-status-input/45 p-3.5 space-y-3 shadow-sm">
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <span className="mt-0.5 text-status-input shrink-0">
            {item.kind === "permission" ? <ShieldAlert size={16} /> : <HelpCircle size={16} />}
          </span>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[13px] font-semibold text-text">
                {boundary && item.title === "external_directory" ? "외부 폴더 접근" : item.title || (item.kind === "permission" ? "권한 승인 요청" : "에이전트 질문")}
              </span>
              {!inline && <AttentionSessionBadge project={item.project} session={item.session} />}
              {boundary && (
                <Badge className="text-[12px] text-warning bg-warning/12 border-warning/35">
                  {BOUNDARY_TERMS.badge}
                </Badge>
              )}
              {item.status && item.status !== "pending" && (
                <Badge className="text-[12px]">{item.status}</Badge>
              )}
              {item.since ? (
                <span className="text-[12px] text-dim tabular-nums">
                  <Elapsed since={item.since} />째 기다림
                </span>
              ) : null}
            </div>
            {item.prompt && (
              <div
                // A CLI's whole change can be in it: that scrolls here, with the buttons in reach, and a keyboard can scroll it too.
                tabIndex={long ? 0 : undefined}
                role={long ? "region" : undefined}
                aria-label={long ? "요청 내용" : undefined}
                className={cn(
                  "mt-1 text-text leading-relaxed whitespace-pre-wrap break-words",
                  // What a permission is about in several lines are paths, commands and changes.
                  item.kind === "permission" && promptLines > 1 ? "font-mono text-[12px]" : "text-[13px]",
                  long && "max-h-[45dvh] overflow-y-auto overscroll-contain rounded-md border border-border bg-code-bg px-2.5 py-2",
                )}
              >
                {item.kind === "permission" ? <ChangedLines text={item.prompt} /> : item.prompt}
              </div>
            )}
            {long && (
              <div className="mt-1 text-[12px] text-dim">전체 {promptLines}줄입니다. 끝까지 확인한 뒤 답하세요.</div>
            )}
            {item.unsure && (
              <div className="mt-1 text-[12px] text-dim leading-relaxed">
                OpenCode가 어느 세션의 요청인지 알려 주지 않습니다. 같은 폴더에서 작업 중인 다른 세션의 요청일 수 있습니다.
              </div>
            )}
            {boundary && (
              <div data-boundary="project" className="mt-1 text-[12px] text-text leading-relaxed space-y-0.5">
                <div>{boundaryMessage(item.boundaryProject ?? "")}</div>
                {item.title === "external_directory" && reachesEverywhere(item.resources ?? []) && <div className="text-dim">{BOUNDARY_TERMS.everywhere}</div>}
                {item.boundaryTarget && (
                  <div className="text-dim">
                    {item.boundaryExisting && <span className="block font-medium">이미 허용한 작업 · {BOUNDARY_TERMS[item.boundaryExisting]}</span>}
                    {item.boundaryTarget.action === "shell" ? "셸 명령만 허용하면 폴더 이동이나 파일 접근은 따로 확인합니다." :
                      item.title === "external_directory" ? "다른 작업 폴더로 이동하려면 파일 접근 권한이 필요합니다." :
                        "파일 읽기·쓰기와 셸 명령은 각각 허용합니다."}
                  </div>
                )}
                {item.boundaryReason && <div className="text-dim">{item.boundaryReason}</div>}
                {!item.boundaryReason && !decisions.includes("session") && !projectOption && <div className="text-dim">{BOUNDARY_TERMS.wide}</div>}
              </div>
            )}
          </div>
        </div>
        {!inline && onOpenSession && (
          <Button size="xs" variant="ghost" data-open-session={item.session} onClick={onOpenSession}>
            세션 열기
          </Button>
        )}
      </div>

      {item.resources && item.resources.length > 0 && (
        <div className="flex flex-wrap gap-1">
          {item.resources.map((res) => (
            // A line break stays one: run together, a second command would read as part of the first.
            <code key={res} className="px-2 py-0.5 rounded bg-code-bg border border-border text-[12px] font-mono text-text whitespace-pre-wrap break-all">
              {res}
            </code>
          ))}
        </div>
      )}

      {visibleFields.length > 0 && (
        <div className="space-y-3">
          {visibleFields.map((field) => {
            if (field.type === "external") {
              return (
                <div
                  key={field.key}
                  className="flex items-start gap-2 rounded-md bg-warning/10 border border-warning/35 px-3 py-2 text-[12px] text-warning"
                >
                  <AlertTriangle size={14} className="shrink-0 mt-0.5" />
                  <div>
                    <div className="font-semibold">{field.title}</div>
                    {field.description && <div className="text-dim mt-0.5">{field.description}</div>}
                    <div className="text-[12px] text-dim mt-1">
                      외부 인증/연동 액션은 보안상 웹에서 자동 실행할 수 없습니다. 거절하거나 Native 클라이언트에서 확인하세요.
                    </div>
                  </div>
                </div>
              );
            }

            const current = values[field.key];
            const isMulti = field.type === "multiselect" || field.multiple;

            if (field.type === "boolean") {
              return (
                <label key={field.key} className="flex items-start gap-2.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={Boolean(current)}
                    onChange={(e) => editValues((prev) => ({ ...prev, [field.key]: e.target.checked }))}
                    className="mt-1 accent-accent"
                  />
                  <div>
                    <div className="text-[12.5px] font-medium text-text">{field.title}</div>
                    {field.description && <div className="text-[12px] text-dim">{field.description}</div>}
                  </div>
                </label>
              );
            }

            if (field.options && field.options.length > 0) {
              return (
                <div key={field.key} className="space-y-1.5">
                  <div className="text-[12px] font-medium text-text">
                    {field.title}
                    {field.required && <span className="text-danger ml-1">*</span>}
                    {isMulti && <span className="ml-1.5 font-normal text-dim">{choiceCount(field)}</span>}
                  </div>
                  {field.description && <div className="text-[12px] text-dim whitespace-pre-wrap">{field.description}</div>}
                  <div className="grid grid-cols-1 gap-1.5">
                    {field.options.map((opt) => {
                      const optVal = opt.value ?? opt.label;
                      const selected = isMulti
                        ? Array.isArray(current) && current.includes(optVal)
                        : current === optVal;
                      return (
                        <button
                          key={optVal}
                          type="button"
                          aria-pressed={selected}
                          onClick={() => {
                            editValues((prev) => {
                              if (isMulti) {
                                const list = Array.isArray(prev[field.key]) ? [...(prev[field.key] as string[])] : [];
                                const idx = list.indexOf(optVal);
                                if (idx >= 0) list.splice(idx, 1);
                                else list.push(optVal);
                                return { ...prev, [field.key]: list };
                              }
                              return { ...prev, [field.key]: optVal };
                            });
                          }}
                          className={cn(
                            "text-left px-3 py-2 rounded-md border transition-colors cursor-pointer",
                            selected
                              ? "bg-accent/14 border-accent text-text"
                              : "bg-panel2/60 border-border hover:border-border2 text-dim",
                          )}
                        >
                          <div className="text-[12.5px] font-medium text-text">{opt.label}</div>
                          {opt.description && <div className="text-[12px] text-dim mt-0.5">{opt.description}</div>}
                        </button>
                      );
                    })}
                  </div>
                  {field.custom && (
                    <Input
                      aria-label={`${field.title} 직접 입력`}
                      value={customInput[field.key] ?? ""}
                      onChange={(e) => editCustom((prev) => ({ ...prev, [field.key]: e.target.value }))}
                      placeholder={field.placeholder ?? "직접 입력 (선택)…"}
                      className="mt-1"
                    />
                  )}
                </div>
              );
            }

            return (
              <div key={field.key} className="space-y-1">
                <label className="text-[12px] font-medium text-text">
                  {field.title}
                  {field.required && <span className="text-danger ml-1">*</span>}
                </label>
                {field.description && <div className="text-[12px] text-dim">{field.description}</div>}
                <Input
                  aria-label={field.title}
                  type={field.format === "password" ? "password" : field.type === "number" || field.type === "integer" ? "number" : "text"}
                  autoComplete={field.format === "password" ? "off" : undefined}
                  step={field.type === "integer" ? "1" : "any"}
                  value={current !== undefined && current !== null ? String(current) : ""}
                  onChange={(e) => editValues((prev) => ({ ...prev, [field.key]: e.target.value }))}
                  placeholder={field.placeholder ?? "답변 입력…"}
                />
              </div>
            );
          })}
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 pt-1">
        {item.kind === "permission" ? (
          <>
            {decisions.includes("once") && (
              <Button
                size="sm"
                variant="primary"
                disabled={busy}
                onClick={() => void submitReply(buildPermissionReply(item, "once") as unknown as Record<string, unknown>)}
              >
                <Check size={13} /> {once}
                {hotkeyEnabled && <kbd className="ml-1 hidden sm:inline font-mono text-[12px] opacity-80">[Y]</kbd>}
              </Button>
            )}
            {decisions.includes("session") && (
              <Button
                size="sm"
                variant="secondary"
                disabled={busy}
                onClick={() => void submitReply(buildPermissionReply(item, "session") as unknown as Record<string, unknown>)}
              >
                {BOUNDARY_TERMS.session}
                {hotkeyEnabled && <kbd className="ml-1 hidden sm:inline font-mono text-[12px] text-faint">[S]</kbd>}
              </Button>
            )}
            {projectOption && (
              <Button size="sm" variant="secondary" data-always-arm disabled={busy || alwaysArmed} aria-expanded={alwaysArmed}
                onClick={(e) => { if (e.detail <= 1) setAlwaysArmed(true); }}>
                <ShieldCheck size={13} /> {BOUNDARY_TERMS.project}
              </Button>
            )}
            {!boundary && decisions.includes("always") && (
              <Button
                size="sm"
                variant="secondary"
                data-always-arm
                disabled={busy || alwaysArmed}
                aria-expanded={alwaysArmed}
                onClick={(e) => { if (e.detail <= 1) setAlwaysArmed(true); }}
              >
                {repeat.label}…
                {hotkeyEnabled && <kbd className="ml-1 hidden sm:inline font-mono text-[12px] text-faint">[A]</kbd>}
              </Button>
            )}
            {decisions.includes("reject") && (
              <Button
                size="sm"
                variant="danger"
                disabled={busy}
                onClick={() => void submitReply(buildPermissionReply(item, "reject") as unknown as Record<string, unknown>)}
              >
                <X size={13} /> 거절
                {hotkeyEnabled && <kbd className="ml-1 hidden sm:inline font-mono text-[12px] opacity-80">[N]</kbd>}
              </Button>
            )}
          </>
        ) : (
          <>
            {!hasExternalField && (
              <Button size="sm" variant="primary" disabled={busy} onClick={submitFormAnswers}>
                <Check size={13} /> 답변 보내기
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              disabled={busy}
              onClick={() => void submitReply(buildFormReply(item, "reject") as unknown as Record<string, unknown>)}
            >
              취소/거절
            </Button>
          </>
        )}
      </div>

      {alwaysArmed && item.kind === "permission" && (
        <div
          role="group"
          aria-label={projectOption ? "프로젝트 허용 확인" : repeat.label + " 확인"}
          className="rounded-md border border-warning/40 bg-warning/10 px-3 py-2.5 space-y-2"
        >
          {projectOption ? (
            <ProjectPermissionScope item={item} both={both} setBoth={setBoth} busy={busy} />
          ) : <div className="text-[12px] text-text">
            {duration === "persistent" && !scope.length ? "이 종류의 요청은 앞으로 묻지 않고 허용됩니다." : repeat.help}
          </div>}
          {!projectOption && scope.length > 0 && (
            <div className="flex flex-wrap gap-1">
              {scope.map((pattern) => (
                <code key={pattern} className="px-2 py-0.5 rounded bg-code-bg border border-border text-[12px] font-mono text-text break-all">
                  {pattern}
                </code>
              ))}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              variant="primary"
              autoFocus
              disabled={busy}
              aria-disabled={!confirmReady || undefined}
              className={cn(!confirmReady && "opacity-60 cursor-wait")}
              // A held key keeps repeating into the newly focused button.
              onKeyDown={(e) => { if (e.repeat) e.preventDefault(); }}
              onClick={grantAlways}
            >
              <Check size={13} /> {projectOption ? "허용하고 기억" : repeat.confirm}
            </Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setAlwaysArmed(false, true)}>
              취소
              {hotkeyEnabled && <kbd className="ml-1 hidden sm:inline font-mono text-[12px] text-faint">[Esc]</kbd>}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
