import { useEffect, useMemo, useState } from "react";
import { ClipboardPaste, Loader2, Pencil, Trash2 } from "lucide-react";
import { api, ApiError } from "../../../lib/api";
import { parseSkillMarkdown, skillOriginLabel, skillPathLabel, validateSkill, type ApplyResult, type SkillDetail } from "../../../lib/extensions";
import { providerPath } from "../../../lib/extensions-api";
import { renderMarkdownHtml } from "../../../lib/markdown";
import { cn } from "../../../lib/utils";
import { Modal } from "../../../ui/dialog";
import { Badge, Button, Input } from "../../../ui/primitives";

export function SkillViewDialog({
  providerId,
  workspaceId,
  skillId,
  onOpenChange,
  onEdit,
  onDelete,
}: {
  providerId: string;
  workspaceId?: string;
  skillId: string | null;
  onOpenChange: (open: boolean) => void;
  onEdit: (skill: SkillDetail) => void;
  onDelete: (skill: SkillDetail) => void;
}) {
  const [skill, setSkill] = useState<SkillDetail | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    setSkill(null);
    setError("");
    if (!skillId) return;
    const ac = new AbortController();
    const scope = workspaceId ? `?workspace=${encodeURIComponent(workspaceId)}` : "";
    api<SkillDetail>(providerPath(providerId, "skills", skillId) + scope, { signal: ac.signal })
      .then((detail) => {
        if (!ac.signal.aborted) setSkill(detail);
      })
      .catch((err) => {
        if (!ac.signal.aborted) setError(err instanceof ApiError ? err.message : "스킬을 불러오지 못했습니다.");
      });
    return () => ac.abort();
  }, [providerId, workspaceId, skillId]);

  const html = useMemo(() => (skill?.content ? renderMarkdownHtml(skill.content, { skipHighlight: true }) : ""), [skill?.content]);

  return (
    <Modal open={skillId !== null} onOpenChange={onOpenChange} title={skill?.name ?? skillId ?? ""} description={skill?.description} className="max-w-2xl">
      {!skill && !error && (
        <div className="flex items-center gap-2 py-6 text-[12.5px] text-faint">
          <Loader2 size={14} className="animate-spin" /> 불러오는 중…
        </div>
      )}
      {error && <p className="text-[12.5px] text-danger">{error}</p>}
      {skill && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Badge className={skill.origin === "managed" ? "text-accent border-accent/30 bg-accent/10" : ""}>{skillOriginLabel(skill.origin)}</Badge>
            {skill.path && (
              <span className="min-w-0 truncate font-mono text-[12px] text-faint" title={skill.path}>
                {skillPathLabel(skill.path)}
              </span>
            )}
          </div>
          {!skill.editable && <p className="text-[12px] text-faint">ez-code가 관리하지 않는 스킬이라 읽기 전용입니다.</p>}
          {html ? (
            <div className="prose-ez max-h-[52dvh] overflow-y-auto rounded-md border border-border bg-bg/60 px-3.5 py-3 text-[13px]" dangerouslySetInnerHTML={{ __html: html }} />
          ) : (
            <p className="text-[12px] text-faint">본문이 비어 있거나 필요할 때 불러오는 스킬입니다.</p>
          )}
          {skill.editable && (
            <div className="flex justify-end gap-2">
              <Button variant="danger" size="sm" onClick={() => onDelete(skill)}>
                <Trash2 size={13} /> 삭제
              </Button>
              <Button variant="secondary" size="sm" onClick={() => onEdit(skill)}>
                <Pencil size={13} /> 편집
              </Button>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}

export function SkillEditDialog({
  open,
  onOpenChange,
  providerId,
  editing,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  providerId: string;
  editing?: SkillDetail;
  onSaved: (providerId: string, name: string, apply?: ApplyResult) => void;
}) {
  const creating = !editing;
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [body, setBody] = useState("");
  const [paste, setPaste] = useState(false);
  const [pasted, setPasted] = useState("");
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [saveError, setSaveError] = useState("");

  useEffect(() => {
    if (!open) return;
    setName(editing?.id ?? "");
    setDescription(editing?.description ?? "");
    setBody(editing?.content ?? "");
    setPaste(false);
    setPasted("");
    setTouched(false);
    setSaveError("");
  }, [open, editing]);

  const errors = validateSkill(name, description, body, creating);

  function applyPaste() {
    const parsed = parseSkillMarkdown(pasted);
    if (parsed.name && creating) setName(parsed.name);
    if (parsed.description) setDescription(parsed.description);
    setBody(parsed.body);
    setPaste(false);
    // Show what the import got wrong (an invalid name, a multi-line description) right away.
    setTouched(true);
  }

  async function save() {
    setTouched(true);
    if (Object.keys(errors).length > 0) return;
    setBusy(true);
    setSaveError("");
    try {
      const res = await api<{ apply?: ApplyResult }>(providerPath(providerId, "skills", name), {
        method: "PUT",
        body: { description: description.trim(), content: body, ...(creating ? { create: true } : {}) },
      });
      onSaved(providerId, name, res.apply);
      onOpenChange(false);
    } catch (err) {
      setSaveError(err instanceof ApiError ? err.message : "저장하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open={open}
      onOpenChange={(next) => !busy && onOpenChange(next)}
      title={creating ? "스킬 추가" : `${editing?.name} 편집`}
      description="에이전트가 설명을 보고 필요할 때 본문을 읽어 따릅니다."
      className="max-w-2xl"
    >
      <form
        className="space-y-3.5"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        {creating && (
          <div className="flex justify-end">
            <button
              type="button"
              aria-pressed={paste}
              onClick={() => setPaste((v) => !v)}
              className={cn("inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-[12px] cursor-pointer", paste ? "bg-accent/12 text-accent" : "text-dim hover:bg-panel2 hover:text-text")}
            >
              <ClipboardPaste size={13} /> SKILL.md 붙여넣기
            </button>
          </div>
        )}
        {paste ? (
          <div className="space-y-2">
            <textarea
              value={pasted}
              onChange={(e) => setPasted(e.target.value)}
              placeholder={"---\nname: release-notes\ndescription: 릴리스 노트를 작성할 때 사용\n---\n\n# 절차\n…"}
              aria-label="SKILL.md 전체 내용"
              rows={12}
              className="w-full resize-y rounded-md border border-border bg-bg px-2.5 py-2 font-mono text-[12px] text-text placeholder:text-faint outline-none focus:border-accent"
            />
            <div className="flex justify-end">
              <Button size="sm" variant="secondary" onClick={applyPaste} disabled={!pasted.trim()}>
                내용 가져오기
              </Button>
            </div>
          </div>
        ) : (
          <>
            <label className="block space-y-1">
              <span className="block text-[12px] font-medium text-text">이름</span>
              <Input value={name} disabled={!creating} onChange={(e) => setName(e.target.value.trim())} placeholder="release-notes" className="font-mono" autoFocus={creating} />
              {touched && errors.name ? <span className="block text-[12px] text-danger">{errors.name}</span> : <span className="block text-[12px] text-faint">영문 소문자·숫자·하이픈</span>}
            </label>
            <label className="block space-y-1">
              <span className="block text-[12px] font-medium text-text">설명</span>
              <Input value={description} onChange={(e) => setDescription(e.target.value)} placeholder="릴리스 노트를 작성할 때 사용합니다." />
              {touched && errors.description && <span className="block text-[12px] text-danger">{errors.description}</span>}
            </label>
            <label className="block space-y-1">
              <span className="block text-[12px] font-medium text-text">본문 (Markdown)</span>
              <textarea
                value={body}
                onChange={(e) => setBody(e.target.value)}
                rows={12}
                placeholder={"# 절차\n\n1. 변경 내역을 모읍니다.\n2. …"}
                className="w-full resize-y rounded-md border border-border bg-bg px-2.5 py-2 font-mono text-[12px] leading-relaxed text-text placeholder:text-faint outline-none focus:border-accent"
              />
              {touched && errors.body && <span className="block text-[12px] text-danger">{errors.body}</span>}
            </label>
          </>
        )}
        {saveError && <p className="rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger">{saveError}</p>}
        <div className="flex justify-end gap-2 pt-1">
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={busy}>
            취소
          </Button>
          <Button type="submit" variant="primary" disabled={busy || paste}>
            {busy ? "저장 중…" : creating ? "스킬 추가" : "변경 저장"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
