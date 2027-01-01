import { useEffect, useEffectEvent, useId, useMemo, useRef, useState } from "react";
import { AlertTriangle, Check, HelpCircle } from "lucide-react";
import { buildFormReply, type AttentionReplyBody } from "../lib/contracts";
import type { AttentionCondition, AttentionField } from "../lib/types";
import { isProjectBoundary } from "../lib/project-boundary";
import { useT } from "../lib/use-t";
import { cn } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { Elapsed } from "../ui/elapsed";
import { Badge, Button, Input } from "../ui/primitives";
import type { ApprovalProps } from "./approval/ApprovalCard";
import { OrdinaryApproval } from "./approval/OrdinaryApproval";
import { ProjectApproval } from "./approval/ProjectApproval";
import { RequestText } from "./approval/RequestText";
import { UnknownPathApproval } from "./approval/UnknownPathApproval";
import { useAttentionReply } from "./approval/use-attention-reply";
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

/** How many answers a question with several takes. */
function choiceCount({ minItems = 0, maxItems }: AttentionField): string {
  if (maxItems !== undefined) return minItems === maxItems ? `${maxItems}개 선택` : `${minItems || 1}~${maxItems}개 선택`;
  return minItems > 1 ? `${minItems}개 이상 선택` : "여러 개 선택 가능";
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

/** A request of an agent that waits for the user, as the card for what it asks. */
export function AttentionCard(props: ApprovalProps) {
  const { item } = props;
  if (item.kind !== "permission") return <QuestionCard {...props} />;
  // A CLI that knows no "this once" remembers by rules of its own, which have to be confirmed.
  if (isProjectBoundary(item) && !item.decisions.includes("always")) {
    if (item.boundaryTargets?.length) return <ProjectApproval {...props} />;
    if (item.boundaryUnknown) return <UnknownPathApproval {...props} />;
  }
  return <OrdinaryApproval {...props} />;
}

function QuestionCard({ item, inline, onOpenSession }: ApprovalProps) {
  const { t } = useT();
  const titleId = useId();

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
  const { busy, reply } = useAttentionReply(item);
  // A new version of the request (a Provider restart changes it) may offer
  // other options: choices that no longer exist are dropped, free text stays.
  // Only a new version restores: the same request read again keeps what is typed.
  const restoreDraft = useEffectEvent(() => {
    const saved = readAttentionDraft(draftKey);
    setValues(reconcileValues(item.fields, saved?.values));
    setCustomInput(saved?.custom ?? {});
  });
  useEffect(() => restoreDraft(), [draftKey, item.version]);

  const visibleFields = useMemo(
    () => (item.fields ?? []).filter((f) => isFieldVisible(f, values)),
    [item.fields, values],
  );
  const hasExternalField = useMemo(
    () => visibleFields.some((f) => f.type === "external"),
    [visibleFields],
  );

  function submitReply(body: AttentionReplyBody) {
    const submitted = readAttentionDraft(draftKey);
    void reply(body, () => {
      // A newer version of the question may already have its own edits.
      if (readAttentionDraft(draftKey) === submitted) clearAttentionDraft(draftKey);
    });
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
    submitReply(buildFormReply(item, "answer", answers));
  }

  return (
    <div role="group" aria-labelledby={titleId} tabIndex={-1} data-question-card={item.id} className="rounded-lg bg-panel border border-status-input/45 p-3.5 space-y-3 shadow-sm">
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <span className="mt-0.5 text-status-input shrink-0">
            <HelpCircle size={16} />
          </span>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-1.5">
              <span id={titleId} className="text-[13px] font-semibold text-text">
                {item.title || "에이전트 질문"}
              </span>
              {!inline && <AttentionSessionBadge project={item.project} session={item.session} />}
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
              <div className="mt-1">
                <RequestText parts={[item.prompt]} prose />
              </div>
            )}
            {item.unsure && (
              <div className="mt-1 text-[12px] text-dim leading-relaxed">
                {t("approval.unsure")}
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
        {!hasExternalField && (
          <Button size="sm" variant="primary" disabled={busy} onClick={submitFormAnswers}>
            <Check size={13} /> 답변 보내기
          </Button>
        )}
        <Button
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => submitReply(buildFormReply(item, "reject"))}
        >
          취소/거절
        </Button>
      </div>
    </div>
  );
}
