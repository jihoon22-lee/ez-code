import { X } from "lucide-react";
import { rovingKey } from "../../lib/use-scroll-edges";
import { cn } from "../../lib/utils";

export interface OpenEditorTab {
  path: string;
  dirty: boolean;
}

export function EditorTabs({
  tabs,
  activePath,
  onSelect,
  onClose,
}: {
  tabs: OpenEditorTab[];
  activePath: string;
  onSelect: (path: string) => void;
  /** `byKey`: the focus was in the tab and goes with it. */
  onClose: (path: string, byKey?: boolean) => void;
}) {
  if (tabs.length === 0) return null;

  return (
    <div
      className="grid justify-start gap-x-0.5 px-1.5 pt-1 bg-panel2/60 border-b border-border overflow-x-auto overflow-y-hidden shrink-0"
      style={{ gridTemplateColumns: `repeat(${tabs.length}, max-content)` }}
    >
      <div role="tablist" aria-label="열린 파일 탭" className="col-span-full row-start-1 grid grid-cols-subgrid">
        {tabs.map((tab) => {
          const active = tab.path === activePath;
          return (
            <button
              key={tab.path}
              type="button"
              role="tab"
              aria-selected={active}
              tabIndex={active ? 0 : -1}
              title={`${tab.path}\n가운데 클릭 또는 Delete로 닫기`}
              onClick={() => onSelect(tab.path)}
              onMouseDown={(e) => {
                if (e.button === 1) {
                  e.preventDefault();
                  onClose(tab.path);
                }
              }}
              onKeyDown={(e) => {
                if (rovingKey(e, false) || (e.key !== "Delete" && e.key !== "Backspace")) return;
                e.preventDefault();
                onClose(tab.path, true);
              }}
              className={cn(
                "flex h-24px touch:h-[44px] max-w-[180px] min-w-0 items-center gap-1.5 pl-2.5 pr-[24px] touch:pr-[34px] rounded-t-md border border-b-0 text-12 transition-colors cursor-pointer -outline-offset-2 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-accent",
                active ? "bg-panel text-text border-border font-medium" : "text-dim border-transparent hover:bg-panel/60 hover:text-text",
              )}
            >
              {tab.dirty && <span role="img" aria-label="저장되지 않은 변경" className="h-1.5 w-1.5 rounded-full bg-warning shrink-0" />}
              <span className="font-mono truncate">{tab.path.split("/").pop() || tab.path}</span>
            </button>
          );
        })}
      </div>
      {/* A list of tabs holds tabs only, so each × lies over the end of its tab. With a keyboard the Delete key closes one. */}
      {tabs.map((tab, i) => (
        <button
          key={tab.path}
          type="button"
          tabIndex={-1}
          aria-label={`${tab.path} 탭 닫기`}
          title="탭 닫기"
          onClick={() => onClose(tab.path)}
          style={{ gridColumn: i + 1 }}
          className="row-start-1 self-center justify-self-end mr-1 touch:mr-0 size-[18px] touch:h-[44px] touch:w-32px inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer"
        >
          <X size={11} />
        </button>
      ))}
    </div>
  );
}
