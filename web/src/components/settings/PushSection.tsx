// Settings › 알림 › Web Push (`push-v1`, which the Gateway requires of its
// Daemon): this browser's own switch, and what the Daemon keeps for all of
// them. Opening it only reads; nothing is registered until the switch is on.
import { Check, Pencil, Send, Trash2, X } from "lucide-react";
import { useEffect, useState, useSyncExternalStore } from "react";
import { MAX_DEVICE_LABEL, PUSH_EVENTS, pushServiceHost, type PushDevice, type PushEventKind } from "../../lib/push";
import { pushController, type PushBusy, type PushController } from "../../lib/push-controller";
import { useT } from "../../lib/use-t";
import { cn } from "../../lib/utils";
import { Badge, Button, IconButton, Input } from "../../ui/primitives";
import { When } from "../diagnostics/parts";
import { SavedText } from "./SavedText";
import { Group, Row, SwitchRow, UnreadRow } from "./SettingsFrame";

export const PUSH_TITLE = "푸시 알림";
export const DEVICES_TITLE = "등록된 기기";
export const CONTACT_TITLE = "푸시 서비스에 알릴 연락처";
export const PUSH_SWITCH_LABEL = "이 기기로 푸시 알림 받기";
export const PUSH_DESCRIPTION =
  "ez-code 창을 닫아 두어도 응답 필요·실행 완료·실행 실패·Provider 중단을 이 기기의 알림으로 받습니다. 알림은 암호화된 채로 브라우저 회사의 푸시 서비스를 거쳐 옵니다.";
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

