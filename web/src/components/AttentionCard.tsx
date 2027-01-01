import { useEffect, useEffectEvent, useId, useMemo, useRef, useState } from "react";
import { AlertTriangle, Check } from "lucide-react";
import { buildFormReply, type AttentionReplyBody } from "../lib/contracts";
import type { AttentionCondition, AttentionField, AttentionItem } from "../lib/types";
import { isProjectBoundary } from "../lib/project-boundary";
import { useT } from "../lib/use-t";
import { cn } from "../lib/utils";
import { toast } from "../store/toast-store";
import { Button, Input } from "../ui/primitives";
import { ApprovalNote, type ApprovalProps } from "./approval/ApprovalCard";
import { CARD, CardHead, isWaiting } from "./approval/CardHead";
import { OrdinaryApproval } from "./approval/OrdinaryApproval";
import { ProjectApproval } from "./approval/ProjectApproval";
import { RequestText } from "./approval/RequestText";
import { UnknownPathApproval } from "./approval/UnknownPathApproval";
import { useAttentionReply } from "./approval/use-attention-reply";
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

/** The longest question that can be the title of its card. */
const TITLE_SIZE = 120;

/** The only field of a request, when the title of the card is all that has to be said of it. */
function titledField({ question, title, fields }: AttentionItem): { field: AttentionField; title: string; about?: string } | undefined {
  const [field, ...others] = fields ?? [];
  if (!field || others.length > 0) return undefined;
  const asked = field.description;
  // An extension of Pi names its only field like the whole request.
  if (!question) return field.title === title && !asked ? { field, title } : undefined;
  return asked && asked.length <= TITLE_SIZE && !asked.includes("\n") ? { field, title: asked, about: field.title } : undefined;
}

/** What is asked for in a field. The title of a question is no more than a word on its subject. */
function FieldHead({ field, question, count }: { field: AttentionField; question?: boolean; count?: string }) {
  const [name, more] = question && field.description ? [field.description, field.title] : [field.title, field.description];
  return (
    <div>
      {question && more && <div className="text-12 text-dim">{more}</div>}
      <div className="text-13 font-medium text-text whitespace-pre-wrap [overflow-wrap:anywhere]">
        {name}
        {field.required && <span className="ml-1 text-danger">*</span>}
        {count && <span className="ml-2 text-12 font-normal text-dim">{count}</span>}
      </div>
      {!question && more && <div className="text-13 text-dim whitespace-pre-wrap [overflow-wrap:anywhere]">{more}</div>}
    </div>
  );
}

/** One of the answers to choose from: a line, with the mark of a radio button or of a checkbox. */
function Choice({ label, description, several, selected, onSelect }: {
  label: string;
  description?: string;
  several: boolean;
  selected: boolean;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={selected}
      onClick={onSelect}
      className={cn(
        "flex w-full items-start gap-2.5 rounded-md px-2.5 py-1.5 pointer-coarse:py-[12px] text-left transition-colors cursor-pointer",
        selected ? "bg-accent/14" : "hover:bg-panel2",
      )}
    >
      <span
        aria-hidden
        className={cn(
          "mt-[3px] flex size-[14px] shrink-0 items-center justify-center border",
          several ? "rounded-[4px]" : "rounded-full",
          selected ? "border-accent bg-accent text-accent-fg" : "border-faint",
        )}
      >
        {selected && (several ? <Check size={10} strokeWidth={3.5} /> : <span className="size-[5px] rounded-full bg-current" />)}
      </span>
      <span className="min-w-0 [overflow-wrap:anywhere]">
        <span className="block text-13 text-text">{label}</span>
        {description && <span className="block text-12 text-dim">{description}</span>}
      </span>
    </button>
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
  const titled = titledField(item);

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
  const waits = isWaiting(item);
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
      if (field.type === "multiselect") {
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
    <div role="group" aria-labelledby={titleId} tabIndex={-1} data-question-card={item.id} className={CARD}>
      <CardHead
        item={item}
        inline={inline}
        titleId={titleId}
        title={titled?.title ?? (item.title || "에이전트 질문")}
        does={titled?.about}
        onOpenSession={onOpenSession}
      />
      {item.prompt && <RequestText parts={[item.prompt]} prose />}
      {item.unsure && <ApprovalNote>{t("approval.unsure")}</ApprovalNote>}

      {visibleFields.length > 0 && (
        <div className="space-y-4">
          {visibleFields.map((field) => {
            if (field.type === "external") {
              return (
                <div key={field.key} className="flex items-start gap-2">
                  <AlertTriangle size={14} className="mt-[3px] shrink-0 text-warning" />
                  <div className="min-w-0 space-y-0.5">
                    <FieldHead field={field} />
                    <p className="text-12 text-dim break-keep">다른 사이트에서 마쳐야 하는 요청이라 여기서는 답할 수 없습니다. 에이전트의 CLI에서 답하거나 거절하세요.</p>
                  </div>
                </div>
              );
            }

            const current = values[field.key];
            const isMulti = field.type === "multiselect";

            if (field.type === "boolean") {
              return (
                <label key={field.key} className="flex items-start gap-2.5 pointer-coarse:py-[12px] cursor-pointer">
                  <input
                    type="checkbox"
                    checked={Boolean(current)}
                    onChange={(e) => editValues((prev) => ({ ...prev, [field.key]: e.target.checked }))}
                    className="mt-[3px] size-[14px] shrink-0 accent-accent"
                  />
                  <FieldHead field={field} />
                </label>
              );
            }

            if (field.options && field.options.length > 0) {
              return (
                <div key={field.key} className="space-y-1.5">
                  {field !== titled?.field
                    ? <FieldHead field={field} question={item.question} count={isMulti ? choiceCount(field) : undefined} />
                    : isMulti && <div className="text-12 text-dim">{choiceCount(field)}</div>}
                  <div className="-mx-2.5 space-y-0.5">
                    {field.options.map((opt) => {
                      const optVal = opt.value ?? opt.label;
                      const selected = isMulti
                        ? Array.isArray(current) && current.includes(optVal)
                        : current === optVal;
                      return (
                        <Choice
                          key={optVal}
                          label={opt.label}
                          description={opt.description}
                          several={isMulti}
                          selected={selected}
                          onSelect={() => {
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
                        />
                      );
                    })}
                  </div>
                  {field.custom && (
                    <Input
                      size="32"
                      aria-label={`${field.title} 직접 입력`}
                      value={customInput[field.key] ?? ""}
                      onChange={(e) => editCustom((prev) => ({ ...prev, [field.key]: e.target.value }))}
                      placeholder={field.placeholder ?? "직접 입력 (선택)…"}
                    />
                  )}
                </div>
              );
            }

            return (
              <div key={field.key} className="space-y-1.5">
                {field !== titled?.field && <FieldHead field={field} question={item.question} />}
                <Input
                  size="32"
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

      <div className="flex flex-wrap items-center gap-2">
        {!hasExternalField && (
          <Button size="32" variant="primary" className="touch-hit" disabled={busy || !waits} onClick={submitFormAnswers}>
            답변 보내기
          </Button>
        )}
        <Button size="32" variant="ghost" className="touch-hit" disabled={busy || !waits} onClick={() => submitReply(buildFormReply(item, "reject"))}>
          {t("approval.reject")}
        </Button>
      </div>
    </div>
  );
}
