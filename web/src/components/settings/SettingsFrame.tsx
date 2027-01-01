// The screen of the app's settings and that of a Project's: the names of their
// parts, and one part beside them. A phone shows the names first, each with
// what is in it. Both go by an address (store/route.ts).
import { useEffect, useId, useRef, type ComponentProps, type ReactNode } from "react";
import { ArrowLeft, ChevronRight } from "lucide-react";
import { useT } from "../../lib/use-t";
import { cn } from "../../lib/utils";
import { goBack } from "../../store/navigation";
import { Choice } from "../../ui/form";
import { Button, Switch } from "../../ui/primitives";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { useKeptScroll } from "../use-kept-scroll";

export interface Part<Id extends string> {
  id: Id;
  title: string;
  about: string;
  /** Something in it waits for the user: what it is. */
  waits?: string;
}

export function SettingsFrame<Id extends string>({ name, title, holds, parts, shown, onShow, children }: {
  /** Tells this screen from the other settings, for how far it was scrolled. */
  name: string;
  title: string;
  /** For whom all of it holds. Without it, each group says so itself. */
  holds?: string;
  parts: Part<Id>[];
  /** "" when none was chosen: the first one, or on a phone the names. */
  shown: Id | "";
  onShow: (part?: Id) => void;
  children: (part: Id) => ReactNode;
}) {
  const { t } = useT();
  const isDesktop = useIsDesktop();
  const part = parts.find((p) => p.id === shown) ?? (isDesktop ? parts[0] : undefined);
  const id = part?.id;
  const heading = useRef<HTMLHeadingElement>(null);
  const names = useRef<HTMLElement>(null);
  const before = useRef(id);
  useEffect(() => {
    const left = before.current;
    before.current = id;
    // What was pressed went with what it stood on: the focus goes to what came instead.
    if (document.activeElement !== document.body) return;
    const pressed = id ? undefined : names.current?.querySelector<HTMLElement>(`[data-part="${left}"]`);
    (pressed ?? heading.current)?.focus({ preventScroll: !pressed });
  }, [id]);

  const back = (
    <Button size="32" variant="ghost" className="touch-hit -ml-3 justify-start" onClick={goBack}>
      <ArrowLeft size={14} aria-hidden /> {t("settings.back")}
    </Button>
  );
  const head = (text: string, below?: string) => (
    <header className="space-y-0.5">
      <h1 ref={heading} tabIndex={-1} className="text-20 font-bold text-text outline-none [overflow-wrap:anywhere]">{text}</h1>
      {below && <p className="text-13 text-dim">{below}</p>}
      {holds && <p className="text-12 text-dim break-keep">{holds}</p>}
    </header>
  );

  return (
    <div ref={useKeptScroll(`${name}:${id ?? ""}`)} data-settings={id ?? "names"} className="@container/settings h-full overflow-y-auto px-5 py-6 max-md:py-4">
      {isDesktop && part ? (
        // Between two open sidebars there is no room beside the names: then they stand above.
        <div key="both" className="mx-auto flex max-w-[864px] flex-col gap-5 @2xl/settings:flex-row @2xl/settings:gap-[34px]">
          <nav
            ref={names}
            aria-label={t("settings.parts", { title })}
            className="flex flex-wrap gap-0.5 @2xl/settings:sticky @2xl/settings:top-0 @2xl/settings:w-[170px] @2xl/settings:shrink-0 @2xl/settings:flex-col @2xl/settings:flex-nowrap @2xl/settings:self-start"
          >
            <div className="w-full">{back}</div>
            {parts.map((p) => (
              <button
                key={p.id}
                type="button"
                data-part={p.id}
                aria-current={p.id === part.id ? "page" : undefined}
                title={p.about}
                onClick={() => onShow(p.id)}
                className={cn(
                  "flex h-32px shrink-0 cursor-pointer items-center gap-2 rounded-md px-3 text-left text-13 transition-colors",
                  p.id === part.id ? "bg-panel2 font-medium text-text" : "text-dim hover:bg-panel2 hover:text-text",
                )}
              >
                <span className="min-w-0 flex-1 truncate">{p.title}</span>
                <Waits part={p} />
              </button>
            ))}
          </nav>
          <div className="@container/part min-w-0 max-w-[660px] flex-1 space-y-6">
            {head(title, part.title)}
            {children(part.id)}
          </div>
        </div>
      ) : part ? (
        // A screen of its own: a button that leads back to the names must not become the one that leaves them.
        <div key="part" className="@container/part space-y-5">
          <div>
            <Button size="32" variant="ghost" className="touch-hit -ml-3 max-w-full justify-start" aria-label={t("settings.parts", { title })} onClick={() => onShow()}>
              <ArrowLeft size={14} aria-hidden className="shrink-0" /> <span className="truncate">{title}</span>
            </Button>
            {head(part.title)}
          </div>
          {children(part.id)}
        </div>
      ) : (
        <div key="names" className="space-y-4">
          <div>
            {back}
            {head(title)}
          </div>
          <nav ref={names} aria-label={t("settings.parts", { title })} className="divide-y divide-border rounded-lg border border-border bg-panel">
            {parts.map((p) => (
              <button
                key={p.id}
                type="button"
                data-part={p.id}
                onClick={() => onShow(p.id)}
                className="flex min-h-[52px] w-full cursor-pointer items-center gap-3 px-3.5 py-2.5 text-left hover:bg-panel2 first:rounded-t-lg last:rounded-b-lg"
              >
                <span className="min-w-0 flex-1 space-y-0.5">
                  <span className="block text-14 font-semibold text-text">{p.title}</span>
                  <span className="block text-12 text-dim break-keep">{p.about}</span>
                </span>
                <Waits part={p} />
                <ChevronRight size={15} aria-hidden className="shrink-0 text-dim" />
              </button>
            ))}
          </nav>
        </div>
      )}
    </div>
  );
}

