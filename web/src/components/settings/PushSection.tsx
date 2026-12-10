import { BellRing, Check, Pencil, Send, Trash2, X } from "lucide-react";
import { useEffect, useId, useState, useSyncExternalStore } from "react";
import { MAX_DEVICE_LABEL, PUSH_EVENTS, pushServiceHost, type PushDevice, type PushEventKind } from "../../lib/push";
import { pushController, type PushBusy, type PushController, type PushSnapshot } from "../../lib/push-controller";
import { hasPush } from "../../lib/push-features";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { Badge, Button, IconButton, Input } from "../../ui/primitives";
import { When } from "../diagnostics/parts";

export const PUSH_SECTION_TITLE = "푸시 알림 (이 기기)";
export const PUSH_SWITCH_LABEL = "이 기기로 푸시 알림 받기";
export const PUSH_DESCRIPTION =
  "ez-code 창을 닫아 두어도 응답 필요·작업 완료·작업 실패·Provider 중단을 이 기기의 알림으로 받습니다. 알림은 암호화된 채로 브라우저 회사의 푸시 서비스를 거쳐 옵니다.";
export const CONTACT_HELP =
  "푸시 서비스가 문제를 알릴 때 쓰는 연락처로, 비워 두면 보내지 않습니다. Safari·iOS의 푸시 서비스는 연락할 수 있는 mailto: 또는 https: 주소가 없으면 알림을 거절할 수 있으니, 그 기기에서 받으려면 실제 주소를 적으세요.";

const PROGRESS: Record<Exclude<PushBusy, "">, string> = {
  enable: "푸시 알림을 켜는 중…",
  disable: "푸시 알림을 끄는 중…",
  events: "저장하는 중…",
  label: "저장하는 중…",
  test: "시험 알림을 보내는 중…",
  remove: "기기를 지우는 중…",
  contact: "저장하는 중…",
};

/**
 * Settings › 푸시 알림, on a Daemon with Web Push (`push-v1`). Opening it only
 * reads; nothing is registered until the switch is turned on.
 */
export function PushSection({ controller = pushController }: { controller?: PushController }) {
  const supported = useAppStore((s) => hasPush(s.features));
  if (!supported) return null;
  return <PushSettings controller={controller} />;
}

function PushSettings({ controller }: { controller: PushController }) {
  // The server snapshot is the current one too: a static render (the tests) shows what the controller holds.
  const snap = useSyncExternalStore(controller.subscribe, controller.getSnapshot, controller.getSnapshot);
  useEffect(() => {
    void controller.load();
  }, [controller]);
  return (
    <section aria-label={PUSH_SECTION_TITLE} className="space-y-2">
      <h3 className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
        <BellRing size={13} /> {PUSH_SECTION_TITLE}
      </h3>
      <div className="p-3 rounded-lg bg-panel2/70 border border-border space-y-3">
        <PushBody snap={snap} controller={controller} />
      </div>
    </section>
  );
}

