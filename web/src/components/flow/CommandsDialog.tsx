// The preparation and the checks of a Project.
import { useMemo, useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import { ApiError } from "../../lib/api";
import { COMMANDS_CHANGED, saveCommands, type ProjectCommand, type ProjectCommands } from "../../lib/flow";
import { shortcutLabel } from "../../lib/shortcuts";
import { useAppStore } from "../../store/app-store";
import { projectCommands, useProjectCommands } from "../../store/flow";
import { toast } from "../../store/toast-store";
import { refusalText } from "../../store/work-actions";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { DialogActions, Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button, IconButton, Input } from "../../ui/primitives";
import { ConflictChoice } from "../work/ConflictChoice";
import { sends } from "../work/GrowingText";
import { commandsOf, commandsText, formOf, MAX_CHECKS, newRow, sameCommands, type CommandRow, type CommandsForm } from "./commands-form";

export function CommandsDialog({ project, onClose }: { project: string; onClose: () => void }) {
  const name = useAppStore((s) => s.projects.find((p) => p.id === project)?.name);
  const { data, error } = useProjectCommands(project);
  // What is typed, and the list it was begun on. Until then the form shows the list as it is now.
  const [typed, setTyped] = useState<{ on: ProjectCommands; form: CommandsForm }>();
  /** What somebody else saved while this was typed. */
  const [theirs, setTheirs] = useState<ProjectCommands>();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [asking, setAsking] = useState(false);

  const listed = useMemo(() => data && formOf(data.commands), [data]);
  const form = typed?.form ?? listed;
  const mine = typed && commandsOf(typed.form);
  const changed = mine !== undefined && !sameCommands(mine, typed!.on.commands);

  async function save(version: string, commands: ProjectCommand[]) {
    if (busy) return;
    setBusy(true);
    setProblem("");
    try {
      await saveCommands(project, version, commands);
      await projectCommands.reload(project);
      return saved();
    } catch (err) {
      const conflict = err instanceof ApiError && err.code === COMMANDS_CHANGED;
      if (conflict || (err instanceof ApiError && err.status === 0)) {
        await projectCommands.reload(project);
        const now = projectCommands.get(project).data;
        // A save whose answer was lost, or one that was made twice.
        if (now && now.version !== version && sameCommands(now.commands, commands)) return saved();
        if (conflict && now && now.version !== version) {
          setTheirs(now);
          setBusy(false);
          return;
        }
      }
      setProblem(refusalText(err));
    }
    setBusy(false);
  }
  function saved() {
    toast("명령을 저장했습니다", "success");
    onClose();
  }
  const put = (next: CommandsForm) => {
    setTyped({ on: typed?.on ?? data!, form: next });
    setProblem("");
  };
  const submit = () => changed && !theirs && void save(typed!.on.version, mine);

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (open || busy) return;
        if (changed) setAsking(true);
        else onClose();
      }}
      title="준비 명령과 검사"
      description={name}
      className="max-w-2xl"
    >
      {theirs && mine ? (
        <ConflictChoice
          noun="명령"
          save="내 명령으로 저장"
          mine={commandsText(mine)}
          theirs={commandsText(theirs.commands)}
          onMine={() => {
            // Back in the form, where a refusal can be answered.
            setTyped({ on: theirs, form: typed.form });
            setTheirs(undefined);
            void save(theirs.version, mine);
          }}
          onTheirs={() => {
            setTyped(undefined);
            setTheirs(undefined);
          }}
        />
      ) : form ? (
        <form
          className="space-y-5"
          onSubmit={(e) => e.preventDefault()}
          onKeyDown={(e) => {
            if (!sends(e)) return;
            e.preventDefault();
            submit();
          }}
        >
          <p className="text-[12.5px] leading-relaxed text-dim">
            명령은 이 호스트에서 ez-code를 실행한 계정의 권한으로 실행합니다. 이 화면에서만 바꿀 수 있습니다. 에이전트나 저장소에 있는 파일이 명령을 바꿀 수는 없습니다.
          </p>
          <Part title="준비 명령" when="ez-code가 새 Worktree를 만들 때마다 세션의 첫 메시지를 보내기 전에 한 번 실행합니다. 비워 두면 준비하지 않고 시작합니다.">
            <p className="text-[12.5px] leading-relaxed text-dim">
              여러 줄을 쓸 수 있고, 실패한 줄에서 멈춥니다. <code className="font-mono text-text">$EZ_SOURCE_PATH</code>는 Worktree를 만든 원래 폴더입니다.
            </p>
            <Script
              label="준비 명령"
              row={form.prepare}
              disabled={busy}
              placeholder={'cp "$EZ_SOURCE_PATH/.env" .\npnpm install'}
              onChange={(prepare) => put({ ...form, prepare })}
            />
          </Part>
          <Part title="검사" when="‘실행’을 누를 때와, ‘검사가 실패하면 세션에 돌려보내기’를 켠 작업의 세션이 일을 마쳤을 때 실행합니다. 시험이나 린트처럼 변경이 괜찮은지 알려 주는 명령을 등록하세요.">
            {form.checks.map((row) => (
              <Check
                key={row.key}
                row={row}
                disabled={busy}
                onChange={(next) => put({ ...form, checks: form.checks.map((r) => (r === row ? next : r)) })}
                onRemove={() => put({ ...form, checks: form.checks.filter((r) => r !== row) })}
              />
            ))}
            <div className="flex flex-wrap items-center gap-2">
              <Button disabled={busy || form.checks.length >= MAX_CHECKS} onClick={() => put({ ...form, checks: [...form.checks, newRow()] })}>
                <Plus size={13} /> 검사 추가
              </Button>
              {form.checks.length >= MAX_CHECKS && <span className="text-[12px] text-dim">검사는 {MAX_CHECKS}개까지 등록할 수 있습니다.</span>}
            </div>
          </Part>
          <FormError>{problem}</FormError>
          <DialogActions>
            <span className="mr-auto text-[12px] text-faint pointer-coarse:hidden">{shortcutLabel("Enter")}로 저장</span>
            <Button variant="primary" disabled={busy || !changed} onClick={submit}>
              {busy ? "저장하는 중…" : "저장"}
            </Button>
          </DialogActions>
        </form>
      ) : error ? (
        <div className="flex flex-wrap items-center gap-2">
          <FormError>{refusalText(error)}</FormError>
          <Button onClick={() => void projectCommands.reload(project)}>다시 시도</Button>
        </div>
      ) : (
        <p className="py-6 text-center text-[12.5px] text-dim">명령을 읽는 중…</p>
      )}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title="고친 명령 버리기"
        description="저장하지 않은 명령을 버리고 닫습니다. 버린 내용은 되돌릴 수 없습니다."
        confirmLabel="버리기"
        cancelLabel="돌아가기"
        danger
        onConfirm={onClose}
      />
    </Modal>
  );
}

