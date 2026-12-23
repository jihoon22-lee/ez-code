// How a card is carried on the board: with the mouse, with a finger after a
// long press, or with the keyboard. It decides where the card would land and
// says so; the board draws that and makes the move.
import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type RefObject, type SyntheticEvent } from "react";
import { BOARD_COLUMNS, STATUS_LABEL, type TaskStatus } from "../../lib/work";
import type { ListedTask } from "../../store/work";
import { landingAt, landingsIn, ownLanding, sameLanding, type Columns, type Landing } from "./task-order";

/** How far the mouse moves before a press is no click any more. */
const MOUSE_SLOP = 4;
/** How long a finger rests before it takes the card; one that moves earlier scrolls. */
const PRESS_MS = 300;
const PRESS_SLOP = 8;
/** So near to an edge the board scrolls, and so far in a frame at most. */
const EDGE = 48;
const SCROLL_STEP = 14;

/** What a card is while it is carried. */
export interface Carry {
  task: ListedTask;
  /** Where it would land; null where it cannot stand. */
  landing: Landing | null;
  by: "pointer" | "keys";
  /** The size of the card, for the one under the pointer. */
  width: number;
}

/** The columns in the order they stand. */
export const COLUMN_ORDER: readonly TaskStatus[] = [...BOARD_COLUMNS, "held"];

const cardIn = (target: EventTarget | null) => (target instanceof Element ? target.closest<HTMLElement>("[data-board-open]")?.closest<HTMLElement>("[data-board-card]") : null);

/** The column under a point, and the card in it the point is in front of. */
function slotAt(board: HTMLElement, x: number, y: number): { status: TaskStatus; slot: number } | null {
  const frame = board.getBoundingClientRect();
  if (x < frame.left || x > frame.right || y < frame.top || y > frame.bottom) return null;
  for (const column of board.querySelectorAll<HTMLElement>("[data-board-column]")) {
    const box = column.getBoundingClientRect();
    if (x < box.left || x > box.right) continue;
    const cards = [...column.querySelectorAll("[data-board-card]")];
    const slot = cards.findIndex((card) => {
      const { top, height } = card.getBoundingClientRect();
      return y < top + height / 2;
    });
    // A folded column shows no cards: what is dropped on it comes last.
    return { status: column.dataset.boardColumn as TaskStatus, slot: slot < 0 ? Infinity : slot };
  }
  return null;
}

/** How far to scroll for a pointer at `at` between two edges. */
export function edgeScroll(at: number, from: number, to: number): number {
  const edge = Math.min(EDGE, (to - from) / 4);
  const near = at < from + edge ? at - from - edge : at > to - edge ? at - to + edge : 0;
  return Math.round(Math.max(-1, Math.min(1, near / edge)) * SCROLL_STEP);
}

function scrollAtEdges(board: HTMLElement, x: number, y: number) {
  const box = board.getBoundingClientRect();
  board.scrollLeft += edgeScroll(x, box.left, box.right);
  for (const list of board.querySelectorAll<HTMLElement>("[data-board-list]")) {
    const own = list.getBoundingClientRect();
    if (x >= own.left && x <= own.right) list.scrollTop += edgeScroll(y, own.top, own.bottom);
  }
}

/** The press that carried a card ends as a click on it, which is not meant to open it. */
function swallowClick() {
  const swallow = (click: MouseEvent) => {
    click.preventDefault();
    click.stopPropagation();
  };
  window.addEventListener("click", swallow, { capture: true, once: true });
  setTimeout(() => window.removeEventListener("click", swallow, true), 0);
}

