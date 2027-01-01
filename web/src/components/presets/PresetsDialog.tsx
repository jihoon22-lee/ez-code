// The role presets of this installation: the list, and the form of one.
import { useState } from "react";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { createPreset, deletePreset, INSTRUCTIONS_BYTES, presetLine, updatePreset, type AgentPreset, type PresetDraft } from "../../lib/presets";
import { choosesMode, choosesModel, modeName } from "../../lib/provider-protocols";
import { reportFailure } from "../../lib/refusal";
import { useAppStore } from "../../store/app-store";
import { reloadPresets, usePresets } from "../../store/presets";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { DialogActions, Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button, IconButton, Input, Select } from "../../ui/primitives";

/** What the form is about: a preset there is, or a new one. */
interface Editing {
  of?: AgentPreset;
  form: PresetDraft;
}

const formOf = (from: Partial<PresetDraft> = {}): PresetDraft => ({
  name: from.name ?? "",
  provider: from.provider ?? "",
  model: from.model ?? "",
  variant: from.variant ?? "",
  agent: from.agent ?? "",
  instructions: from.instructions ?? "",
});

export function PresetsDialog() {
  const opened = useUI((s) => s.presetsDialog);
  const close = () => useUI.getState().setPresetsDialog(null);
  const { data: presets, error } = usePresets();
  const [editing, setEditing] = useState<Editing | undefined>(() => opened?.draft && { form: formOf(opened.draft) });
  const [touched, setTouched] = useState(false);
  const [asking, setAsking] = useState<"close" | "back">();
  const [removing, setRemoving] = useState<AgentPreset>();

  // From another dialog it is only about the new one: that one is done then.
  const done = () => {
    setTouched(false);
    if (opened?.draft) close();
    else setEditing(undefined);
  };
  const leave = (how: "close" | "back") => (touched ? setAsking(how) : how === "close" ? close() : done());

  return (
    <Modal
      open
      onOpenChange={(open) => !open && leave("close")}
      title={!editing ? "역할 프리셋" : editing.of ? "프리셋 편집" : "프리셋 만들기"}
      description={editing ? undefined : "Provider, 모델, 에이전트 모드와 지침을 묶어 이름을 붙입니다. 새 세션, 작업 맡기기와 예약에서 고를 수 있습니다."}
      className="max-w-xl"
    >
      {editing ? (
        <PresetForm
          key={editing.of?.id ?? ""}
          editing={editing}
          onTouch={() => setTouched(true)}
          onCancel={() => leave("back")}
          onSaved={() => {
            void reloadPresets();
            done();
          }}
        />
      ) : (
        <div className="space-y-3">
          {error !== undefined && <FormError>프리셋을 읽지 못했습니다. {refusalText(error)}</FormError>}
          {presets?.length === 0 && <p className="py-4 text-center text-13 text-dim">아직 만든 프리셋이 없습니다. 예를 들어 ‘검토자’에 읽기 전용 모드와 검토 지침을 묶어 두세요.</p>}
          {!presets && error === undefined && <p role="status" className="py-4 text-center text-13 text-faint">불러오는 중…</p>}
          {presets && presets.length > 0 && (
            <ul aria-label="역할 프리셋" className="divide-y divide-border rounded-lg border border-border bg-bg">
              {presets.map((p) => (
                <PresetRow key={p.id} preset={p} onEdit={() => setEditing({ of: p, form: formOf(p) })} onRemove={() => setRemoving(p)} />
              ))}
            </ul>
          )}
          <DialogActions>
            <Button variant="primary" disabled={!presets} onClick={() => setEditing({ form: formOf() })}>
              <Plus size={13} aria-hidden /> 프리셋 만들기
            </Button>
          </DialogActions>
        </div>
      )}
      <ConfirmDialog
        open={asking !== undefined}
        onOpenChange={() => setAsking(undefined)}
        title="쓰던 내용 버리기"
        description="저장하지 않은 프리셋을 버립니다. 버린 내용은 되돌릴 수 없습니다."
        confirmLabel="버리기"
        cancelLabel="돌아가기"
        danger
        onConfirm={() => (asking === "close" ? close() : done())}
      />
      <ConfirmDialog
        open={removing !== undefined}
        onOpenChange={() => setRemoving(undefined)}
        title="프리셋 삭제"
        description={`‘${removing?.name}’ 프리셋을 삭제합니다. 이미 연 세션은 받은 역할을 그대로 씁니다.`}
        confirmLabel="삭제"
        danger
        onConfirm={async () => {
          await deletePreset(removing!.id).catch((err: unknown) => reportFailure("프리셋을 삭제하지 못했습니다", err));
          await reloadPresets();
        }}
      />
    </Modal>
  );
}

