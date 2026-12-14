import { useState, type Ref } from "react";
import {
  eventHandlingDetail,
  eventHandlingLabel,
  eventTypes,
  unknownEventTypes,
  type EventTypeFilter,
  type NativeEventCounts,
  type NativeEventProviderCounts,
  type NativeEventTypeCount,
} from "../../lib/diagnostics";
import { Badge } from "../../ui/primitives";
import { useElementWidth } from "../../ui/charts/use-width";
import { Segmented } from "../usage/controls";
import { Section, When } from "./parts";

/** The table's least width (its min-w class); narrower room lists each type on lines of its own. */
const EVENT_TABLE_MIN = 560;

const FILTERS: { id: EventTypeFilter; label: string }[] = [
  { id: "all", label: "전체" },
  { id: "unknown", label: "모르는 종류" },
];

const HANDLING_TONE: Record<string, string> = {
  handled: "text-success bg-success/12 border-success/35",
  unknown: "text-warning bg-warning/12 border-warning/35",
};

function count(n: number | undefined): string {
  return (n ?? 0).toLocaleString("ko-KR");
}

function Handling({ handling }: { handling: string }) {
  return (
    <span title={eventHandlingDetail(handling) || undefined}>
      <Badge className={HANDLING_TONE[handling]}>{eventHandlingLabel(handling)}</Badge>
    </span>
  );
}

function TypeTable({ types, now }: { types: NativeEventTypeCount[]; now: number }) {
  return (
    <div className="mt-2 overflow-x-auto">
      <table className="w-full min-w-[560px] border-collapse text-[12.5px]">
        <thead>
          <tr className="border-b border-border text-left text-[11.5px] text-faint">
            <th scope="col" className="py-1.5 pr-3 font-medium">종류</th>
            <th scope="col" className="py-1.5 pr-3 font-medium">처리</th>
            <th scope="col" className="py-1.5 pr-3 text-right font-medium">개수</th>
            <th scope="col" className="py-1.5 pr-3 font-medium">처음</th>
            <th scope="col" className="py-1.5 font-medium">마지막</th>
          </tr>
        </thead>
        <tbody>
          {types.map((t) => (
            <tr key={t.type} className="border-b border-border last:border-0">
              <th scope="row" className="py-1.5 pr-3 text-left font-mono font-normal text-text break-all">
                {t.type}
              </th>
              <td className="py-1.5 pr-3">
                <Handling handling={t.handling} />
              </td>
              <td className="py-1.5 pr-3 text-right tabular-nums text-text">{count(t.count)}</td>
              <td className="py-1.5 pr-3 text-dim">
                <When at={t.first} now={now} />
              </td>
              <td className="py-1.5 text-dim">
                <When at={t.last} now={now} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function TypeList({ types, now }: { types: NativeEventTypeCount[]; now: number }) {
  return (
    <ul className="mt-2 divide-y divide-border">
      {types.map((t) => (
        <li key={t.type} className="py-1.5">
          <div className="flex items-start justify-between gap-2">
            <span className="min-w-0 font-mono text-[12px] text-text break-all">{t.type}</span>
            <Handling handling={t.handling} />
          </div>
          <div className="mt-0.5 text-[11.5px] text-faint tabular-nums">
            {count(t.count)}건 · 처음 <When at={t.first} now={now} /> · 마지막 <When at={t.last} now={now} />
          </div>
        </li>
      ))}
    </ul>
  );
}

function ProviderEvents({ counts, filter, now, wide }: { counts: NativeEventProviderCounts; filter: EventTypeFilter; now: number; wide: boolean }) {
  const unknown = unknownEventTypes(counts);
  const shown = eventTypes(counts, filter);
  let body;
  if (counts.total === 0) body = <p className="mt-1 text-[12.5px] text-faint">Daemon이 시작된 뒤 받은 이벤트가 없습니다.</p>;
  else if (shown.length === 0) body = <p className="mt-1 text-[12.5px] text-faint">모르는 종류의 이벤트가 없습니다.</p>;
  else if (wide) body = <TypeTable types={shown} now={now} />;
  else body = <TypeList types={shown} now={now} />;
  return (
    <li className="py-3 first:pt-0 last:pb-0" aria-label={`${counts.provider}의 이벤트`}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-mono text-[13px] font-medium text-text break-all">{counts.provider}</span>
        <span className="text-[12px] text-dim tabular-nums">
          {count(counts.total)}건 · 종류 {count((counts.types ?? []).length)}개
        </span>
        {unknown > 0 && <Badge className={HANDLING_TONE.unknown}>모르는 종류 {count(unknown)}개</Badge>}
      </div>
      {counts.untyped > 0 && (
        <p className="mt-1 text-[12px] text-warning">종류가 없거나 형식이 맞지 않는 이벤트 {count(counts.untyped)}건은 종류 이름 없이 셌습니다.</p>
      )}
      {counts.overflow > 0 && (
        <p className="mt-1 text-[12px] text-warning">종류가 너무 많아 새 종류의 이벤트 {count(counts.overflow)}건은 종류 이름 없이 셌습니다.</p>
      )}
      {(counts.unparsable ?? 0) > 0 && (
        <p className="mt-1 text-[12px] text-warning">읽을 수 없는 이벤트 {count(counts.unparsable)}건은 종류 이름 없이 셌습니다.</p>
      )}
      {body}
    </li>
  );
}

/**
 * The Native event counts of the diagnostics screen, from the answer and the
 * chosen filter. Rendered on its own by the tests (they cannot click or
 * measure): `wide` chooses the table over the lines.
 */
export function NativeEventsSectionView({
  events,
  now,
  filter,
  onFilter,
  wide,
  listRef,
}: {
  events: NativeEventCounts;
  now: number;
  filter: EventTypeFilter;
  onFilter: (filter: EventTypeFilter) => void;
  wide: boolean;
  listRef?: Ref<HTMLDivElement>;
}) {
  const providers = events.providers ?? [];
  const counted = providers.some((p) => (p.types ?? []).length > 0);
  return (
    <Section
      title="Native 이벤트"
      sub={
        <>
          Daemon이 시작된 뒤{events.since ? <> (<When at={events.since} now={now} />)</> : null} Provider마다 받은 이벤트의 종류와 개수입니다.
          이벤트 내용은 기록하지 않습니다.
        </>
      }
      actions={counted ? <Segmented label="이벤트 종류" value={filter} onChange={onFilter} options={FILTERS} /> : undefined}
    >
      <div ref={listRef}>
        {providers.length === 0 ? (
          <p className="text-[12.5px] text-faint">등록된 Provider가 없습니다.</p>
        ) : (
          <ul className="divide-y divide-border">
            {providers.map((p) => (
              <ProviderEvents key={p.provider} counts={p} filter={filter} now={now} wide={wide} />
            ))}
          </ul>
        )}
      </div>
    </Section>
  );
}

/** The Native event counts with their filter; the table where the section has room for it. */
export function NativeEventsSection({ events, now, desktop }: { events: NativeEventCounts; now: number; desktop: boolean }) {
  const [filter, setFilter] = useState<EventTypeFilter>("all");
  const [ref, width] = useElementWidth<HTMLDivElement>();
  // Until the list is measured: the table on a desktop screen, lines on a phone.
  const wide = width > 0 ? width >= EVENT_TABLE_MIN : desktop;
  return <NativeEventsSectionView events={events} now={now} filter={filter} onFilter={setFilter} wide={wide} listRef={ref} />;
}