function Part({ title, when, children }: { title: string; when: string; children: React.ReactNode }) {
  return (
    <section aria-label={title} className="space-y-2">
      <h3 className="text-[13px] font-semibold text-text">{title}</h3>
      <p className="text-[12.5px] leading-relaxed text-dim">{when}</p>
      {children}
    </section>
  );
}

interface RowProps {
  row: CommandRow;
  disabled: boolean;
  onChange: (row: CommandRow) => void;
}

function Check({ row, disabled, onChange, onRemove }: RowProps & { onRemove: () => void }) {
  return (
    <div data-check={row.id || "new"} className="space-y-2 rounded-lg border border-border bg-panel2/40 p-2.5">
      <div className="flex items-end gap-2">
        <Field label="이름" className="flex-1">
          <Input autoFocus={!row.id} value={row.name} disabled={disabled} placeholder="단위 시험" onChange={(e) => onChange({ ...row, name: e.target.value })} />
        </Field>
        <IconButton aria-label={`${row.name.trim() || "새"} 검사 빼기`} title="빼기" disabled={disabled} onClick={onRemove}>
          <Trash2 size={14} />
        </IconButton>
      </div>
      <Script label="명령" row={row} disabled={disabled} placeholder="go test ./..." onChange={onChange} />
    </div>
  );
}

function Script({ label, row, disabled, placeholder, onChange }: RowProps & { label: string; placeholder: string }) {
  return (
    <>
      <TextArea
        aria-label={label}
        rows={Math.min(12, Math.max(3, row.script.split("\n").length))}
        value={row.script}
        disabled={disabled}
        placeholder={placeholder}
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        className="font-mono text-[12.5px]"
        onChange={(e) => onChange({ ...row, script: e.target.value })}
      />
      <label className="flex items-center gap-2 text-[12px] font-medium text-dim">
        제한 시간
        <span className="w-16">
          <Input type="number" inputMode="numeric" min={1} max={60} value={row.minutes} disabled={disabled} className="tabular-nums" onChange={(e) => onChange({ ...row, minutes: e.target.value })} />
        </span>
        분
      </label>
    </>
  );
}