export function PushSection({ controller = pushController }: { controller?: PushController }) {
  const { t } = useT();
  // The server snapshot is the current one too: a static render (the tests) shows what the controller holds.
  const snap = useSyncExternalStore(controller.subscribe, controller.getSnapshot, controller.getSnapshot);
  useEffect(() => {
    void controller.load();
  }, [controller]);

  const browser = t("settings.holds.browser");
  if (snap.unavailable || !snap.loaded || snap.loadError) {
    return (
      <Group title={PUSH_TITLE} holds={browser}>
        {snap.unavailable ? (
          <Row detail={snap.unavailable.message} />
        ) : !snap.loaded ? (
          <Row detail="푸시 알림 설정을 불러오는 중…" />
        ) : (
          <UnreadRow text={`푸시 알림 설정을 읽지 못했습니다. ${snap.loadError}`} onRetry={() => void controller.load()} />
        )}
      </Group>
    );
  }

  const on = snap.current !== "";
  const busy = snap.busy !== "";
  const now = Date.now();
  // This browser's device first, then the others as the Daemon lists them.
  const devices = [...snap.devices].sort((a, b) => Number(b.id === snap.current) - Number(a.id === snap.current));
  return (
    <>
      <Group title={PUSH_TITLE} holds={browser}>
        <SwitchRow
          checked={on}
          disabled={busy}
          onChange={() => void (on ? controller.disable() : controller.enable())}
          label={PUSH_SWITCH_LABEL}
          description={PUSH_DESCRIPTION}
        />
        {on && snap.staleKey && (
          <p className="px-3.5 py-2.5 text-12 text-warning break-keep">
            Daemon의 푸시 키가 바뀌어 이 기기로는 알림이 가지 않습니다. 껐다가 다시 켜세요.
          </p>
        )}
        {(busy || snap.notice) && (
          <p role="status" className={cn("px-3.5 py-2.5 text-12 break-keep", busy ? "text-dim" : "text-success")}>
            {busy ? PROGRESS[snap.busy as Exclude<PushBusy, "">] : snap.notice}
          </p>
        )}
        {snap.error && <p role="alert" className="px-3.5 py-2.5 text-12 text-danger [overflow-wrap:anywhere]">{snap.error}</p>}
      </Group>

      {devices.length > 0 && (
        <Group title={DEVICES_TITLE} holds={t("settings.holds.all")} action={<span className="text-12 text-dim tabular-nums">{devices.length}대</span>}>
          <ul aria-label={DEVICES_TITLE} className="divide-y divide-border">
            {devices.map((device) => (
              <DeviceRow key={device.id} device={device} current={device.id === snap.current} busy={busy} now={now} controller={controller} />
            ))}
          </ul>
        </Group>
      )}

      {snap.publicKey !== "" && (
        <Group title={CONTACT_TITLE} holds={t("settings.holds.all")} note={CONTACT_HELP}>
          <div className="px-3.5 py-3">
            <SavedText
              aria-label={CONTACT_TITLE}
              value={snap.contact}
              save={(text) => controller.saveContact(text)}
              busy={busy}
              placeholder="mailto:you@example.com"
              inputMode="url"
              className="font-mono"
            />
          </div>
        </Group>
      )}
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
    <li aria-label={name} aria-current={current ? "true" : undefined} className="space-y-2 px-3.5 py-3 text-12">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          {editing !== null ? (
            <form
              className="flex items-center gap-3"
              onSubmit={(e) => {
                e.preventDefault();
                void saveName();
              }}
            >
              <Input
                size="32"
                aria-label="기기 이름"
                value={editing}
                maxLength={MAX_DEVICE_LABEL}
                autoFocus
                autoComplete="off"
                spellCheck={false}
                readOnly={busy}
                onChange={(e) => setEditing(e.target.value)}
              />
              <IconButton type="submit" aria-label="이름 저장" title="이름 저장" disabled={busy}>
                <Check size={14} />
              </IconButton>
              <IconButton aria-label="이름 바꾸기 취소" title="취소" onClick={() => setEditing(null)}>
                <X size={14} />
              </IconButton>
            </form>
          ) : (
            <div className="flex min-w-0 items-center gap-1.5">
              <span className="truncate text-13 font-medium text-text">{name}</span>
              {current && <Badge>이 기기</Badge>}
            </div>
          )}
          <div className="mt-0.5 truncate text-dim" title={device.origin}>
            {pushServiceHost(device.origin)}
          </div>
        </div>
        {editing === null && (
          <div className="-mr-1 flex shrink-0 items-center gap-3">
            <IconButton aria-label="이름 바꾸기" title="이름 바꾸기" disabled={busy} onClick={() => setEditing(device.label)}>
              <Pencil size={13} />
            </IconButton>
            <IconButton
              aria-label="기기 삭제"
              title={current ? "이 기기의 푸시 알림 끄기" : "목록에서 삭제"}
              disabled={busy}
              onClick={() => void controller.remove(device.id)}
              className="hover:text-danger"
            >
              <Trash2 size={13} />
            </IconButton>
          </div>
        )}
      </div>

      <div role="group" aria-label="알릴 일" className="flex flex-wrap gap-x-4 gap-y-1">
        {PUSH_EVENTS.map(({ kind, label }) => (
          <label key={kind} className={cn("touch-target inline-flex min-h-24px items-center gap-1.5", busy ? "cursor-not-allowed opacity-60" : "cursor-pointer")}>
            <input
              type="checkbox"
              checked={device.events.includes(kind)}
              disabled={busy}
              onChange={(e) => void controller.setEvents(device.id, toggled(device.events, kind, e.target.checked))}
              className="size-3.5 cursor-pointer accent-accent disabled:cursor-not-allowed"
            />
            <span className="text-text">{label}</span>
          </label>
        ))}
      </div>

      <div className="flex flex-wrap items-end justify-between gap-x-3 gap-y-2">
        <dl className="min-w-0 space-y-0.5">
          <div className="flex gap-1.5">
            <dt className="shrink-0 text-dim">마지막 성공</dt>
            <dd className="text-dim">{device.lastSuccess > 0 ? <When at={device.lastSuccess} now={now} /> : "없음"}</dd>
          </div>
          {device.lastFailure > 0 && (
            <div className="flex gap-1.5">
              <dt className="shrink-0 text-dim">마지막 실패</dt>
              <dd className={cn("min-w-0 [overflow-wrap:anywhere]", failing ? "text-danger" : "text-dim")}>
                <When at={device.lastFailure} now={now} />
                {device.failure && <span> · {device.failure}</span>}
              </dd>
            </div>
          )}
        </dl>
        <Button size="24" className="touch-hit" disabled={busy} onClick={() => void controller.test(device.id)}>
          <Send size={12} /> 시험 알림 보내기
        </Button>
      </div>
    </li>
  );
}