function PushBody({ snap, controller }: { snap: PushSnapshot; controller: PushController }) {
  const switchLabel = useId();
  if (snap.unavailable) {
    return <p className="text-[12px] leading-relaxed text-dim">{snap.unavailable.message}</p>;
  }
  if (!snap.loaded) {
    return <p className="text-[12px] text-faint">푸시 알림 설정을 불러오는 중…</p>;
  }
  if (snap.loadError) {
    return (
      <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger">
        <span className="min-w-0 break-words">푸시 알림 설정을 읽지 못했습니다. {snap.loadError}</span>
        <Button size="xs" variant="secondary" onClick={() => void controller.load()}>
          다시 시도
        </Button>
      </div>
    );
  }

  const on = snap.current !== "";
  const busy = snap.busy !== "";
  const now = Date.now();
  // This browser's device first, then the others as the Daemon lists them.
  const devices = [...snap.devices].sort((a, b) => Number(b.id === snap.current) - Number(a.id === snap.current));
  return (
    <>
      <div className="flex items-start justify-between gap-3">
        <span className="flex flex-col">
          <span id={switchLabel} className="text-[13px] font-medium text-text">
            {PUSH_SWITCH_LABEL}
          </span>
          <span className="text-[11.5px] text-dim mt-0.5">{PUSH_DESCRIPTION}</span>
        </span>
        <button
          type="button"
          role="switch"
          aria-checked={on}
          aria-labelledby={switchLabel}
          disabled={busy}
          onClick={() => void (on ? controller.disable() : controller.enable())}
          className={cn(
            "relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors cursor-pointer mt-0.5 disabled:cursor-not-allowed disabled:opacity-50",
            on ? "bg-accent border-accent" : "bg-panel3 border-border2",
          )}
        >
          <span className={cn("inline-block h-3.5 w-3.5 rounded-full bg-white transition-transform", on ? "translate-x-4" : "translate-x-0.5")} />
        </button>
      </div>

      {on && snap.staleKey && (
        <p className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning break-words">
          Daemon의 푸시 키가 바뀌어 이 기기로는 알림이 가지 않습니다. 껐다가 다시 켜세요.
        </p>
      )}
      {busy ? (
        <p role="status" className="text-[12px] text-dim">
          {PROGRESS[snap.busy as Exclude<PushBusy, "">]}
        </p>
      ) : snap.notice ? (
        <p role="status" className="text-[12px] text-success break-words">
          {snap.notice}
        </p>
      ) : null}
      {snap.error && (
        <p role="alert" className="rounded-md border border-danger/30 bg-danger/10 px-2.5 py-2 text-[12px] text-danger break-words">
          {snap.error}
        </p>
      )}

      <div className="space-y-1.5 pt-2 border-t border-border/70">
        <div className="flex items-baseline justify-between gap-2">
          <span className="text-[12px] font-medium text-dim">등록된 기기</span>
          <span className="text-[11px] text-faint tabular-nums">{devices.length}대</span>
        </div>
        {devices.length === 0 ? (
          <p className="text-[11.5px] text-faint">푸시 알림을 켠 기기가 없습니다.</p>
        ) : (
          <ul aria-label="등록된 기기" className="rounded-lg border border-border divide-y divide-border bg-panel">
            {devices.map((device) => (
              <DeviceRow key={device.id} device={device} current={device.id === snap.current} busy={busy} now={now} controller={controller} />
            ))}
          </ul>
        )}
      </div>

      {snap.publicKey !== "" && <ContactField contact={snap.contact} busy={busy} controller={controller} />}
    </>
  );
}

function toggled(events: readonly PushEventKind[], kind: PushEventKind, on: boolean): PushEventKind[] {
  return on ? [...events, kind] : events.filter((k) => k !== kind);
}

