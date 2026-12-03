import { useRef } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronRight, MessageSquare } from "lucide-react";
import { LastObserved } from "./ProviderSettings";
import { providerOnline, statusText, type Project, type Provider, type Session } from "./state";

export function SessionCollection({ sessions, projects, providers, open }: {
  sessions: Session[]; projects: Map<string, Project>; providers: Map<string, Provider>; open: (id: string) => void;
}) {
  const container = useRef<HTMLDivElement>(null);
  const virtual = sessions.length > 64;
  const list = useVirtualizer({ count: sessions.length, enabled: virtual, getScrollElement: () => container.current,
    estimateSize: () => 48, getItemKey: (index) => sessions[index].key, overscan: 5 });
  const rows = virtual ? list.getVirtualItems() : sessions.map((_, index) => ({ index, start: 0 }));
  return <div ref={container} className={"recent" + (virtual ? " many-sessions" : "")}>
    <div style={virtual ? { height: list.getTotalSize(), position: "relative" } : undefined}>
      {rows.map(({ index, start }) => {
        const session = sessions[index], provider = providers.get(session.provider);
        const online = providerOnline(provider);
        return <button key={session.key} onClick={() => open(session.key)}
          style={virtual ? { position: "absolute", height: 48, top: start } : undefined}>
          <MessageSquare size={16} /><strong>{session.title}</strong>
          <code>{projects.get(session.project)?.name} · {provider?.name ?? session.provider}</code>
          <small className="recent-status">{online ? statusText(session.status) : "오프라인"}
            {!online && <LastObserved at={provider?.lastSeen} />}</small><ChevronRight size={14} />
        </button>;
      })}
    </div>
  </div>;
}