/** A dot, as a row of the session list has it while it waits for the user. */
function Waits({ part }: { part: Part<string> }) {
  if (!part.waits) return null;
  return (
    <span title={part.waits} className="size-2 shrink-0 rounded-full bg-status-input">
      <span className="sr-only">{part.waits}</span>
    </span>
  );
}

/** What belongs together, in one box. Nothing in it has a box of its own. */
export function Group({ title, holds, action, note, children, ...data }: {
  /** None where the only thing in it says what it is. */
  title?: string;
  /** For whom it holds: this browser, or all that are connected. */
  holds?: string;
  /** Beside the title. */
  action?: ReactNode;
  /** Below the box. */
  note?: ReactNode;
  children?: ReactNode;
  [data: `data-${string}`]: string | undefined;
}) {
  const id = useId();
  return (
    <section aria-labelledby={title && id} className="space-y-2" {...data}>
      {title && (
        <div className="flex min-h-24px flex-wrap items-center gap-x-2 gap-y-1">
          <h2 id={id} className="text-14 font-semibold text-text">{title}</h2>
          {holds && <span className="text-12 text-dim">{holds}</span>}
          {action && <div className="ml-auto flex items-center gap-2">{action}</div>}
        </div>
      )}
      {children && <div className="divide-y divide-border rounded-lg border border-border bg-panel">{children}</div>}
      {note && <p className="text-12 text-dim break-keep [overflow-wrap:anywhere]">{note}</p>}
    </section>
  );
}

/** One thing of a group: its name, what it does, and at the right what changes it. */
export function Row({ title, detail, children, className, ...data }: {
  title?: ReactNode;
  detail?: ReactNode;
  children?: ReactNode;
  className?: string;
  [data: `data-${string}`]: string | undefined;
}) {
  return (
    <div className={cn("flex flex-wrap items-center gap-x-4 gap-y-2 px-3.5 py-3", className)} {...data}>
      {(title || detail) && (
        <div className="min-w-0 flex-1 basis-40 space-y-0.5">
          {title && <div className="text-13 font-medium text-text [overflow-wrap:anywhere]">{title}</div>}
          {detail && <div className="text-12 text-dim break-keep [overflow-wrap:anywhere]">{detail}</div>}
        </div>
      )}
      {children}
    </div>
  );
}

/** Something that is on or off, with the whole row to press. */
export function SwitchRow(props: ComponentProps<typeof Switch>) {
  return <div className="px-3.5 py-3"><Switch {...props} /></div>;
}

/** What could not be read, and the button to ask again. */
export function UnreadRow({ text, onRetry, busy }: { text: string; onRetry: () => void; busy?: boolean }) {
  const { t } = useT();
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-3.5 py-3">
      <span className="min-w-0 flex-1 basis-40 text-12 text-danger break-keep [overflow-wrap:anywhere]">{text}</span>
      <Button size="24" className="touch-hit" disabled={busy} onClick={onRetry}>{t("common.retry")}</Button>
    </div>
  );
}

/** A row that leads somewhere else. */
export function LinkRow({ title, detail, onOpen }: { title: string; detail: string; onOpen: () => void }) {
  return (
    <button type="button" onClick={onOpen} className="flex min-h-[44px] w-full cursor-pointer items-center gap-3 px-3.5 py-2.5 text-left hover:bg-panel2 first:rounded-t-lg last:rounded-b-lg">
      <span className="min-w-0 flex-1 space-y-0.5">
        <span className="block text-13 font-medium text-text">{title}</span>
        <span className="block text-12 text-dim break-keep">{detail}</span>
      </span>
      <ChevronRight size={15} aria-hidden className="shrink-0 text-dim" />
    </button>
  );
}

/** One of a few values, kept as soon as it is chosen. */
export function Choices<T extends string>({ label, value, options, onChoose }: {
  label: string;
  value: T;
  options: readonly { id: T; label: string }[];
  onChoose: (value: T) => void;
}) {
  return (
    <div role="radiogroup" aria-label={label} className="flex flex-wrap gap-1.5">
      {options.map((o) => (
        <Choice key={o.id} checked={value === o.id} onClick={() => onChoose(o.id)}>{o.label}</Choice>
      ))}
    </div>
  );
}
