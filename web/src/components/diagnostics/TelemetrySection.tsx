import { Plus, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import {
  canonicalHeaderKey,
  headersToReenter,
  MAX_TELEMETRY_HEADERS,
  saveTelemetry,
  telemetryChanged,
  telemetryForm,
  telemetryUpdate,
  type HeaderRow,
  type TelemetryForm,
  type TelemetrySettings,
  type TelemetryStatus,
} from "../../lib/diagnostics";
import { cn } from "../../lib/utils";
import { toast } from "../../store/toast-store";
import { Badge, Button, IconButton, Input } from "../../ui/primitives";
import { Field, Section, Until, When } from "./parts";
import { telemetrySettingsLoader, useTelemetrySettings } from "./use-diagnostics";

// Every attribute of a span (see usageSpan in telemetry.go): token counts,
// Provider, model, Native session ID and the response's times. This is all a
// Daemon without telemetry-otlp-v2 sends.
export const EXPORT_DESCRIPTION_V1 =
  "완료된 응답마다 토큰 수와 Provider·모델·세션 ID·시각만 OpenTelemetry(OTLP/HTTP JSON)로 보내며, 프롬프트와 응답 내용은 보내지 않고 켠 뒤에 완료된 사용량만 보냅니다.";

// Every attribute of the spans (see turnSpan, usageSpan and toolSpan in
// telemetry.go): token counts, Provider, model, agent and tool names, Native
// session and tool call IDs, the outcome and times.
export const EXPORT_DESCRIPTION =
  "사용자 요청 한 번(턴), 완료된 응답, 끝난 도구 호출마다 시각과 토큰 수, Provider·모델·에이전트·도구 이름, 세션·호출 ID, 성공 여부만 OpenTelemetry(OTLP/HTTP JSON)로 보내며, 프롬프트와 응답, 도구 입력·출력은 보내지 않고 켠 뒤에 끝난 것만 보냅니다.";

// The titles of the two counters, for each stage of the export.
const EXPORTED_TITLE_V1 = "수신기가 받은 span 수 (응답 1개가 span 1개)";
const EXPORTED_TITLE = "수신기가 받은 span 수 (턴, 응답, 도구 호출마다 1개)";
const PENDING_TITLE_V1 = "켠 뒤 완료되어 아직 보내지 않은 응답 수";
const PENDING_TITLE = "켠 뒤 끝나서 아직 보내지 않은 span 수 (턴은 마지막 응답 30초 뒤에 보냄)";

let rowSeq = 0;

function count(n: number | undefined): string {
  return (n ?? 0).toLocaleString("ko-KR");
}

/**
 * The experimental usage export: what it did (refreshed with every snapshot)
 * and its settings form. The status comes from the diagnostics snapshot; the
 * address and header names come only from GET /api/telemetry, read once when
 * the section opens. The form follows those settings until the user edits it;
 * from then on it keeps the edits until they are saved or dropped.
 */
export function TelemetrySection({
  status,
  now,
  spans,
  onSaved,
}: {
  status: TelemetryStatus | undefined;
  /** The Daemon's clock (see daemonNow). */
  now: number;
  /** The Daemon announced telemetry-otlp-v2: turn, response and tool call spans. */
  spans: boolean;
  onSaved: () => void;
}) {
  return (
    <Section
      title="사용량 내보내기"
      label="사용량 내보내기 (실험)"
      badge={<Badge className="text-violet border-violet/35 bg-violet/10">실험</Badge>}
    >
      <p className="-mt-1 mb-3 max-w-3xl text-[12px] leading-relaxed text-dim">{spans ? EXPORT_DESCRIPTION : EXPORT_DESCRIPTION_V1}</p>
      {/* Status beside the form only where the card itself is wide. */}
      <div className="@container">
        <div className="grid gap-4 @min-[760px]:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
          <ExportStatus status={status} now={now} spans={spans} />
          <ExportForm onSaved={onSaved} />
        </div>
      </div>
    </Section>
  );
}

function ExportStatus({ status, now, spans }: { status: TelemetryStatus | undefined; now: number; spans: boolean }) {
  if (!status) {
    return <p className="text-[12.5px] text-faint">내보내기 상태를 읽지 못했습니다.</p>;
  }
  return (
    <div className="min-w-0 self-start rounded-lg border border-border bg-panel2/40 px-3 py-1.5">
      <dl className="divide-y divide-border text-[12.5px]">
        <Field label="상태">
          {status.enabled ? (
            <span className="inline-flex flex-wrap items-center justify-end gap-x-1.5">
              <Badge className="text-success bg-success/12 border-success/35">켜짐</Badge>
              {(status.since ?? 0) > 0 && (
                <span className="text-[11.5px] text-faint">
                  <When at={status.since ?? 0} now={now} /> 켬
                </span>
              )}
            </span>
          ) : (
            <Badge>꺼짐</Badge>
          )}
        </Field>
        <Field label="보낸 span" title={spans ? EXPORTED_TITLE : EXPORTED_TITLE_V1}>
          <span className="tabular-nums">{count(status.exported)}</span>
        </Field>
        <Field label="거절된 span" title="수신기가 받지 않았거나 버린 span 수">
          <span className="tabular-nums">{count(status.rejected)}</span>
        </Field>
        {status.pending !== undefined && (
          <Field label="보낼 span" title={spans ? PENDING_TITLE : PENDING_TITLE_V1}>
            <span className="tabular-nums">{count(status.pending)}</span>
          </Field>
        )}
        <Field label="마지막 전송">
          {status.lastExportAt ? <When at={status.lastExportAt} now={now} /> : <span className="text-faint">없음</span>}
        </Field>
        {status.lastError ? (
          <Field label="마지막 오류">
            <span className="text-danger">{status.lastError}</span>
            {status.lastErrorAt ? (
              <span className="ml-1.5 text-[11.5px] text-faint">
                <When at={status.lastErrorAt} now={now} />
              </span>
            ) : null}
          </Field>
        ) : null}
        {status.retryAt ? (
          <Field label="다음 재시도">
            <Until at={status.retryAt} now={now} />
          </Field>
        ) : null}
      </dl>
      <p className="py-1.5 text-[11px] text-faint">보낸 수와 거절된 수는 Daemon이 시작된 뒤부터 셉니다.</p>
    </div>
  );
}

function ExportForm({ onSaved }: { onSaved: () => void }) {
  const { settings, loading, error: loadError } = useTelemetrySettings();
  if (!settings) {
    return (
      <div className="min-w-0 text-[12.5px]">
        {loadError ? (
          <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-danger">
            <span className="min-w-0 break-words">내보내기 설정을 읽지 못했습니다. {loadError}</span>
            <Button size="xs" variant="secondary" onClick={() => void telemetrySettingsLoader.load()} disabled={loading}>
              다시 시도
            </Button>
          </div>
        ) : (
          <p className="text-faint">내보내기 설정을 불러오는 중…</p>
        )}
      </div>
    );
  }
  return <ExportFormFields stored={settings} onSaved={onSaved} />;
}

function ExportFormFields({ stored, onSaved }: { stored: TelemetrySettings; onSaved: () => void }) {
  // The user's edits; null while the form shows the stored settings. Header
  // values exist only here, and go when the form is saved or dropped.
  const [draft, setDraft] = useState<TelemetryForm | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const switchLabel = useId();
  const endpointId = useId();

  const baseline = telemetryForm(stored);
  const form = draft ?? baseline;
  const reenter = draft ? headersToReenter(draft, stored) : [];
  const changed = draft !== null && telemetryChanged(draft, baseline);
  const full = form.headers.length >= MAX_TELEMETRY_HEADERS;

  const edit = (change: (f: TelemetryForm) => TelemetryForm) => {
    setDraft((d) => change(d ?? baseline));
    setError("");
  };
  const editRow = (id: string, patch: Partial<HeaderRow>) =>
    edit((f) => ({ ...f, headers: f.headers.map((r) => (r.id === id ? { ...r, ...patch } : r)) }));

  const cancel = () => {
    setDraft(null);
    setError("");
  };

  async function save() {
    if (!draft || saving) return;
    setSaving(true);
    setError("");
    try {
      // The answer is the stored settings from now on.
      telemetrySettingsLoader.replace(await saveTelemetry(telemetryUpdate(draft)));
      setDraft(null);
      toast("사용량 내보내기 설정을 저장했습니다", "success");
      onSaved();
    } catch (err) {
      // The Daemon's own words (HTTP 400) say what to fix.
      setError(err instanceof Error && err.message ? err.message : "설정을 저장하지 못했습니다.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="min-w-0 space-y-3">
      <div className="flex items-center justify-between gap-3">
        <span id={switchLabel} className="text-[13px] font-medium text-text">
          내보내기 사용
        </span>
        <button
          type="button"
          role="switch"
          aria-checked={form.enabled}
          aria-labelledby={switchLabel}
          disabled={saving}
          onClick={() => edit((f) => ({ ...f, enabled: !f.enabled }))}
          className={cn(
            "relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors disabled:cursor-not-allowed disabled:opacity-50",
            form.enabled ? "border-accent bg-accent" : "border-border2 bg-panel3",
          )}
        >
          <span
            className={cn(
              "inline-block h-3.5 w-3.5 rounded-full shadow transition-transform",
              form.enabled ? "translate-x-4 bg-accent-fg" : "translate-x-0.5 bg-dim",
            )}
          />
        </button>
      </div>

      <div className="space-y-1">
        <label htmlFor={endpointId} className="text-[12px] font-medium text-dim">
          보낼 주소
        </label>
        <Input
          id={endpointId}
          value={form.endpoint}
          onChange={(e) => edit((f) => ({ ...f, endpoint: e.target.value }))}
          placeholder="http://127.0.0.1:4318"
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          disabled={saving}
          className="font-mono"
        />
        <p className="text-[11px] text-faint">경로를 비우면 /v1/traces로 보냅니다. 인증 값은 주소에 넣지 말고 헤더로 지정하세요.</p>
      </div>

      <div className="space-y-1.5">
        <div className="flex items-baseline justify-between gap-2">
          <span className="text-[12px] font-medium text-dim">헤더</span>
          <span className="text-[11px] text-faint">
            {form.headers.length}/{MAX_TELEMETRY_HEADERS}
          </span>
        </div>
        {form.headers.length > 0 && (
          <div className="space-y-1.5">
            {form.headers.map((row, i) => {
              const n = i + 1;
              const again = row.value.trim() === "" && reenter.includes(canonicalHeaderKey(row.name.trim()));
              return (
                <div key={row.id} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)_auto] items-center gap-1.5">
                  <Input
                    aria-label={`${n}번째 헤더 이름`}
                    value={row.name}
                    readOnly={row.stored}
                    onChange={(e) => editRow(row.id, { name: e.target.value })}
                    placeholder="예: Authorization"
                    autoComplete="off"
                    spellCheck={false}
                    disabled={saving}
                    className={cn("font-mono", row.stored && "bg-panel2 text-dim")}
                  />
                  <Input
                    type="password"
                    aria-label={`${n}번째 헤더 값`}
                    value={row.value}
                    onChange={(e) => editRow(row.id, { value: e.target.value })}
                    placeholder={row.stored ? (again ? "값을 다시 입력하세요" : "저장된 값 유지") : "값"}
                    autoComplete="off"
                    spellCheck={false}
                    disabled={saving}
                    aria-invalid={again || undefined}
                    className={cn("font-mono", again && "border-warning")}
                  />
                  <IconButton
                    aria-label={`${n}번째 헤더 삭제`}
                    title="헤더 삭제"
                    disabled={saving}
                    onClick={() => edit((f) => ({ ...f, headers: f.headers.filter((r) => r.id !== row.id) }))}
                  >
                    <Trash2 size={14} />
                  </IconButton>
                </div>
              );
            })}
          </div>
        )}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Button
            size="xs"
            variant="ghost"
            disabled={full || saving}
            onClick={() => edit((f) => ({ ...f, headers: [...f.headers, { id: `new:${++rowSeq}`, name: "", value: "", stored: false }] }))}
          >
            <Plus size={12} /> 헤더 추가
          </Button>
          <span className="text-[11px] text-faint">
            {full ? `헤더는 ${MAX_TELEMETRY_HEADERS}개까지 지정할 수 있습니다.` : "저장한 값은 다시 보여 주지 않습니다. 비워 두면 저장된 값을 그대로 씁니다."}
          </span>
        </div>
      </div>

      {reenter.length > 0 && (
        <p role="status" className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning break-words">
          보낼 주소가 바뀌어 저장된 헤더 값을 다시 입력해야 합니다: {reenter.join(", ")}
        </p>
      )}
      {error && (
        <p role="alert" className="rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger break-words">
          {error}
        </p>
      )}

      <div className="flex flex-wrap items-center justify-end gap-2">
        {changed && <span className="mr-auto text-[11.5px] text-faint">저장하지 않은 변경이 있습니다.</span>}
        {draft && (
          <Button variant="ghost" onClick={cancel} disabled={saving}>
            변경 취소
          </Button>
        )}
        <Button variant="primary" onClick={() => void save()} disabled={!changed || saving || reenter.length > 0}>
          {saving ? "저장 중…" : "저장"}
        </Button>
      </div>
    </div>
  );
}