/** `board` is there as long as the component that uses this. */
export function useBoardDrag({
  board,
  ghost,
  columns,
  canCarry,
  onDrop,
}: {
  board: RefObject<HTMLElement | null>;
  /** The card under the pointer; it is moved without drawing the board again. */
  ghost: RefObject<HTMLElement | null>;
  columns: Columns;
  canCarry: (task: ListedTask) => boolean;
  onDrop: (task: ListedTask, landing: Landing) => void;
}) {
  const [carry, setCarryState] = useState<Carry | null>(null);
  const [said, setSaid] = useState("");
  // What the listeners of a gesture read: they outlive the drawing they began in.
  const now = useRef({ carry, columns, onDrop });
  useEffect(() => {
    now.current = { ...now.current, columns, onDrop };
  });
  const setCarry = (next: Carry | null) => {
    now.current.carry = next;
    setCarryState(next);
  };
  const stopGesture = useRef<() => void>(undefined);
  useEffect(() => () => stopGesture.current?.(), []);

  // A finger that carries must not scroll. The browser asks this of a listener
  // that was there before the touch and is not passive, which React's are.
  useEffect(() => {
    const node = board.current;
    const hold = (e: TouchEvent) => {
      if (now.current.carry && e.cancelable) e.preventDefault();
    };
    node?.addEventListener("touchmove", hold, { passive: false });
    return () => node?.removeEventListener("touchmove", hold);
  }, [board]);

  const land = (landing: Landing | null) => {
    const { carry: held } = now.current;
    if (held && !sameLanding(held.landing, landing)) setCarry({ ...held, landing });
  };

  /** Lets the card go where the line is; where it stood already, nothing happens. */
  const drop = () => {
    const { carry: held, columns: at, onDrop: move } = now.current;
    setCarry(null);
    if (!held) return;
    const moves = held.landing && !sameLanding(held.landing, ownLanding(at[held.task.status], held.task));
    if (moves) move(held.task, held.landing!);
    setSaid(moves ? `#${held.task.number} 작업을 ‘${STATUS_LABEL[held.landing!.status]}’ 열에 놓았습니다.` : `#${held.task.number} 작업을 제자리에 두었습니다.`);
  };
  const putBack = () => {
    const held = now.current.carry;
    setCarry(null);
    if (held) setSaid(`#${held.task.number} 작업을 제자리에 두었습니다.`);
  };

  const taskOf = (card: HTMLElement) => {
    const id = card.dataset.boardCard;
    return Object.values(now.current.columns).flat().find((t) => t.id === id);
  };

  const onPointerDown = (e: PointerEvent<HTMLElement>) => {
    const touch = e.pointerType !== "mouse";
    const card = cardIn(e.target);
    // A long press takes the card here, so it must not open its menu as well.
    if (touch && card) e.stopPropagation();
    const task = card && taskOf(card);
    if (!task || !e.isPrimary || e.button !== 0 || e.ctrlKey || now.current.carry || !canCarry(task)) return;
    stopGesture.current?.();

    const box = card.getBoundingClientRect();
    const from = { x: e.clientX, y: e.clientY };
    const at = { ...from };
    let frame = 0;

    const follow = () => {
      const node = board.current;
      if (node) {
        if (ghost.current) ghost.current.style.transform = `translate(${at.x - from.x + box.left}px, ${at.y - from.y + box.top}px)`;
        scrollAtEdges(node, at.x, at.y);
        const slot = slotAt(node, at.x, at.y);
        land(slot && landingAt(now.current.columns[slot.status], task, slot.status, slot.slot));
      }
      frame = requestAnimationFrame(follow);
    };
    const take = () => {
      setCarry({ task, landing: ownLanding(now.current.columns[task.status], task), by: "pointer", width: box.width });
      follow();
    };
    const timer = touch ? setTimeout(take, PRESS_MS) : undefined;

    const move = (ev: globalThis.PointerEvent) => {
      if (ev.pointerId !== e.pointerId) return;
      at.x = ev.clientX;
      at.y = ev.clientY;
      if (now.current.carry) return;
      const far = Math.hypot(at.x - from.x, at.y - from.y);
      if (touch && far > PRESS_SLOP) stop();
      else if (!touch && far >= MOUSE_SLOP) take();
    };
    const end = (ev: globalThis.PointerEvent) => {
      if (ev.pointerId !== e.pointerId) return;
      const carried = Boolean(now.current.carry);
      stop();
      if (!carried) return;
      if (ev.type === "pointerup") drop();
      else putBack();
      swallowClick();
    };
    const escape = (ev: globalThis.KeyboardEvent) => {
      if (ev.key !== "Escape" || !now.current.carry) return;
      ev.preventDefault();
      ev.stopPropagation();
      stop();
      putBack();
      window.addEventListener("pointerup", swallowClick, { once: true });
    };
    const stop = () => {
      clearTimeout(timer);
      cancelAnimationFrame(frame);
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", end);
      window.removeEventListener("pointercancel", end);
      window.removeEventListener("keydown", escape, true);
      stopGesture.current = undefined;
    };
    stopGesture.current = stop;
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", end);
    window.addEventListener("pointercancel", end);
    window.addEventListener("keydown", escape, true);
  };

  /** The browser tells a long press of a finger as a request for a menu too. */
  const onContextMenu = (e: SyntheticEvent) => {
    if (!now.current.carry && !stopGesture.current) return;
    e.preventDefault();
    e.stopPropagation();
  };

  const say = (landing: Landing, places: Landing[]) => {
    const place = places.length > 1 ? `, ${places.length}곳 중 ${places.findIndex((p) => sameLanding(p, landing)) + 1}번째` : "";
    setSaid(`${STATUS_LABEL[landing.status]}${place}`);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    const card = cardIn(e.target);
    if (!card || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || now.current.carry?.by === "pointer") return;
    const held = now.current.carry;
    const at = now.current.columns;
    const used = () => {
      e.preventDefault();
      e.stopPropagation();
    };
    if (!held) {
      const task = taskOf(card);
      if (e.key === " " && task) {
        used();
        if (!canCarry(task)) return;
        setCarry({ task, landing: ownLanding(at[task.status], task), by: "keys", width: 0 });
        setSaid(`#${task.number} 작업을 들었습니다. 화살표로 옮기고 스페이스로 놓습니다. Esc를 누르면 제자리에 둡니다.`);
      } else if (e.key.startsWith("Arrow") && board.current) {
        const next = neighbour(board.current, card, e.key);
        if (!next) return;
        used();
        next.focus();
      }
      return;
    }
    if (e.key === "Tab") return putBack();
    used();
    if (e.key === "Escape") return putBack();
    if (e.key === " " || e.key === "Enter") return drop();
    const status = held.landing?.status ?? held.task.status;
    const places = landingsIn(at[status], held.task, status);
    const place = Math.max(0, places.findIndex((p) => sameLanding(p, held.landing)));
    if (e.key === "ArrowUp" || e.key === "ArrowDown") {
      const next = places[place + (e.key === "ArrowUp" ? -1 : 1)];
      if (!next) return;
      land(next);
      say(next, places);
    } else if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
      const step = e.key === "ArrowLeft" ? -1 : 1;
      for (let i = COLUMN_ORDER.indexOf(status) + step; i >= 0 && i < COLUMN_ORDER.length; i += step) {
        const there = landingsIn(at[COLUMN_ORDER[i]], held.task, COLUMN_ORDER[i]);
        if (!there.length) continue;
        const next = there[Math.min(place, there.length - 1)];
        land(next);
        say(next, there);
        return;
      }
    }
  };

  return {
    carry,
    /** What a screen reader is told. */
    said,
    handlers: {
      onPointerDownCapture: onPointerDown,
      onContextMenuCapture: onContextMenu,
      onKeyDown,
      // Firefox makes a click of the space key when it is let go.
      onKeyUp: (e: KeyboardEvent<HTMLElement>) => {
        if (e.key === " " && cardIn(e.target)) e.preventDefault();
      },
      onBlur: () => {
        if (now.current.carry?.by === "keys") putBack();
      },
    },
  };
}

/** The card an arrow leads to: the next one in the column, or the one beside in the next column that has any. */
function neighbour(board: HTMLElement, card: HTMLElement, key: string): HTMLElement | undefined {
  const cards = (column: Element) => [...column.querySelectorAll<HTMLElement>("[data-board-card]")];
  const lists = [...board.querySelectorAll("[data-board-column]")].map(cards).filter((list) => list.length > 0);
  const column = lists.findIndex((list) => list.includes(card));
  if (column < 0) return undefined;
  const row = lists[column].indexOf(card);
  if (key === "ArrowUp" || key === "ArrowDown") return open(lists[column][row + (key === "ArrowUp" ? -1 : 1)]);
  const beside = lists[column + (key === "ArrowLeft" ? -1 : 1)];
  return beside && open(beside[Math.min(row, beside.length - 1)]);
}

const open = (card?: HTMLElement) => card?.querySelector<HTMLElement>("[data-board-open]") ?? undefined;
