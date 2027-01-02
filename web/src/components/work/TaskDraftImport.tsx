import { useAppStore } from "../../store/app-store";
import { keepWorkDraft, useWorkDraftKeys, workDraft, type WorkDraft } from "../../store/work-drafts";
import { Button } from "../../ui/primitives";

export const taskDraftKey = (base: string, project: string) => `${base}:project:${encodeURIComponent(project)}`;

/** Opening B never selects A's draft. A deliberate copy includes text and
 * scheduling fields only, never links, a pending create or its request ID. */
export function TaskDraftImport({ base, target, onCopy }: { base: string; target: string; onCopy?: (draft: WorkDraft) => void }) {
  const projects = useAppStore((s) => s.projects);
  const keys = useWorkDraftKeys(base);
  const destination = taskDraftKey(base, target);
  if (!target || keys.includes(destination)) return null;
  const sources = projects.flatMap((p) => {
    const key = taskDraftKey(base, p.id);
    const source = keys.includes(key) ? workDraft(key) : undefined;
    return source && !source.creation && source.fields.project === p.id ? [{ key, name: p.name }] : [];
  });
  // Older dialogs did not always store a project. Never guess its owner.
  const previous = workDraft(base);
  if (previous && !previous.sending) {
    const name = projects.find((p) => p.id === previous.fields.project)?.name;
    sources.push({ key: base, name: name ? `이전 버전 · ${name}` : "이전 버전 · 프로젝트 미확인" });
  }
  if (!sources.length) return null;
  const here = projects.find((p) => p.id === target)?.name;
  function copy(key: string) {
    const current = workDraft(key);
    if (!current || current.sending || workDraft(destination)) return;
    const { title = "", body = "", criteria = "", starts = "", due = "", priority = "0" } = current.fields;
    const draft: WorkDraft = { base: 0, fields: { project: target, title, body, criteria, starts, due, priority } };
    keepWorkDraft(destination, draft);
    onCopy?.(draft);
  }
  return (
    <details className="text-12 text-dim">
      <summary className="cursor-pointer touch:py-[13px]">다른 초안 가져오기</summary>
      <p className="my-1">선택한 초안을 {here}에 복사합니다. 원래 초안은 남습니다.</p>
      {sources.map(({ key, name }) => (
        <div key={key} className="flex flex-wrap items-center justify-between gap-2 touch:min-h-[44px]">
          <span className="break-all">{name}</span>
          <Button size="24" onClick={() => copy(key)} aria-label={`${name} 초안 복사`}>복사</Button>
        </div>
      ))}
    </details>
  );
}
