import { useEffect, useMemo, useRef, useState } from "react";
import { Globe, Loader2, Plus, PlugZap, TerminalSquare, X } from "lucide-react";
import { api, ApiError } from "../../../lib/api";
import {
  emptyMcpForm,
  mcpFormFromDefinition,
  mcpPayload,
  splitCommandLine,
  urlKeepsStoredValues,
  validateMcpForm,
  type ApplyResult,
  type KeyValueRow,
  type McpDefinitionView,
  type McpForm,
  type McpToolList as ToolListResult,
} from "../../../lib/extensions";
import { providerPath, sendWithConfirmation, type AskImpact } from "../../../lib/extensions-api";
import { cn } from "../../../lib/utils";
import { Modal } from "../../../ui/dialog";
import { Button, Input } from "../../../ui/primitives";
import { McpToolList } from "./McpToolList";

/** Changes that ask first while sessions run. */
export type McpChange = "off" | "edit" | "delete";

export function McpServerDialog({
  open,
  onOpenChange,
  providerId,
  editing,
  ask,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  providerId: string;
  /** Must be a stable snapshot: a new object resets the form. */
  editing?: { name: string; definition: McpDefinitionView };
  /** Confirms replacing a server that running sessions may be using. */
  ask: (name: string, action: McpChange) => AskImpact;
  onSaved: (providerId: string, name: string, apply?: ApplyResult) => void;
}) {
  const creating = !editing;
  const [form, setForm] = useState<McpForm>(emptyMcpForm);
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState<"" | "test" | "save">("");
  const [test, setTest] = useState<{ ok: true; result: ToolListResult } | { ok: false; message: string } | null>(null);
  const [saveError, setSaveError] = useState("");
  // A test answer for an older form state is dropped.
  const testRun = useRef(0);

  useEffect(() => {
    if (!open) return;
    setForm(editing ? mcpFormFromDefinition(editing.name, editing.definition) : emptyMcpForm());
    setTouched(false);
    setTest(null);
    setSaveError("");
  }, [open, editing]);

  const errors = useMemo(() => validateMcpForm(form, creating), [form, creating]);
  const valid = Object.keys(errors).length === 0;
  const parsed = form.type === "local" ? splitCommandLine(form.command) : null;
  const rowsKey = form.type === "local" ? "env" : "headers";
  const rows = form[rowsKey];

  const update = (patch: Partial<McpForm>) => {
    setForm((f) => ({ ...f, ...patch }));
    testRun.current++;
    setTest(null);
  };
  const updateRow = (index: number, patch: Partial<KeyValueRow>) =>
    update({ [rowsKey]: rows.map((row, i) => (i === index ? { ...row, ...patch } : row)) } as Partial<McpForm>);

  async function runTest() {
    setTouched(true);
    if (!valid) return;
    setBusy("test");
    setTest(null);
    const run = ++testRun.current;
    try {
      const result = await api<ToolListResult>(providerPath(providerId, "extensions", "mcp-test"), {
        method: "POST",
        body: { name: form.name || "connection-test", definition: mcpPayload(form) },
      });
      if (run === testRun.current) setTest({ ok: true, result });
    } catch (err) {
      if (run === testRun.current) setTest({ ok: false, message: err instanceof ApiError ? err.message : "연결 테스트에 실패했습니다." });
    } finally {
      setBusy("");
    }
  }

  async function save() {
    setTouched(true);
    if (!valid) return;
    setBusy("save");
    setSaveError("");
    try {
      const res = await sendWithConfirmation<{ apply?: ApplyResult }>(
        "PUT",
        providerPath(providerId, "mcp", form.name),
        { ...mcpPayload(form), ...(creating ? { create: true } : {}) },
        ask(form.name, "edit"),
      );
      if (!res) return;
      onSaved(providerId, form.name, res.apply);
      onOpenChange(false);
    } catch (err) {
      setSaveError(err instanceof ApiError ? err.message : "저장하지 못했습니다.");
    } finally {
      setBusy("");
    }
  }

  const show = (key: string) => (touched ? errors[key] : undefined);

  return (
    <Modal
      open={open}
      onOpenChange={(next) => busy === "" && onOpenChange(next)}
      title={creating ? "MCP 서버 추가" : `${editing?.name} 편집`}
      description="이 Provider를 쓰는 모든 프로젝트에서 사용할 수 있게 됩니다."
      className="max-w-xl"
    >
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <div
          role="radiogroup"
          aria-label="서버 종류"
          className="grid grid-cols-2 gap-1 rounded-lg border border-border bg-bg p-1"
          onKeyDown={(e) => {
            if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(e.key)) return;
            e.preventDefault();
            const next = form.type === "local" ? "remote" : "local";
            update({ type: next });
            (e.currentTarget.querySelector(`[data-value="${next}"]`) as HTMLElement | null)?.focus();
          }}
        >
          {(
            [
              ["local", "로컬 명령", "이 컴퓨터에서 실행하는 stdio 서버", <TerminalSquare key="l" size={14} />],
              ["remote", "원격 URL", "HTTP로 연결하는 서버", <Globe key="r" size={14} />],
            ] as const
          ).map(([value, label, hint, icon]) => (
            <button
              key={value}
              type="button"
              role="radio"
              data-value={value}
              aria-checked={form.type === value}
              tabIndex={form.type === value ? 0 : -1}
              onClick={() => update({ type: value })}
              className={cn(
                "flex items-start gap-2 rounded-md px-2.5 py-2 text-left transition-colors cursor-pointer",
                form.type === value ? "bg-panel2 text-text shadow-sm ring-1 ring-border2" : "text-dim hover:text-text",
              )}
            >
              <span className={cn("mt-0.5", form.type === value ? "text-accent" : "text-faint")}>{icon}</span>
              <span className="min-w-0">
                <span className="block text-[12.5px] font-medium">{label}</span>
                <span className="block text-[11px] text-faint leading-snug">{hint}</span>
              </span>
            </button>
          ))}
        </div>

        <Field label="이름" error={show("name")} hint={creating ? "도구 이름 앞에 붙습니다. 예: github" : "이름은 바꿀 수 없습니다."}>
          <Input
            value={form.name}
            disabled={!creating}
            onChange={(e) => update({ name: e.target.value.trim() })}
            placeholder="github"
            className="font-mono"
            aria-invalid={Boolean(show("name"))}
            autoFocus={creating}
          />
        </Field>

        {form.type === "local" ? (
          <Field label="실행 명령" error={show("command")} hint="셸처럼 따옴표로 묶을 수 있습니다. 변수 확장은 하지 않습니다.">
            <Input
              value={form.command}
              onChange={(e) => update({ command: e.target.value })}
              placeholder="npx -y @modelcontextprotocol/server-github"
              className="font-mono"
              aria-invalid={Boolean(show("command"))}
            />
            {parsed && parsed.args.length > 0 && (
              <div className="mt-1.5 flex flex-wrap gap-1" aria-label="실행할 인자">
                {parsed.args.map((arg, i) => (
                  <code key={i} className={cn("rounded border px-1.5 py-0.5 font-mono text-[11px]", i === 0 ? "border-accent/35 bg-accent/10 text-text" : "border-border bg-panel2 text-dim")}>
                    {arg === "" ? <span className="font-sans italic text-faint">빈 인자</span> : arg}
                  </code>
                ))}
              </div>
            )}
          </Field>
        ) : (
          <Field
            label="서버 URL"
            error={show("url")}
            hint={
              urlKeepsStoredValues(form.url)
                ? "•••는 저장된 값입니다. 그대로 두면 유지되고, 값을 입력하면 바뀌고, 매개변수를 지우면 삭제됩니다. 서버 주소를 바꾸면 값을 다시 입력하세요."
                : "Streamable HTTP 엔드포인트. 예: https://example.com/mcp"
            }
          >
            <Input
              value={form.url}
              onChange={(e) => update({ url: e.target.value })}
              placeholder="https://"
              className="font-mono"
              inputMode="url"
              aria-invalid={Boolean(show("url"))}
            />
          </Field>
        )}

        <fieldset className="space-y-1.5">
          <legend className="flex w-full items-center justify-between text-[12px] font-medium text-text">
            <span>{form.type === "local" ? "환경 변수" : "헤더"}</span>
            <button
              type="button"
              onClick={() => update({ [rowsKey]: [...rows, { key: "", value: "", stored: false }] } as Partial<McpForm>)}
              className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11.5px] text-accent hover:bg-accent/10 cursor-pointer"
            >
              <Plus size={12} /> 추가
            </button>
          </legend>
          <p className="text-[11px] text-faint">
            값은 저장 후 다시 표시되지 않습니다. 비워 두면 저장된 값을 유지하고, 지우려면 행을 삭제하세요.
            {form.type === "local" ? " 실행 명령을 바꾸면" : " 서버 주소를 바꾸면"} 저장된 값을 다시 입력해야 합니다.
          </p>
          {rows.length === 0 && <p className="rounded-md border border-dashed border-border px-2.5 py-2 text-[11.5px] text-faint">없음</p>}
          {rows.map((row, i) => (
            <div key={i} className="space-y-0.5">
              <div className="flex items-center gap-1.5">
                <div className="w-[42%] shrink-0">
                  <Input
                    value={row.key}
                    disabled={row.stored}
                    onChange={(e) => updateRow(i, { key: e.target.value.trim() })}
                    placeholder={form.type === "local" ? "API_TOKEN" : "Authorization"}
                    aria-label={`${i + 1}번째 이름`}
                    className="font-mono text-[12px]"
                  />
                </div>
                <div className="min-w-0 flex-1">
                  <Input
                    type="password"
                    autoComplete="off"
                    value={row.value}
                    onChange={(e) => updateRow(i, { value: e.target.value })}
                    placeholder={row.stored ? "저장된 값 유지" : "값"}
                    aria-label={`${i + 1}번째 값`}
                    className="font-mono text-[12px]"
                  />
                </div>
                <button
                  type="button"
                  aria-label={`${row.key || `${i + 1}번째`} 삭제`}
                  onClick={() => update({ [rowsKey]: rows.filter((_, j) => j !== i) } as Partial<McpForm>)}
                  className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md text-faint hover:bg-panel2 hover:text-danger cursor-pointer"
                >
                  <X size={14} />
                </button>
              </div>
              {show(`row${i}`) && <p className="text-[11px] text-danger">{show(`row${i}`)}</p>}
            </div>
          ))}
        </fieldset>

        <section aria-live="polite" className="rounded-lg border border-border bg-panel2/40">
          <div className="flex items-center justify-between gap-2 px-3 py-2">
            <div className="min-w-0">
              <div className="text-[12.5px] font-medium text-text">연결 테스트</div>
              <div className="text-[11px] text-faint">저장하기 전에 서버를 실행해 도구 목록을 확인합니다.</div>
            </div>
            <Button size="xs" variant="secondary" onClick={() => void runTest()} disabled={busy !== ""}>
              {busy === "test" ? <Loader2 size={12} className="animate-spin" /> : <PlugZap size={12} />}
              {busy === "test" ? "확인 중…" : "테스트"}
            </Button>
          </div>
          {test && (
            <div className="border-t border-border px-3 py-2.5">
              {test.ok ? (
                <div className="space-y-2">
                  <p className="text-[12px] text-success">
                    연결됨 · 도구 {test.result.tools.length}개
                    {test.result.serverInfo?.name && <span className="text-faint"> · {test.result.serverInfo.name}</span>}
                  </p>
                  <McpToolList tools={test.result.tools} dense />
                </div>
              ) : (
                <p className="text-[12px] text-danger whitespace-pre-wrap break-words">{test.message}</p>
              )}
            </div>
          )}
        </section>

        {saveError && <p className="rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger">{saveError}</p>}

        <div className="flex justify-end gap-2 pt-1">
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={busy !== ""}>
            취소
          </Button>
          <Button type="submit" variant="primary" disabled={busy !== "" || (touched && !valid)}>
            {busy === "save" ? "저장 중…" : creating ? "서버 추가" : "변경 저장"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

function Field({ label, hint, error, children }: { label: string; hint?: string; error?: string; children: React.ReactNode }) {
  return (
    <label className="block space-y-1">
      <span className="block text-[12px] font-medium text-text">{label}</span>
      {children}
      {error ? <span className="block text-[11px] text-danger">{error}</span> : hint && <span className="block text-[11px] text-faint">{hint}</span>}
    </label>
  );
}