function PresetRow({ preset, onEdit, onRemove }: { preset: AgentPreset; onEdit: () => void; onRemove: () => void }) {
  const providers = useAppStore((s) => s.providers);
  return (
    <li className="flex items-center gap-2 px-3 py-2.5">
      <div className="min-w-0 flex-1 text-13">
        <p className="truncate font-medium text-text">{preset.name}</p>
        <p className="break-words text-dim">{presetLine(preset, providers)}</p>
        {preset.instructions && <p className="line-clamp-2 break-words text-faint">{preset.instructions}</p>}
      </div>
      <div className="flex shrink-0 items-center gap-1 max-md:gap-4 pointer-coarse:gap-4">
        <IconButton aria-label={`${preset.name} 편집`} title="편집" onClick={onEdit}>
          <Pencil size={13} />
        </IconButton>
        <IconButton aria-label={`${preset.name} 삭제`} title="삭제" danger onClick={onRemove}>
          <Trash2 size={13} />
        </IconButton>
      </div>
    </li>
  );
}

function PresetForm({ editing: { of, form: initial }, onTouch, onCancel, onSaved }: { editing: Editing; onTouch: () => void; onCancel: () => void; onSaved: () => void }) {
  const providers = useAppStore((s) => s.providers);
  const [form, setForm] = useState(() => ({ ...initial, provider: initial.provider || providers[0]?.id || "" }));
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const provider = providers.find((p) => p.id === form.provider);
  const variants = provider?.variants?.[form.model || provider.defaultModel] ?? [];
  const bytes = new TextEncoder().encode(form.instructions).length;
  const set = (patch: Partial<PresetDraft>) => {
    setForm((f) => ({ ...f, ...patch }));
    setProblem("");
    onTouch();
  };
  /** What is stored stays on the list, also while the Provider does not offer it. */
  const offered = (list: readonly string[] = [], value = "") => (value && !list.includes(value) ? [value, ...list] : list);

  async function save() {
    if (busy) return;
    if (!form.name.trim()) return setProblem("이름을 입력하세요.");
    if (bytes > INSTRUCTIONS_BYTES) return setProblem("지침은 8KB까지 쓸 수 있습니다.");
    setBusy(true);
    try {
      await (of ? updatePreset(of.id, of.revision, form) : createPreset(form));
      onSaved();
    } catch (err) {
      setProblem(refusalText(err, "응답을 받지 못했습니다. 목록에서 저장되었는지 확인하세요."));
      setBusy(false);
    }
  }

  return (
    <form
      className="space-y-3.5"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      <Field label="이름">
        <Input autoFocus value={form.name} maxLength={60} disabled={busy} placeholder="예: 검토자" onChange={(e) => set({ name: e.target.value })} />
      </Field>
      <div className="grid gap-2 sm:grid-cols-2">
        <Field label="Provider">
          <Select className="w-full" value={form.provider} disabled={busy} onChange={(e) => set({ provider: e.target.value, model: "", agent: "", variant: "" })}>
            {form.provider && !provider && <option value={form.provider}>{form.provider} (등록되지 않음)</option>}
            {providers.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </Select>
        </Field>
        {(!provider || choosesModel(provider)) && (
          <Field label="모델">
            <Select className="w-full" value={form.model} disabled={busy} onChange={(e) => set({ model: e.target.value, variant: "" })}>
              <option value="">Provider의 기본 모델</option>
              {offered(provider?.models, form.model).map((m) => (
                <option key={m} value={m}>
                  {m}
                </option>
              ))}
            </Select>
          </Field>
        )}
        {(!provider || choosesMode(provider)) && (
          <Field label="에이전트 모드">
            <Select className="w-full" value={form.agent} disabled={busy} onChange={(e) => set({ agent: e.target.value })}>
              <option value="">Provider의 기본 모드</option>
              {offered(provider?.agents, form.agent).map((a) => (
                <option key={a} value={a}>
                  {modeName(provider, a)}
                </option>
              ))}
            </Select>
          </Field>
        )}
        {(variants.length > 0 || form.variant) && (
          <Field label="추론 강도">
            <Select className="w-full" value={form.variant} disabled={busy} onChange={(e) => set({ variant: e.target.value })}>
              <option value="">기본 강도</option>
              {offered(variants, form.variant).map((v) => (
                <option key={v} value={v}>
                  {v}
                </option>
              ))}
            </Select>
          </Field>
        )}
      </div>
      <Field label="지침 (선택)">
        <TextArea
          rows={7}
          value={form.instructions}
          disabled={busy}
          placeholder="예: 코드를 고치지 말고 문제만 찾아 주세요. 근거가 되는 파일과 줄을 함께 적어 주세요."
          onChange={(e) => set({ instructions: e.target.value })}
        />
      </Field>
      <p className="text-12 text-dim">
        지침은 세션의 첫 메시지와 함께 전하고, 대화를 압축한 뒤에 다시 전합니다. 나중에 고쳐도 이미 연 세션은 바뀌지 않습니다.
        {bytes > INSTRUCTIONS_BYTES * 0.8 && <span className={bytes > INSTRUCTIONS_BYTES ? "text-danger" : ""}> {(bytes / 1024).toFixed(1)}/8KB</span>}
      </p>
      <FormError>{problem}</FormError>
      <DialogActions>
        <Button variant="ghost" disabled={busy} onClick={onCancel}>
          취소
        </Button>
        <Button type="submit" variant="primary" disabled={busy}>
          {busy ? "저장하는 중…" : "저장"}
        </Button>
      </DialogActions>
    </form>
  );
}
