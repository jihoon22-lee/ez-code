// Renaming and deleting a session, asked for in any of its menus
// (store/session-menu.ts).
import { useRef, useState, type FormEvent } from "react";
import { getSessionForest } from "../lib/session-forest";
import { isImeEnter } from "../lib/shortcuts";
import type { Session } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { deleteSession, renameSession } from "../store/session-actions";
import type { MenuPlace, SessionDialog } from "../store/ui/dialogs";
import { useUI } from "../store/ui-store";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { Modal } from "../ui/dialog";
import { Button, Input } from "../ui/primitives";

/** The Enter that commits an IME syllable must not submit half a name. */
export function renameKeyDown(e: { key: string; isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean }; preventDefault: () => void }) {
  if (e.key === "Enter" && isImeEnter(e)) e.preventDefault();
}

/** The buttons that open the sessions of a place, in the order they are shown. */
function openers(place: MenuPlace): HTMLElement[] {
  return [...document.querySelectorAll<HTMLElement>("[data-open-session]")].filter((button) => {
    const at = button.closest("[data-sidebar-session]") ? "list" : button.closest("[data-tab-key]") ? "tab" : "overview";
    return at === place;
  });
}

/** The sessions shown at `place`, without those `below` it: `key`, the one after it, the one before it, and so on. */
function around(place: MenuPlace, key: string, below: ReadonlySet<string>): string[] {
  const keys = openers(place).map((button) => button.dataset.openSession!).filter((k) => !below.has(k));
  const at = keys.indexOf(key);
  const far = (i: number) => Math.abs(i - at) * 2 - Number(i > at);
  return keys
    .map((k, i) => [k, far(i)] as const)
    .sort((a, b) => a[1] - b[1])
    .map(([k]) => k);
}

export function SessionDialogs({ dialog }: { dialog: SessionDialog }) {
  // As it was when the dialog opened: the name to type must not change while it
  // is typed, and a deleted session goes before the dialog does.
  const [{ session, near }] = useState(() => {
    const { sessionsByKey, listed } = useAppStore.getState();
    const forest = getSessionForest(listed);
    const below = new Set(forest.descendants(dialog.session).map((d) => d.session.key));
    // A sub-agent is shown in the tab of the session that sent it.
    const at = dialog.from === "tab" ? forest.rootOf(dialog.session) : dialog.session;
    return { session: sessionsByKey[dialog.session] as Session | undefined, near: around(dialog.from, at, below) };
  });
  const deleted = useRef(false);
  if (!session) return null;

  const close = () => useUI.getState().setSessionDialog(null);
  // The button the menu was opened with. A right click has none, a long list may
  // have stopped drawing it, and it goes with a deleted session: then the row,
  // or the nearest one that is left. Rows are looked up by their session, for the
  // same reasons.
  const returnFocus = (was: HTMLElement | null) => {
    if (was && !deleted.current) return was;
    const shown = openers(dialog.from);
    for (const key of near) {
      if (deleted.current && key === dialog.session) continue;
      const button = shown.find((b) => b.dataset.openSession === key);
      if (button) return button;
    }
    // A phone shows one tab: it has become another one.
    return shown[0] ?? null;
  };

  if (dialog.kind === "rename") return <Rename session={session} onClose={close} returnFocus={returnFocus} />;
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => { if (!open) close(); }}
      title="세션 영구 삭제"
      description={`"${session.title}" 세션과 대화 기록을 영구 삭제합니다. 삭제 후에는 복구할 수 없습니다.`}
      confirmLabel="영구 삭제"
      danger
      requireText={session.title}
      onConfirm={async () => {
        deleted.current = await deleteSession(session);
      }}
      returnFocus={returnFocus}
    />
  );
}

function Rename({ session, onClose, returnFocus }: { session: Session; onClose: () => void; returnFocus: (was: HTMLElement | null) => HTMLElement | null }) {
  const [text, setText] = useState(session.title);
  const [busy, setBusy] = useState(false);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!text.trim() || busy) return;
    setBusy(true);
    try {
      if (await renameSession(session, text)) onClose();
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal open onOpenChange={(open) => { if (!open && !busy) onClose(); }} title="세션 이름 변경" returnFocus={returnFocus}>
      <form onSubmit={(e) => void submit(e)} className="space-y-3">
        <Input
          aria-label="새 세션 이름"
          disabled={busy}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={renameKeyDown}
          placeholder="새 세션 이름"
          autoFocus
        />
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="32" disabled={busy} onClick={onClose}>취소</Button>
          <Button type="submit" variant="primary" size="32" disabled={busy || !text.trim()}>저장</Button>
        </div>
      </form>
    </Modal>
  );
}