function DeviceRow({
  device,
  current,
  busy,
  now,
  controller,
}: {
  device: PushDevice;
  current: boolean;
  busy: boolean;
  now: number;
  controller: PushController;
}) {
  // The name being typed; null while it is only shown.
  const [editing, setEditing] = useState<string | null>(null);
  const name = device.label || "이름 없는 기기";
  const failing = device.lastFailure > 0 && device.lastFailure >= device.lastSuccess;

  async function saveName() {
    if (editing === null) return;
    if (editing.trim() === device.label || (await controller.rename(device.id, editing))) setEditing(null);
  }

  return (
    <li aria-label={name} aria-current={current ? "true" : undefined} className="px-3 py-2 space-y-1.5 text-[12px]">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          {editing !== null ? (
            <form
              className="flex items-center gap-1"
              onSubmit={(e) => {
                e.preventDefault();
                void saveName();
              }}
            >
              <Input
                aria-label="기기 이름"
                value={editing}
                maxLength={MAX_DEVICE_LABEL}
                autoFocus
                autoComplete="off"
                spellCheck={false}
                disabled={busy}
                onChange={(e) => setEditing(e.target.value)}
                className="h-7 text-[12.5px]"
              />
              <IconButton type="submit" aria-label="이름 저장" title="이름 저장" disabled={busy} className="h-7 w-7">
                <Check size={14} />
              </IconButton>
              <IconButton aria-label="이름 바꾸기 취소" title="취소" onClick={() => setEditing(null)} className="h-7 w-7">
                <X size={14} />
              </IconButton>
            </form>
          ) : (
            <div className="flex items-center gap-1.5 min-w-0">
              <span className="font-medium text-text truncate">{name}</span>
              {current && <Badge className="text-accent border-accent/40 bg-accent/10">이 기기</Badge>}
            </div>
          )}
          <div className="mt-0.5 text-[11px] text-faint truncate" title={device.origin}>
            {pushServiceHost(device.origin)}
          </div>
        </div>
        {editing === null && (
          <div className="flex items-center shrink-0 -mr-1">
            <IconButton aria-label="이름 바꾸기" title="이름 바꾸기" disabled={busy} onClick={() => setEditing(device.label)} className="h-7 w-7">
              <Pencil size={13} />
            </IconButton>
            <IconButton
              aria-label="기기 삭제"
              title={current ? "이 기기의 푸시 알림 끄기" : "목록에서 삭제"}
              disabled={busy}
              onClick={() => void controller.remove(device.id)}
              className="h-7 w-7 hover:text-danger hover:bg-danger/10"
            >
              <Trash2 size={13} />
            </IconButton>
          </div>
        )}
      </div>

      <div role="group" aria-label="알릴 일" className="flex flex-wrap gap-x-3.5 gap-y-1.5">
        {PUSH_EVENTS.map(({ kind, label }) => (
          <label key={kind} className={cn("inline-flex items-center gap-1.5", busy ? "cursor-not-allowed opacity-60" : "cursor-pointer")}>
            <input
              type="checkbox"
              checked={device.events.includes(kind)}
              disabled={busy}
              onChange={(e) => void controller.setEvents(device.id, toggled(device.events, kind, e.target.checked))}
              className="h-3.5 w-3.5 accent-accent cursor-pointer disabled:cursor-not-allowed"
            />
            <span className="text-text">{label}</span>
          </label>
        ))}
      </div>

      <div className="flex flex-wrap items-end justify-between gap-x-3 gap-y-1">
        <dl className="min-w-0 space-y-0.5 text-[11.5px]">
          <div className="flex gap-1.5">
            <dt className="shrink-0 text-faint">마지막 성공</dt>
            <dd className="text-dim">{device.lastSuccess > 0 ? <When at={device.lastSuccess} now={now} /> : "없음"}</dd>
          </div>
          {device.lastFailure > 0 && (
            <div className="flex gap-1.5">
              <dt className="shrink-0 text-faint">마지막 실패</dt>
              <dd className={cn("min-w-0 break-words", failing ? "text-danger" : "text-dim")}>
                <When at={device.lastFailure} now={now} />
                {device.failure && <span> · {device.failure}</span>}
              </dd>
            </div>
          )}
        </dl>
        <Button size="xs" variant="secondary" disabled={busy} onClick={() => void controller.test(device.id)}>
          <Send size={12} /> 시험 알림 보내기
        </Button>
      </div>
    </li>
  );
}

function ContactField({ contact, busy, controller }: { contact: string; busy: boolean; controller: PushController }) {
  const id = useId();
  // What is being typed; null while the field shows the stored contact.
  const [draft, setDraft] = useState<string | null>(null);
  const value = draft ?? contact;
  const changed = draft !== null && draft.trim() !== contact;
  return (
    <div className="space-y-1 pt-2 border-t border-border/70">
      <label htmlFor={id} className="text-[12px] font-medium text-dim">
        연락처 (선택)
      </label>
      <form
        className="flex items-center gap-1.5"
        onSubmit={(e) => {
          e.preventDefault();
          void controller.saveContact(value).then((saved) => saved && setDraft(null));
        }}
      >
        <Input
          id={id}
          value={value}
          onChange={(e) => setDraft(e.target.value)}
          placeholder="mailto:you@example.com"
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          disabled={busy}
          className="font-mono text-[12.5px]"
        />
        <Button type="submit" disabled={!changed || busy}>
          저장
        </Button>
      </form>
      <p className="text-[11px] leading-relaxed text-faint">{CONTACT_HELP}</p>
    </div>
  );
}
